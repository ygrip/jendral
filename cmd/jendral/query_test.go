package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ygrip/jendral/internal/orgconfig"
)

func TestJobSearchJSONUsesCanonicalRef(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/json":
			w.Write([]byte(`{"jobs":[{"name":"qa","fullName":"qa","_class":"com.cloudbees.hudson.plugins.folder.Folder"}]}`))
		case "/job/qa/api/json":
			w.Write([]byte(`{"jobs":[{"name":"regression","fullName":"qa/regression","_class":"hudson.model.FreeStyleProject","buildable":true,"color":"blue"}]}`))
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	config := orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{"work": {URL: server.URL, Username: "jendral", Token: orgconfig.Token{Type: "env", Value: "JENDRAL_TEST_TOKEN"}}}}
	if err := config.SaveTo(configPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JENDRAL_CONFIG", configPath)
	t.Setenv("JENDRAL_TEST_TOKEN", "token")
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"job", "search", "regression", "--json"}, nil, &out, &stderr)
	if code != 0 {
		t.Fatalf("code %d stderr %s", code, stderr.String())
	}
	if !strings.Contains(out.String(), `"ref":"work::qa/regression"`) {
		t.Fatalf("output %s", out.String())
	}
}

func TestJobGetFieldsProjectsResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/job/demo/api/json" {
			t.Errorf("path=%s", r.URL.Path)
			return
		}
		_, _ = w.Write([]byte(`{"name":"demo","fullName":"demo","url":"https://jenkins.example/job/demo/","buildable":true,"estimatedDuration":500,"lastBuild":{"number":4,"result":"SUCCESS","building":false,"duration":50}}`))
	}))
	defer server.Close()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	config := orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{"work": {URL: server.URL, Username: "jendral", Token: orgconfig.Token{Type: "env", Value: "JENDRAL_TEST_TOKEN"}}}}
	if err := config.SaveTo(configPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JENDRAL_CONFIG", configPath)
	t.Setenv("JENDRAL_TEST_TOKEN", "token")
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"job", "get", "demo", "--fields", "name,lastBuild.number,lastBuild.result,estimatedDuration", "--json"}, nil, &out, &stderr)
	if code != 0 || strings.Contains(out.String(), `"url"`) || !strings.Contains(out.String(), `"estimatedDuration":500`) || !strings.Contains(out.String(), `"result":"SUCCESS"`) {
		t.Fatalf("code=%d out=%s stderr=%s", code, out.String(), stderr.String())
	}
}

