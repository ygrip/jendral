package jenkins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
)

func TestProgressiveLogAndArtifactStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/7/logText/progressiveText":
			w.Header().Set("X-Text-Size", "5")
			w.Header().Set("X-More-Data", "false")
			w.Write([]byte("hello"))
		case "/job/demo/7/api/json":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"artifacts":[{"fileName":"out.txt","relativePath":"reports/out.txt"}]}`))
		case "/job/demo/7/artifact/reports/out.txt":
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("artifact"))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)
	ref := domain.BuildRef{Org: "work", Job: "demo", Number: 7}
	log, err := client.GetBuildLog(context.Background(), domain.BuildLogInput{Ref: ref})
	if err != nil || log.Text != "hello" || !log.Complete {
		t.Fatalf("log %#v %v", log, err)
	}
	stream, err := client.GetArtifact(context.Background(), domain.ArtifactInput{Ref: ref, Path: "reports/out.txt"})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Reader.Close()
	data, _ := io.ReadAll(stream.Reader)
	if string(data) != "artifact" {
		t.Fatalf("artifact %q", data)
	}
}
func TestStartBuildPostsOnlyBuildEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/buildWithParameters":
			if r.Method != http.MethodPost {
				t.Errorf("method %s", r.Method)
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "ENABLED=true") {
				t.Errorf("body %q", body)
			}
			w.Header().Set("Location", "/queue/item/12/")
			w.WriteHeader(http.StatusCreated)
		case "/queue/item/12/api/json":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"executable":{"number":8}}`))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)
	result, err := client.StartBuild(context.Background(), domain.ValidatedStartBuildInput{Ref: domain.JobRef{Org: "work", Path: "demo"}, Parameters: map[string]any{"ENABLED": true}})
	if err != nil || result.Status != "started" || result.Build.Number != 8 {
		t.Fatalf("result %#v %v", result, err)
	}
}

func TestGetBuildMissingReturnsBuildNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)
	_, err := client.GetBuild(context.Background(), domain.BuildRef{Org: "work", Job: "demo", Number: 7})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "BUILD_NOT_FOUND" {
		t.Fatalf("%T %v", err, err)
	}
}

func TestGetBuildStagesNormalizesPipelineResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/job/demo/7/wfapi/describe" {
			t.Errorf("path %s", r.URL.Path)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"stages":[{"id":"9","name":"test","status":"IN_PROGRESS","startTimeMillis":1000,"durationMillis":3000},{"id":"12","name":"deploy","status":"FAILED","startTimeMillis":5000,"endTimeMillis":8000,"durationMillis":3000,"error":{"type":"hudson.AbortException","message":"deploy failed"}}]}`))
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)

	stages, err := client.GetBuildStages(context.Background(), domain.BuildRef{Org: "work", Job: "demo", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	if !stages.Available || len(stages.Stages) != 2 {
		t.Fatalf("stages %#v", stages)
	}
	if first := stages.Stages[0]; first.ID != "9" || first.Status != domain.StageRunning || first.StartedAt.UnixMilli() != 1000 || first.EndedAt.UnixMilli() != 4000 || first.DurationMS != 3000 {
		t.Fatalf("first %#v", first)
	}
	if second := stages.Stages[1]; second.Status != domain.StageFailure || second.ErrorType != "hudson.AbortException" || second.ErrorMessage != "deploy failed" || second.EndedAt.UnixMilli() != 8000 {
		t.Fatalf("second %#v", second)
	}
}

func TestGetBuildStagesTreatsMissingPipelinePluginAsUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/7/wfapi/describe":
			w.WriteHeader(http.StatusNotFound)
		case "/job/demo/7/api/json":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"number":7,"building":false}`))
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)

	stages, err := client.GetBuildStages(context.Background(), domain.BuildRef{Org: "work", Job: "demo", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	if stages.Available || stages.UnavailableReason == "" || len(stages.Stages) != 0 {
		t.Fatalf("stages %#v", stages)
	}
}

func TestGetBuildStagesReturnsBuildNotFoundWhenPipelineEndpointAndBuildAreMissing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)

	_, err := client.GetBuildStages(context.Background(), domain.BuildRef{Org: "work", Job: "demo", Number: 7})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "BUILD_NOT_FOUND" {
		t.Fatalf("%T %v", err, err)
	}
}

