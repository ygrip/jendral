package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/provider"
)

func TestNormalizeJenkinsSelectorURLs(t *testing.T) {
	config := orgconfig.File{Orgs: map[string]orgconfig.Org{
		"work": {URL: "https://jenkins-build.example.com/ci/"},
		"qa":   {URL: "https://jenkins-qa.example.com"},
	}}
	jobURL := "https://jenkins-build.example.com/ci/job/GitHub/job/example/job/team/job/demo/job/PR-1/"
	job, err := normalizeJobSelector(config, jobURL, "")
	if err != nil || job != "work::GitHub/example/team/demo/PR-1" {
		t.Fatalf("job selector=%q err=%v", job, err)
	}

	buildURL := jobURL + "1/"
	build, err := normalizeBuildSelector(config, buildURL, "")
	if err != nil || build != "work::GitHub/example/team/demo/PR-1#1" {
		t.Fatalf("build selector=%q err=%v", build, err)
	}
	store := configstore.New(config, "config.toml")
	service := New(store.Load, "", nil, nil)
	ref, err := service.ResolveBuildRef(buildURL, "")
	if err != nil || ref.String() != build {
		t.Fatalf("resolved ref=%q err=%v", ref.String(), err)
	}
}

func TestJenkinsSelectorURLHostMismatchListsConfiguredURLs(t *testing.T) {
	config := orgconfig.File{Orgs: map[string]orgconfig.Org{
		"work": {URL: "https://jenkins-build.example.com"},
		"qa":   {URL: "https://jenkins-qa.example.com"},
	}}
	_, err := normalizeBuildSelector(config, "https://jenkins-unknown.example.com/job/demo/1/", "")
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "ORG_URL_NOT_CONFIGURED" {
		t.Fatalf("error=%v", err)
	}
	for _, want := range []string{"work=https://jenkins-build.example.com", "qa=https://jenkins-qa.example.com"} {
		if !strings.Contains(coded.Message, want) {
			t.Errorf("message %q does not contain %q", coded.Message, want)
		}
	}
}
func TestSearchAndBuildStagesRequireOrgWhenNoDefaultExists(t *testing.T) {
	config := orgconfig.File{Version: orgconfig.Version, Orgs: map[string]orgconfig.Org{
		"work": {URL: "https://jenkins-build.example.com", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
		"qa":   {URL: "https://jenkins-qa.example.com", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
	}}
	store := configstore.New(config, "config.toml")
	factoryCalls := 0
	service := New(store.Load, "", nil, func(string, orgconfig.Org, string) (provider.Provider, error) {
		factoryCalls++
		return nil, errors.New("provider should not be created")
	})
	for _, call := range []struct {
		name string
		run  func() error
	}{
		{name: "job_search", run: func() error {
			_, err := service.SearchJobs(context.Background(), SearchInput{Query: "demo"})
			return err
		}},
		{name: "build selector", run: func() error {
			_, err := service.BuildStages(context.Background(), "folder/job#1", "")
			return err
		}},
	} {
		t.Run(call.name, func(t *testing.T) {
			err := call.run()
			coded, ok := err.(*errs.Error)
			if !ok || coded.Code != "ORG_REQUIRED" {
				t.Fatalf("error=%v", err)
			}
			for _, want := range []string{"work=https://jenkins-build.example.com", "qa=https://jenkins-qa.example.com"} {
				if !strings.Contains(coded.Message, want) {
					t.Errorf("message %q does not contain %q", coded.Message, want)
				}
			}
		})
	}
	if factoryCalls != 0 {
		t.Fatalf("provider factory calls=%d", factoryCalls)
	}
}
