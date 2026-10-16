package jenkins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
)

const (
	organizationFolderClass  = "jenkins.branch.OrganizationFolder"
	workflowMultibranchClass = "org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject"
)

func scanMetadata(class string, buildable, disabled bool) string {
	return `{"_class":"` + class + `","buildable":` + map[bool]string{true: "true", false: "false"}[buildable] + `,"disabled":` + map[bool]string{true: "true", false: "false"}[disabled] + `}`
}

func TestScanEscapesSegmentsUsesBasicAuthAndPostsOnlyComputedFolder(t *testing.T) {
	var post bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != "alice" || token != "secret" {
			t.Errorf("missing Basic auth")
		}
		switch {
		case r.Method == http.MethodGet:
			if got, want := r.URL.EscapedPath(), "/jenkins/job/folder%20one/job/org-scan/api/json"; got != want {
				t.Errorf("metadata path = %q, want %q", got, want)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(scanMetadata(organizationFolderClass, true, false)))
		case r.Method == http.MethodPost:
			post = true
			if got, want := r.URL.EscapedPath(), "/jenkins/job/folder%20one/job/org-scan/build"; got != want {
				t.Errorf("post path = %q, want %q", got, want)
			}
			if got, want := r.URL.RawQuery, "delay=0sec"; got != want {
				t.Errorf("post query = %q, want %q", got, want)
			}
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected request: %s", r.Method)
		}
	}))
	defer server.Close()
	client, _ := New(server.URL+"/jenkins", "alice", "secret", nil)
	result, err := client.Scan(context.Background(), domain.ScanInput{Ref: domain.JobRef{Org: "work", Path: "folder one/org-scan"}, Target: domain.ScanOrganization})
	if err != nil || !post || result.Status != "scan_requested" || result.Target != domain.ScanOrganization {
		t.Fatalf("result=%#v post=%v err=%v", result, post, err)
	}
}

func TestScanAcceptsWorkflowMultibranch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(scanMetadata(workflowMultibranchClass, true, false)))
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	client, _ := New(server.URL, "alice", "secret", nil)
	result, err := client.Scan(context.Background(), domain.ScanInput{Ref: domain.JobRef{Path: "repository-scan"}, Target: domain.ScanRepository})
	if err != nil || result.Target != domain.ScanRepository {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}

func TestScanRejectsWrongTypeAndNonBuildableBeforePost(t *testing.T) {
	for _, test := range []struct {
		name, metadata, code string
	}{
		{"wrong type", scanMetadata("com.cloudbees.hudson.plugins.folder.Folder", true, false), "SCAN_TARGET_TYPE_MISMATCH"},
		{"disabled", scanMetadata(organizationFolderClass, false, true), "SCAN_NOT_BUILDABLE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			post := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					post = true
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(test.metadata))
			}))
			defer server.Close()
			client, _ := New(server.URL, "alice", "secret", nil)
			_, err := client.Scan(context.Background(), domain.ScanInput{Ref: domain.JobRef{Org: "work", Path: "folder"}, Target: domain.ScanOrganization})
			coded, ok := err.(*errs.Error)
			if !ok || coded.Code != test.code || post {
				t.Fatalf("err=%v post=%v", err, post)
			}
			if got, want := coded.Details, map[string]string{"ref": "work::folder", "expected": "organization"}; !mapsEqual(got.(map[string]string), want) {
				t.Fatalf("details=%#v", got)
			}
		})
	}
}

func TestScanRedirectsMustStayOnOrigin(t *testing.T) {
	for _, test := range []struct {
		name, location string
		wantErr        bool
	}{
		{"same origin", "/queue/item/1/", false},
		{"cross origin", "https://example.com/queue/item/1/", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(scanMetadata(organizationFolderClass, true, false)))
					return
				}
				w.Header().Set("Location", test.location)
				w.WriteHeader(http.StatusSeeOther)
			}))
			defer server.Close()
			client, _ := New(server.URL, "alice", "secret", nil)
			_, err := client.Scan(context.Background(), domain.ScanInput{Ref: domain.JobRef{Path: "org-scan"}, Target: domain.ScanOrganization})
			if (err != nil) != test.wantErr {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestGetScanLogMapsMissingLogAndTruncatesValidUTF8(t *testing.T) {
	for _, test := range []struct {
		name  string
		limit int64
		body  string
		code  string
	}{
		{"missing", 1, "", "SCAN_LOG_NOT_FOUND"},
		{"default", 0, strings.Repeat("a", 65535) + "€", ""},
		{"maximum", 1 << 20, strings.Repeat("a", 1<<20) + "€", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/job/org-scan/api/json" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(scanMetadata(organizationFolderClass, true, false)))
					return
				}
				if test.code != "" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			client, _ := New(server.URL, "alice", "secret", nil)
			log, err := client.GetScanLog(context.Background(), domain.ScanLogInput{Ref: domain.JobRef{Path: "org-scan"}, Target: domain.ScanOrganization, LimitBytes: test.limit})
			if test.code != "" {
				coded, ok := err.(*errs.Error)
				if !ok || coded.Code != test.code {
					t.Fatalf("err=%v", err)
				}
				return
			}
			if err != nil || !log.Truncated || !utf8.ValidString(log.Text) || int64(len(log.Text)) > max(test.limit, defaultScanLogLimit) {
				t.Fatalf("log=%#v err=%v", log, err)
			}
		})
	}
}

func mapsEqual(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for key, value := range want {
		if got[key] != value {
			return false
		}
	}
	return true
}
