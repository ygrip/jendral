package jenkins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
)

func TestSearchRanksAndMapsParameters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/json":
			w.Write([]byte(`{"jobs":[{"name":"qa","fullName":"qa","_class":"com.cloudbees.hudson.plugins.folder.Folder","color":"blue","buildable":false},{"name":"regression","fullName":"regression","_class":"hudson.model.FreeStyleProject","color":"red","buildable":true}]}`))
		case "/job/qa/api/json":
			w.Write([]byte(`{"jobs":[{"name":"regression","fullName":"qa/regression","_class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","color":"blue_anime","buildable":true}]}`))
		case "/job/qa/job/regression/api/json":
			w.Write([]byte(`{"actions":[{"parameterDefinitions":[{"name":"ENV","_class":"hudson.model.ChoiceParameterDefinition","choices":["DEV","STAGING"]},{"name":"SECRET","_class":"hudson.model.PasswordParameterDefinition","defaultParameterValue":{"value":"do-not-leak"}}]}]}`))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := client.SearchJobs(context.Background(), domain.SearchJobsInput{Org: "work", Query: "regression"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Matches) != 2 || page.Matches[0].Ref.Path != "qa/regression" || page.Matches[0].Status != domain.JobRunning {
		t.Fatalf("matches %#v", page.Matches)
	}
	parameters, err := client.GetJobParameters(context.Background(), domain.JobRef{Org: "work", Path: "qa/regression"})
	if err != nil {
		t.Fatal(err)
	}
	if len(parameters) != 2 || parameters[1].DefaultValue != nil || !parameters[1].HasDefault {
		t.Fatalf("parameters %#v", parameters)
	}
}

