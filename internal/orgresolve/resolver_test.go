package orgresolve

import (
	"strings"
	"testing"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/projectbind"
)

func TestCanonicalPrecedenceAndConflict(t *testing.T) {
	dir := t.TempDir()
	if err := projectbind.Save(dir, "bound"); err != nil {
		t.Fatal(err)
	}
	config := orgconfig.File{Version: 1, DefaultOrg: "default", Orgs: map[string]orgconfig.Org{"bound": {}, "default": {}, "canonical": {}}}
	name, _, err := FromJob(config, dir, "", domain.JobSelector{Org: "canonical", Path: "job"})
	if err != nil || name != "canonical" {
		t.Fatalf("%q %v", name, err)
	}
	_, _, err = FromJob(config, dir, "default", domain.JobSelector{Org: "canonical", Path: "job"})
	var coded *errs.Error
	if !errsAs(err, &coded) || coded.Code != "ORG_CONFLICT" {
		t.Fatalf("%v", err)
	}
}
func TestOrgRequiredListsConfiguredOrganizations(t *testing.T) {
	config := orgconfig.File{Version: 1, Orgs: map[string]orgconfig.Org{
		"work": {URL: "https://jenkins-build.example.com"},
		"qa":   {URL: "https://jenkins-qa.example.com"},
	}}
	_, _, err := Resolve(config, "", "", "")
	var coded *errs.Error
	if !errsAs(err, &coded) || coded.Code != "ORG_REQUIRED" {
		t.Fatalf("error=%v", err)
	}
	for _, want := range []string{"pass org", "work=https://jenkins-build.example.com", "qa=https://jenkins-qa.example.com"} {
		if !strings.Contains(coded.Message, want) {
			t.Errorf("message %q does not contain %q", coded.Message, want)
		}
	}
}

func TestOrgNotConfiguredWhenNoOrganizationsExist(t *testing.T) {
	_, _, err := Resolve(orgconfig.File{Version: 1}, "", "", "")
	var coded *errs.Error
	if !errsAs(err, &coded) || coded.Code != "ORG_NOT_CONFIGURED" {
		t.Fatalf("error=%v", err)
	}
}
func errsAs(err error, target **errs.Error) bool {
	if value, ok := err.(*errs.Error); ok {
		*target = value
		return true
	}
	return false
}