func TestOpenBuildLogStreamsConsoleTextAndMapsMissingBuild(t *testing.T) {
	firstChunk := make(chan struct{})
	allowFinish := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/7/consoleText":
			w.Write([]byte("first"))
			if flush, ok := w.(http.Flusher); ok {
				flush.Flush()
			}
			close(firstChunk)
			<-allowFinish
			w.Write([]byte(" second"))
		case "/job/demo/8/consoleText":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)

	stream, err := client.OpenBuildLog(context.Background(), domain.BuildRef{Org: "work", Job: "demo", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	<-firstChunk
	buffer := make([]byte, 5)
	if _, err := io.ReadFull(stream, buffer); err != nil || string(buffer) != "first" {
		t.Fatalf("first chunk %q %v", buffer, err)
	}
	close(allowFinish)
	data, err := io.ReadAll(stream)
	if err != nil || string(data) != " second" {
		t.Fatalf("remaining %q %v", data, err)
	}
	_, err = client.OpenBuildLog(context.Background(), domain.BuildRef{Org: "work", Job: "demo", Number: 8})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "BUILD_NOT_FOUND" {
		t.Fatalf("%T %v", err, err)
	}
}

func TestGetBuildStageLogPreservesNodeOrderAndTruncation(t *testing.T) {
	for _, more := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "truncated"}[more], func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/job/demo/7/execution/node/9/wfapi/describe":
					w.Write([]byte(`{"id":"9","name":"test","status":"SUCCESS","stageFlowNodes":[{"id":"12","name":"Shell Script","_links":{"log":{"href":"https://untrusted.invalid/log"}}},{"id":"13","name":"End of Block","_links":{}},{"id":"10","name":"Print Message","_links":{"log":{"href":"/job/demo/7/execution/node/10/wfapi/log"}}}]}`))
				case "/job/demo/7/execution/node/12/wfapi/log":
					json.NewEncoder(w).Encode(map[string]any{"nodeId": "12", "text": "first\n", "hasMore": more})
				case "/job/demo/7/execution/node/10/wfapi/log":
					w.Write([]byte(`{"nodeId":"10","text":"second\n","hasMore":false}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client, _ := New(server.URL, "user", "token", nil)
			log, err := client.GetBuildStageLog(context.Background(), domain.BuildStageLogInput{Ref: domain.BuildRef{Org: "work", Job: "demo", Number: 7}, StageID: "9"})
			if err != nil {
				t.Fatal(err)
			}
			want := []domain.BuildStageNodeLog{{Order: 0, NodeID: "12", Text: "first\n", HasMore: more}, {Order: 2, NodeID: "10", Text: "second\n"}}
			if log.Complete == more || !reflect.DeepEqual(log.Nodes, want) {
				t.Fatalf("log %#v, want nodes %#v and complete %t", log, want, !more)
			}
			wantPaths := []string{"/job/demo/7/execution/node/9/wfapi/describe", "/job/demo/7/execution/node/12/wfapi/log", "/job/demo/7/execution/node/10/wfapi/log"}
			if !reflect.DeepEqual(paths, wantPaths) {
				t.Fatalf("paths %v", paths)
			}
		})
	}
}

func TestGetBuildStageLogNormalizesHTML(t *testing.T) {
	for _, tt := range []struct{ name, html, want string }{
		{"annotations", `<span class="pipeline-node-10">[Pipeline] </span><span class="console-note">error</span>`, "[Pipeline] error"},
		{"entities", `a&lt;b &amp; c&gt;d &#39;quoted&#39; &quot;text&quot;`, `a<b & c>d 'quoted' "text"`},
		{"quoted tag attributes", `<a title="a > b" href='?q=x>y'>link</a> tail`, "link tail"},
		{"multiline", "<span>first\nsecond</span><br>third<BR />fourth\n", "first\nsecond\nthird\nfourth\n"},
		{"empty markup", `<span class="console-note"></span>`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/describe") {
					w.Write([]byte(`{"id":"9","stageFlowNodes":[{"id":"10","_links":{"log":{"href":"/job/demo/7/execution/node/10/wfapi/log"}}}]}`))
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"nodeId": "10", "text": tt.html, "hasMore": false})
			}))
			defer server.Close()
			client, _ := New(server.URL, "user", "token", nil)
			log, err := client.GetBuildStageLog(context.Background(), domain.BuildStageLogInput{Ref: domain.BuildRef{Job: "demo", Number: 7}, StageID: "9"})
			if err != nil || len(log.Nodes) != 1 || log.Nodes[0].Text != tt.want {
				t.Fatalf("log %#v, error %v, want text %q", log, err, tt.want)
			}
		})
	}
}

