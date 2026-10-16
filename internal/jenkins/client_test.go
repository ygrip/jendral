package jenkins

import (
	"context"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEscapesEveryJobSegmentAndUsesBasicAuth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != "alice" || token != "secret" {
			t.Errorf("missing Basic auth")
		}
		if r.URL.EscapedPath() != "/jenkins/job/folder%20one/job/a/job/b/api/json" {
			t.Errorf("path %q", r.URL.EscapedPath())
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client, err := New(server.URL+"/jenkins", "alice", "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{}
	if _, err := client.json(context.Background(), http.MethodGet, client.jobEndpoint(domain.JobRef{Path: "folder one/a/b"}, "api", "json"), &out); err != nil {
		t.Fatal(err)
	}
}
func TestMapsUnauthenticatedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer server.Close()
	client, _ := New(server.URL, "alice", "secret", nil)
	_, err := client.Health(context.Background())
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "AUTH_FAILED" {
		t.Fatalf("%T %v", err, err)
	}
}

func TestHealthRejectsAnonymousWhoAmI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/whoAmI/api/json" {
			_, _ = w.Write([]byte(`{"authenticated":false}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client, _ := New(server.URL, "alice", "bad-token", nil)
	info, err := client.Health(context.Background())
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "AUTH_FAILED" || !info.Reachable || info.Authenticated {
		t.Fatalf("info=%#v err=%v", info, err)
	}
}