func TestScanCommandsUseComputedFolderEndpointsAndRenderResults(t *testing.T) {
	var lock sync.Mutex
	posts := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/job/org-scan/api/json":
			_, _ = w.Write([]byte(`{"_class":"jenkins.branch.OrganizationFolder","buildable":true,"disabled":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/job/repository-scan/api/json":
			_, _ = w.Write([]byte(`{"_class":"org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject","buildable":true,"disabled":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/job/ordinary-folder/api/json":
			_, _ = w.Write([]byte(`{"_class":"com.cloudbees.hudson.plugins.folder.Folder","buildable":true,"disabled":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/job/repository-scan/computation/consoleText":
			_, _ = w.Write([]byte("repository scan\r\n"))
		case r.Method == http.MethodPost:
			if r.URL.RawQuery != "delay=0sec" {
				t.Errorf("query=%q", r.URL.RawQuery)
			}
			lock.Lock()
			posts = append(posts, r.URL.Path)
			lock.Unlock()
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	config := orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{
		"work":     {URL: server.URL, Username: "jendral", Token: orgconfig.Token{Type: "env", Value: "JENDRAL_TEST_TOKEN"}},
		"personal": {URL: server.URL, Username: "jendral", Token: orgconfig.Token{Type: "env", Value: "JENDRAL_TEST_TOKEN"}},
	}}
	if err := config.SaveTo(configPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JENDRAL_CONFIG", configPath)
	t.Setenv("JENDRAL_TEST_TOKEN", "token")

	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"scan", "organization", "org-scan", "--json"}, nil, &out, &stderr); code != 0 || !strings.Contains(out.String(), `"target":"organization"`) || !strings.Contains(out.String(), `"ref":"work::org-scan"`) {
		t.Fatalf("code=%d out=%s stderr=%s", code, out.String(), stderr.String())
	}
	out.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"scan", "repository", "repository-scan"}, nil, &out, &stderr); code != 0 || out.String() != "Scan requested: work::repository-scan\n" {
		t.Fatalf("code=%d out=%q stderr=%s", code, out.String(), stderr.String())
	}
	out.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"scan", "repository", "log", "repository-scan", "--limit-bytes", "32"}, nil, &out, &stderr); code != 0 || out.String() != "repository scan\r\n" {
		t.Fatalf("code=%d out=%q stderr=%s", code, out.String(), stderr.String())
	}
	out.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"scan", "repository", "work::repository-scan", "--org", "personal", "--json"}, nil, &out, &stderr); code != 2 || !strings.Contains(stderr.String(), `"code":"ORG_CONFLICT"`) {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	out.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"scan", "organization", "ordinary-folder", "--json"}, nil, &out, &stderr); code != 2 || !strings.Contains(stderr.String(), `"code":"SCAN_TARGET_TYPE_MISMATCH"`) {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	lock.Lock()
	defer lock.Unlock()
	if got, want := strings.Join(posts, ","), "/job/org-scan/build,/job/repository-scan/build"; got != want {
		t.Fatalf("posts=%s", got)
	}
}

func TestDoctorReportsConfiguredOrganization(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/whoAmI/api/json" {
			_, _ = w.Write([]byte(`{"authenticated":true}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	config := orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{
		"work": {URL: server.URL, Username: "jendral", Token: orgconfig.Token{Type: "env", Value: "JENDRAL_TEST_TOKEN"}},
	}}
	if err := config.SaveTo(configPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JENDRAL_CONFIG", configPath)
	t.Setenv("JENDRAL_TEST_TOKEN", "token")
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"doctor"}, nil, &out, &stderr)
	if code != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"ready": true`) {
		t.Fatalf("code=%d out=%s stderr=%s", code, out.String(), stderr.String())
	}
}

func TestJobListDefaultOutputIsReadableJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/json" {
			t.Errorf("path=%s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"jobs":[{"name":"GitHub Job Generator","fullName":"GitHub Job Generator","_class":"hudson.model.FreeStyleProject","buildable":true,"color":"blue"}]}`))
	}))
	defer server.Close()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	config := orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{
		"work": {URL: server.URL, Username: "jendral", Token: orgconfig.Token{Type: "env", Value: "JENDRAL_TEST_TOKEN"}},
	}}
	if err := config.SaveTo(configPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JENDRAL_CONFIG", configPath)
	t.Setenv("JENDRAL_TEST_TOKEN", "token")
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"job", "list", "--org", "work"}, nil, &out, &stderr)
	if code != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"ref": "work::GitHub%20Job%20Generator"`) {
		t.Fatalf("code=%d out=%s stderr=%s", code, out.String(), stderr.String())
	}
}

func TestJobListTypeFlagFiltersResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/json" {
			t.Errorf("path=%s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"jobs":[{"name":"qa","fullName":"qa","_class":"com.cloudbees.hudson.plugins.folder.Folder","buildable":false,"color":"blue"},{"name":"regression","fullName":"regression","_class":"hudson.model.FreeStyleProject","buildable":true,"color":"blue"}]}`))
	}))
	defer server.Close()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	config := orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{"work": {URL: server.URL, Username: "jendral", Token: orgconfig.Token{Type: "env", Value: "JENDRAL_TEST_TOKEN"}}}}
	if err := config.SaveTo(configPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JENDRAL_CONFIG", configPath)
	t.Setenv("JENDRAL_TEST_TOKEN", "token")
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"job", "list", "--type", "folder", "--json"}, nil, &out, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(out.String(), `"ref":"work::qa"`) || strings.Contains(out.String(), "regression") {
		t.Fatalf("expected only the folder job in output, got %s", out.String())
	}
}

func TestOrgSetupRejectsAnonymousTokenWithoutSaving(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/whoAmI/api/json" {
			_, _ = w.Write([]byte(`{"authenticated":false}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("JENDRAL_CONFIG", configPath)
	t.Setenv("JENDRAL_TEST_TOKEN", "bad-token")
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"org", "setup", "work", "--url", server.URL, "--username", "jendral", "--token-env", "JENDRAL_TEST_TOKEN"}, nil, &out, &stderr)
	if code != 4 || !strings.Contains(stderr.String(), "AUTH_FAILED") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	config, _, err := orgconfig.LoadFrom(configPath)
	if err != nil || len(config.Orgs) != 0 {
		t.Fatalf("config=%#v err=%v", config, err)
	}
}