func TestGetBuildStageLogPropagatesChildFetchError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/job/demo/7/execution/node/9/wfapi/describe":
			w.Write([]byte(`{"id":"9","stageFlowNodes":[{"id":"10","_links":{"log":{"href":"/log"}}},{"id":"11","_links":{"log":{"href":"/log"}}}]}`))
		case "/job/demo/7/execution/node/11/wfapi/log":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.Write([]byte(`{"nodeId":"10","text":"first\n","hasMore":false}`))
		}
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)
	log, err := client.GetBuildStageLog(context.Background(), domain.BuildStageLogInput{Ref: domain.BuildRef{Job: "demo", Number: 7}, StageID: "9"})
	if err == nil || log.Complete || len(log.Nodes) != 0 {
		t.Fatalf("partial stage was accepted: %#v, %v", log, err)
	}
}

func TestGetBuildStageLogRejectsUnsafeNodeIDs(t *testing.T) {
	for _, id := range []string{"", "..", "9/../10", "%2e%2e", "https://untrusted.invalid"} {
		t.Run(id, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"stageFlowNodes": []any{map[string]any{"id": id, "_links": map[string]any{"log": map[string]string{"href": "/log"}}}}})
			}))
			defer server.Close()
			client, _ := New(server.URL, "user", "token", nil)
			input := domain.BuildStageLogInput{Ref: domain.BuildRef{Job: "demo", Number: 7}, StageID: "9"}
			if _, err := client.GetBuildStageLog(context.Background(), input); err == nil {
				t.Error("unsafe child ID accepted")
			}
			if !reflect.DeepEqual(paths, []string{"/job/demo/7/execution/node/9/wfapi/describe"}) {
				t.Errorf("paths %v", paths)
			}
			paths = nil
			input.StageID = id
			if _, err := client.GetBuildStageLog(context.Background(), input); err == nil || len(paths) != 0 {
				t.Errorf("unsafe stage ID fetched: paths %v, error %v", paths, err)
			}
		})
	}
}

func TestGetBuildStageLogWithoutLoggedChildrenStaysEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/describe") {
			w.Write([]byte(`{"id":"9","stageFlowNodes":[{"id":"10","_links":{}}]}`))
			return
		}
		w.Write([]byte(`{"nodeId":"9","text":"stage heading\n","hasMore":false}`))
	}))
	defer server.Close()
	client, _ := New(server.URL, "user", "token", nil)
	log, err := client.GetBuildStageLog(context.Background(), domain.BuildStageLogInput{Ref: domain.BuildRef{Job: "demo", Number: 7}, StageID: "9"})
	if err != nil || len(log.Nodes) != 0 {
		t.Fatalf("stage without logged children: %#v, %v", log, err)
	}
}

type failingTransport struct{ err error }

func (t failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, t.err }

func TestUnreachableHostReturnsOrgUnreachable(t *testing.T) {
	client, _ := New("http://jenkins.invalid", "user", "token", &http.Client{Transport: failingTransport{err: errors.New("dial tcp: connection refused")}})
	_, err := client.ListBuilds(context.Background(), domain.ListBuildsInput{Ref: domain.JobRef{Org: "work", Path: "demo"}})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "ORG_UNREACHABLE" {
		t.Fatalf("%T %v", err, err)
	}
}