func TestJobParametersReadPropertyAndPreferItOverActions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/job/demo/api/json" {
			t.Errorf("path=%s", r.URL.Path)
			return
		}
		if !strings.Contains(r.URL.Query().Get("tree"), "property[") {
			t.Errorf("tree=%q", r.URL.Query().Get("tree"))
		}
		_, _ = w.Write([]byte(`{"property":[{"parameterDefinitions":[{"name":"ENV","_class":"hudson.model.ChoiceParameterDefinition","choices":["DEV","PROD"]}]}],"actions":[{"parameterDefinitions":[{"name":"ENV","_class":"hudson.model.StringParameterDefinition"},{"name":"DRY_RUN","_class":"hudson.model.BooleanParameterDefinition","defaultParameterValue":{"value":false}}]}]}`))
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	parameters, err := client.GetJobParameters(context.Background(), domain.JobRef{Org: "work", Path: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(parameters) != 2 || parameters[0].Name != "DRY_RUN" || parameters[1].Name != "ENV" || parameters[1].Type != "choice" || len(parameters[1].Choices) != 2 {
		t.Fatalf("parameters=%#v", parameters)
	}
}

func TestGetJobMapsJenkinsBuildFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/job/demo/api/json" {
			t.Errorf("path=%s", r.URL.Path)
			return
		}
		_, _ = w.Write([]byte(`{"name":"demo","fullName":"demo","buildable":true,"estimatedDuration":42000,"lastBuild":{"number":8,"result":"SUCCESS","building":false,"duration":1000},"lastSuccessfulBuild":{"number":8,"result":"SUCCESS","building":false,"duration":1000},"lastFailedBuild":{"number":7,"result":"FAILURE","building":false,"duration":2000}}`))
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	job, err := client.GetJob(context.Background(), domain.JobRef{Org: "work", Path: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if job.EstimatedDuration != 42000 || job.LastBuild == nil || job.LastBuild.Result == nil || *job.LastBuild.Result != "SUCCESS" || job.LastBuild.Duration != 1000 || job.LastFailedBuild == nil || job.LastFailedBuild.Duration != 2000 {
		t.Fatalf("job=%#v", job)
	}
}

func nestedFolderServer(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/job/qa/api/json":
			w.Write([]byte(`{"jobs":[{"name":"sub","fullName":"qa/sub","_class":"com.cloudbees.hudson.plugins.folder.Folder","color":"blue","buildable":false},{"name":"direct","fullName":"qa/direct","_class":"hudson.model.FreeStyleProject","color":"blue","buildable":true}]}`))
		case "/job/qa/job/sub/api/json":
			w.Write([]byte(`{"jobs":[{"name":"deep","fullName":"qa/sub/deep","_class":"hudson.model.FreeStyleProject","color":"blue","buildable":true}]}`))
		case "/job/missing/api/json":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
}

func TestListJobsRecursesIntoNestedFolders(t *testing.T) {
	server := nestedFolderServer(t)
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := client.ListJobs(context.Background(), domain.ListJobsInput{Org: "work", Folder: "qa", Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, job := range page.Jobs {
		paths[job.Path] = true
	}
	if len(page.Jobs) != 3 || !paths["qa/direct"] || !paths["qa/sub"] || !paths["qa/sub/deep"] {
		t.Fatalf("jobs %#v", page.Jobs)
	}
}

func TestListJobsFolderNonRecursiveReturnsOnlyDirectChildren(t *testing.T) {
	server := nestedFolderServer(t)
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := client.ListJobs(context.Background(), domain.ListJobsInput{Org: "work", Folder: "qa", Recursive: false})
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, job := range page.Jobs {
		paths[job.Path] = true
	}
	if len(page.Jobs) != 2 || !paths["qa/direct"] || !paths["qa/sub"] || paths["qa/sub/deep"] {
		t.Fatalf("jobs %#v", page.Jobs)
	}
}

func TestListJobsFiltersByType(t *testing.T) {
	server := nestedFolderServer(t)
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := client.ListJobs(context.Background(), domain.ListJobsInput{Org: "work", Folder: "qa", Recursive: true, Types: []domain.JobType{domain.JobFolder}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Jobs) != 1 || page.Jobs[0].Path != "qa/sub" || page.Jobs[0].Type != domain.JobFolder {
		t.Fatalf("jobs %#v", page.Jobs)
	}

	all, err := client.ListJobs(context.Background(), domain.ListJobsInput{Org: "work", Folder: "qa", Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Jobs) != 3 {
		t.Fatalf("expected unfiltered listing to still return everything, got %#v", all.Jobs)
	}
}

func TestListJobsMissingFolderReturnsJobNotFound(t *testing.T) {
	server := nestedFolderServer(t)
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ListJobs(context.Background(), domain.ListJobsInput{Org: "work", Folder: "missing"})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "JOB_NOT_FOUND" {
		t.Fatalf("%T %v", err, err)
	}
}

func TestJobsUnderRecursiveUsesInlineChildrenWithoutExtraRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/job/qa/api/json":
			w.Write([]byte(`{"jobs":[{"name":"sub","fullName":"qa/sub","_class":"com.cloudbees.hudson.plugins.folder.Folder","color":"blue","buildable":false,"jobs":[{"name":"deep","fullName":"qa/sub/deep","_class":"hudson.model.FreeStyleProject","color":"blue","buildable":true}]},{"name":"direct","fullName":"qa/direct","_class":"hudson.model.FreeStyleProject","color":"blue","buildable":true}]}`))
		case "/job/qa/job/sub/api/json":
			t.Fatal("should not be called — sub's children were already inlined")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	wires, paths, err := client.jobsUnder(context.Background(), "work", "qa", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(wires) != len(paths) {
		t.Fatalf("wires/paths length mismatch: %d vs %d", len(wires), len(paths))
	}
	found := map[string]bool{}
	for _, path := range paths {
		found[path] = true
	}
	if !found["qa/direct"] || !found["qa/sub"] || !found["qa/sub/deep"] {
		t.Fatalf("paths %#v", paths)
	}
}

func TestJobsUnderRecursiveTreatsExplicitEmptyArrayAsResolved(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/job/qa/api/json":
			w.Write([]byte(`{"jobs":[{"name":"sub","fullName":"qa/sub","_class":"com.cloudbees.hudson.plugins.folder.Folder","color":"blue","buildable":false,"jobs":[]},{"name":"direct","fullName":"qa/direct","_class":"hudson.model.FreeStyleProject","color":"blue","buildable":true}]}`))
		case "/job/qa/job/sub/api/json":
			t.Fatal("should not be called — sub's empty jobs array was already resolved")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	wires, paths, err := client.jobsUnder(context.Background(), "work", "qa", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(wires) != len(paths) {
		t.Fatalf("wires/paths length mismatch: %d vs %d", len(wires), len(paths))
	}
	found := map[string]bool{}
	for _, path := range paths {
		found[path] = true
	}
	if !found["qa/direct"] || !found["qa/sub"] {
		t.Fatalf("paths %#v", paths)
	}
	for path := range found {
		if strings.HasPrefix(path, "qa/sub/") {
			t.Fatalf("expected no children under qa/sub, got %s", path)
		}
	}
}

func TestJobsUnderRecursiveTraversesInlineMultibranchChildren(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/json":
			_, _ = w.Write([]byte(`{"jobs":[{"name":"repository","fullName":"repository","_class":"org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject","color":"blue","buildable":false,"jobs":[{"name":"main","fullName":"repository/main","_class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","color":"blue","buildable":true}]}]}`))
		case "/job/repository/job/main/api/json":
			t.Fatal("should not be called — main is not a container")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}

	page, err := client.ListJobs(context.Background(), domain.ListJobsInput{Org: "work", Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Jobs) != 2 || page.Jobs[0].Path != "repository" || page.Jobs[1].Path != "repository/main" || page.Jobs[1].Type != domain.JobPipeline {
		t.Fatalf("jobs %#v", page.Jobs)
	}
}

func TestJobsUnderRecursiveFetchesMultibranchChildrenWhenTreeIsTruncated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/json":
			_, _ = w.Write([]byte(`{"jobs":[{"name":"repository","fullName":"repository","_class":"org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject","color":"blue","buildable":false}]}`))
		case "/job/repository/api/json":
			_, _ = w.Write([]byte(`{"jobs":[{"name":"main","fullName":"repository/main","_class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","color":"blue","buildable":true}]}`))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}

	page, err := client.ListJobs(context.Background(), domain.ListJobsInput{Org: "work", Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Jobs) != 2 || page.Jobs[0].Path != "repository" || page.Jobs[1].Path != "repository/main" {
		t.Fatalf("jobs %#v", page.Jobs)
	}
}

func TestGetJobMissingReturnsJobNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	client, err := New(server.URL, "alice", "token", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetJob(context.Background(), domain.JobRef{Org: "work", Path: "gone"})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "JOB_NOT_FOUND" {
		t.Fatalf("%T %v", err, err)
	}
}
