package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/logsnapshot"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/provider"
	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type logProvider struct {
	provider.Provider
	text     string
	stages   domain.BuildStages
	stageErr error
	openErr  error
	logLimit int64
	opened   []domain.BuildRef
}

func (p *logProvider) GetBuild(_ context.Context, ref domain.BuildRef) (domain.BuildDetail, error) {
	// Resolve to a different canonical number to catch using the input selector.
	ref.Number = 41
	return domain.BuildDetail{BuildSummary: domain.BuildSummary{Ref: ref}}, nil
}
func (p *logProvider) OpenBuildLog(_ context.Context, ref domain.BuildRef) (io.ReadCloser, error) {
	p.opened = append(p.opened, ref)
	return io.NopCloser(strings.NewReader(p.text)), p.openErr
}
func (p *logProvider) GetBuildStages(_ context.Context, _ domain.BuildRef) (domain.BuildStages, error) {
	return p.stages, p.stageErr
}
func (p *logProvider) GetBuildStageLog(_ context.Context, _ domain.BuildStageLogInput) (domain.BuildStageLog, error) {
	return domain.BuildStageLog{}, errors.New("private https://endpoint/token /tmp/private")
}
func (p *logProvider) GetBuildLog(_ context.Context, input domain.BuildLogInput) (domain.BuildLogChunk, error) {
	p.logLimit = input.LimitBytes
	return domain.BuildLogChunk{Text: "legacy"}, nil
}
func logService(p *logProvider) *app.Service {
	store := configstore.New(orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{
		"work": {URL: "https://work.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
	}}, "config.toml")
	return app.New(store.Load, "", nil, func(string, orgconfig.Org, string) (provider.Provider, error) { return p, nil })
}
func logSession(t *testing.T, p *logProvider) (*mcp.ClientSession, context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- run(ctx, logService(p), serverTransport) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	return session, ctx
}
func callLog(t *testing.T, ctx context.Context, s *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func logData(t *testing.T, r *mcp.CallToolResult) map[string]any {
	t.Helper()
	if r.IsError {
		t.Fatalf("tool error: %s", r.Content[0].(*mcp.TextContent).Text)
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.Content[0].(*mcp.TextContent).Text), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func TestLogToolsSchemasAndCanonicalRefresh(t *testing.T) {
	p := &logProvider{text: "before\nerror\nafter\n", stages: domain.BuildStages{Available: true, Stages: []domain.BuildStage{{ID: "7", Name: "Build"}, {ID: "9", Name: "Test"}}}}
	s, ctx := logSession(t, p)
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"build_stage_list", "build_log_snapshot", "build_log_query"} {
		var found *mcp.Tool
		for _, tool := range list.Tools {
			if tool.Name == name {
				found = tool
			}
		}
		if found == nil {
			t.Fatalf("missing tool %s", name)
		}
		if found.Description == "" || !found.Annotations.ReadOnlyHint || !found.Annotations.IdempotentHint {
			t.Fatalf("metadata: %#v", found)
		}
		for _, schema := range []any{found.InputSchema, found.OutputSchema} {
			if m, ok := schema.(map[string]any); !ok || m["type"] != "object" {
				t.Fatalf("schema: %#v", schema)
			}
		}
	}
	stages := logData(t, callLog(t, ctx, s, "build_stage_list", map[string]any{"build": "folder/job#7"}))
	if stages["stageSupport"] != true || stages["stages"].([]any)[0].(map[string]any)["id"] != "7" {
		t.Fatalf("stages: %#v", stages)
	}
	data := logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "folder/job#7", "stageId": "9"}))
	for _, key := range []string{"snapshotId", "build", "generation", "byteCount", "lineCount", "complete", "scopeRequested", "scopeApplied", "fallbackReason", "expiresAt"} {
		if _, ok := data[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	if len(data) != 10 || data["build"] != "work::folder/job#41" || data["scopeRequested"] != "9" || data["scopeApplied"] != false {
		t.Fatalf("snapshot: %#v", data)
	}
	if strings.Contains(data["fallbackReason"].(string), "private") {
		t.Fatal("provider details leaked")
	}
	expires, err := time.Parse(time.RFC3339Nano, data["expiresAt"].(string))
	if err != nil || time.Until(expires) < 29*time.Minute || time.Until(expires) > 31*time.Minute {
		t.Fatalf("expiry: %v %v", expires, err)
	}
	id := data["snapshotId"]
	refresh := logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"snapshotId": id, "refresh": true}))
	if refresh["snapshotId"] != id || refresh["generation"] != float64(2) || refresh["build"] != "work::folder/job#41" || refresh["scopeRequested"] != "9" {
		t.Fatalf("refresh: %#v", refresh)
	}
	for _, ref := range p.opened {
		if ref.String() != "work::folder/job#41" {
			t.Errorf("opened unresolved ref %s", ref)
		}
	}
}

func TestLogQueryDefaultsValidationAndWireBound(t *testing.T) {
	text := "before 1\nbefore 2\nERROR marker\nafter 1\nafter 2\nafter 3\nafter 4\nafter 5\nafter 6\n" + strings.Repeat("ordinary\n", 150)
	p := &logProvider{text: text}
	s, ctx := logSession(t, p)
	id := logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "job#7"}))["snapshotId"]
	query := func(args map[string]any) *mcp.CallToolResult {
		args["snapshotId"] = id
		return callLog(t, ctx, s, "build_log_query", args)
	}
	search := logData(t, query(map[string]any{"mode": "search", "pattern": "error"}))
	lines := search["excerpts"].([]any)[0].(map[string]any)["lines"].([]any)
	if len(lines) != 8 || lines[0].(map[string]any)["line"] != float64(1) || lines[7].(map[string]any)["line"] != float64(8) {
		t.Fatalf("default context: %#v", lines)
	}
	search = logData(t, query(map[string]any{"mode": "search", "pattern": "ordinary"}))
	if len(search["matchLines"].([]any)) != 20 || search["cursor"] == nil {
		t.Fatalf("default search limit: %#v", search)
	}
	page := logData(t, query(map[string]any{"mode": "search", "pattern": "ordinary", "cursor": search["cursor"]}))
	if page["matchLines"].([]any)[0] != float64(30) {
		t.Fatalf("search page: %#v", page)
	}
	for _, mode := range []string{"read", "tail"} {
		args := map[string]any{"mode": mode}
		if mode == "read" {
			args["startLine"] = 1
		}
		data := logData(t, query(args))
		if got := len(data["excerpts"].([]any)[0].(map[string]any)["lines"].([]any)); got != 100 {
			t.Errorf("%s count=%d", mode, got)
		}
		args["lineCount"] = 2
		data = logData(t, query(args))
		if got := len(data["excerpts"].([]any)[0].(map[string]any)["lines"].([]any)); got != 2 {
			t.Errorf("%s lineCount=%d", mode, got)
		}
	}
	for _, args := range []map[string]any{
		{"mode": "tail", "regex": false}, {"mode": "read", "startLine": 1, "beforeLines": 0},
		{"mode": "tail", "limit": 1}, {"mode": "tail", "pattern": ""}, {"mode": "tail", "startLine": 0},
		{"mode": "search", "pattern": "error", "lineCount": 1}, {"mode": "search", "pattern": "error", "startLine": 0},
		{"mode": "read"}, {"mode": "tail", "lineCount": -1}, {"mode": "unknown"},
	} {
		r := query(args)
		if !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "INVALID_ARGUMENT") {
			t.Errorf("accepted invalid query %#v: %#v", args, r)
		}
	}
	// Full SDK result duplicates JSON as text and structured content. Use worst-case escaping.
	p.text = strings.Repeat("\"\\\t<&\x00", 10000) + "\n" + strings.Repeat("x\n", 2000)
	id = logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "job#7"}))["snapshotId"]
	for _, args := range []map[string]any{{"mode": "read", "startLine": 1, "lineCount": 1000}, {"mode": "search", "pattern": "x", "beforeLines": 1000, "afterLines": 1000, "limit": 1000}} {
		r := query(args)
		data := logData(t, r)
		if data["truncated"] != true {
			t.Fatal("expected truncation")
		}
		encoded, err := json.Marshal(r)
		if err != nil || len(encoded) > 16384 {
			t.Fatalf("wire bytes=%d err=%v", len(encoded), err)
		}
		if len(r.Content[0].(*mcp.TextContent).Text) > 16384 {
			t.Fatal("text content too large")
		}
		t.Logf("%s complete CallToolResult=%d bytes; TextContent=%d bytes", args["mode"], len(encoded), len(r.Content[0].(*mcp.TextContent).Text))
	}
}

func TestSnapshotPublicFailuresAndEmptySearch(t *testing.T) {
	p := &logProvider{text: "a\nb\nc\n", stages: domain.BuildStages{Available: true, Stages: []domain.BuildStage{{ID: "1"}}}}
	s, ctx := logSession(t, p)
	id := logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "job#7"}))["snapshotId"]
	data := logData(t, callLog(t, ctx, s, "build_log_query", map[string]any{"snapshotId": id, "mode": "search", "pattern": "missing"}))
	if len(data["excerpts"].([]any)) != 0 {
		t.Fatal("empty search returned excerpts")
	}
	read := logData(t, callLog(t, ctx, s, "build_log_query", map[string]any{"snapshotId": id, "mode": "read", "startLine": 1, "lineCount": 1}))
	_ = logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"snapshotId": id, "refresh": true}))
	for _, tc := range []struct {
		name, code string
		args       map[string]any
	}{
		{"build_log_query", "SNAPSHOT_NOT_FOUND", map[string]any{"snapshotId": "missing", "mode": "tail"}},
		{"build_log_query", "INVALID_PATTERN", map[string]any{"snapshotId": id, "mode": "search", "regex": true, "pattern": "["}},
		{"build_log_query", "STALE_CURSOR", map[string]any{"snapshotId": id, "mode": "read", "startLine": 1, "lineCount": 1, "cursor": read["cursor"]}},
		{"build_log_snapshot", "SNAPSHOT_NOT_FOUND", map[string]any{"snapshotId": "missing", "refresh": true}},
		{"build_log_snapshot", "STAGE_NOT_FOUND", map[string]any{"build": "job#7", "stageId": "missing"}},
		{"build_log_snapshot", "ORG_CONFLICT", map[string]any{"build": "work::job#7", "org": "other"}},
		{"build_stage_list", "ORG_CONFLICT", map[string]any{"build": "work::job#7", "org": "other"}},
	} {
		r := callLog(t, ctx, s, tc.name, tc.args)
		if !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, `"code":"`+tc.code+`"`) {
			t.Errorf("%s: %#v", tc.code, r)
		}
	}
	for _, stageErr := range []error{errors.New("private https://endpoint/token /tmp/private"), nil} {
		p.stageErr = stageErr
		p.stages = domain.BuildStages{UnavailableReason: "private https://endpoint/token /tmp/private"}
		data := logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "job#7", "stageId": "1"}))
		if data["scopeApplied"] != false || strings.Contains(data["fallbackReason"].(string), "private") {
			t.Fatalf("unsafe fallback: %#v", data)
		}
	}
	p.openErr = errors.New("/tmp/private")
	r := callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "job#7"})
	if !r.IsError || strings.Contains(r.Content[0].(*mcp.TextContent).Text, "private") {
		t.Fatal("unsafe local error")
	}
}

func TestSnapshotInputErrorsAndLegacyDefault(t *testing.T) {
	p := &logProvider{text: "line\n"}
	s, ctx := logSession(t, p)
	for _, args := range []map[string]any{
		{}, {"refresh": true}, {"snapshotId": "id"}, {"refresh": true, "snapshotId": "id", "build": "job#7"},
		{"refresh": true, "snapshotId": "id", "org": ""}, {"refresh": true, "snapshotId": "id", "stageId": ""},
	} {
		r := callLog(t, ctx, s, "build_log_snapshot", args)
		if !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "INVALID_ARGUMENT") {
			t.Errorf("accepted %#v", args)
		}
	}
	for _, args := range []map[string]any{{"build": "job#7"}, {"build": "job#7", "limitBytes": 0}, {"build": "job#7", "limitBytes": 123}} {
		_ = logData(t, callLog(t, ctx, s, "build_log", args))
		want := int64(8192)
		if limit, present := args["limitBytes"]; present {
			want = int64(limit.(int))
		}
		if p.logLimit != want {
			t.Errorf("limit=%d want=%d", p.logLimit, want)
		}
	}
	_, err := logService(p).Log(ctx, "job#7", "", 0, 0)
	if err != nil || p.logLimit != 0 {
		t.Fatalf("application default changed: %d %v", p.logLimit, err)
	}
}

func TestSnapshotAndQueryRejectIrrelevantNullFields(t *testing.T) {
	s, ctx := logSession(t, &logProvider{text: "needle\n"})
	id := logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "job#7"}))["snapshotId"]
	assertInvalid := func(t *testing.T, tool string, args map[string]any) {
		t.Helper()
		r := callLog(t, ctx, s, tool, args)
		if !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, `"code":"INVALID_ARGUMENT"`) {
			t.Fatalf("accepted irrelevant null field: %#v", args)
		}
	}
	for _, key := range []string{"build", "org", "stageId"} {
		t.Run("refresh/"+key, func(t *testing.T) {
			assertInvalid(t, "build_log_snapshot", map[string]any{"snapshotId": id, "refresh": true, key: nil})
		})
	}
	t.Run("open/snapshotId", func(t *testing.T) {
		assertInvalid(t, "build_log_snapshot", map[string]any{"build": "job#7", "snapshotId": nil})
	})
	for _, mode := range []string{"search", "read", "tail"} {
		keys := []string{"pattern", "regex", "caseSensitive", "beforeLines", "afterLines", "limit"}
		if mode == "search" {
			keys = []string{"startLine", "lineCount"}
		}
		if mode == "tail" {
			keys = append(keys, "startLine")
		}
		for _, key := range keys {
			t.Run(mode+"/"+key, func(t *testing.T) {
				args := map[string]any{"snapshotId": id, "mode": mode, key: nil}
				if mode == "read" {
					args["startLine"] = 1
				}
				if mode == "search" {
					args["pattern"] = "needle"
				}
				assertInvalid(t, "build_log_query", args)
			})
		}
	}
}

func TestSnapshotErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{logsnapshot.ErrSnapshotNotFound, "SNAPSHOT_NOT_FOUND"}, {logsnapshot.ErrStageNotFound, "STAGE_NOT_FOUND"},
		{logsnapshot.ErrInvalidPattern, "INVALID_PATTERN"}, {logsnapshot.ErrStaleCursor, "STALE_CURSOR"},
		{logsnapshot.ErrLogTooLarge, "LOG_TOO_LARGE"}, {logsnapshot.ErrLogStorageLimit, "LOG_STORAGE_LIMIT"},
		{logsnapshot.ErrInvalidQuery, "INVALID_ARGUMENT"}, {logsnapshot.ErrClosed, "LOCAL_RUNTIME_ERROR"},
		{errors.New("/tmp/secret https://private"), "LOCAL_RUNTIME_ERROR"},
		{errs.New(errs.Provider, "AUTH_FAILED", "authentication failed"), "AUTH_FAILED"},
	} {
		public := errs.PublicError(snapshotError(errors.Join(tc.err, errors.New("/tmp/private"))))
		if public.Code != tc.code || strings.Contains(public.Message, "private") || strings.Contains(public.Message, "secret") {
			t.Errorf("%v: %#v", tc.err, public)
		}
	}
}

func TestSnapshotLifecycleCleanupAndJoinedErrors(t *testing.T) {
	for _, obstruct := range []bool{false, true} {
		t.Run(map[bool]string{false: "clean", true: "failed cleanup"}[obstruct], func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("TMPDIR", root)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			st, ct := mcp.NewInMemoryTransports()
			done := make(chan error, 1)
			go func() { done <- run(ctx, logService(&logProvider{text: "line\n"}), st) }()
			s, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			_ = logData(t, callLog(t, ctx, s, "build_log_snapshot", map[string]any{"build": "job#7"}))
			files, err := os.ReadDir(root)
			if err != nil || len(files) != 1 {
				t.Fatalf("snapshot files=%v err=%v", files, err)
			}
			directory := filepath.Join(root, files[0].Name())
			files, err = os.ReadDir(directory)
			if err != nil || len(files) != 1 {
				t.Fatalf("snapshot directory files=%v err=%v", files, err)
			}
			if obstruct {
				path := filepath.Join(directory, files[0].Name())
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(path, "obstruction"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			cancel()
			select {
			case err = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown hung")
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("lost server error: %v", err)
			}
			var pathErr *os.PathError
			if errors.As(err, &pathErr) != obstruct {
				t.Fatalf("cleanup error mismatch: %v", err)
			}
			if !obstruct {
				files, err = os.ReadDir(root)
				if err != nil || len(files) != 0 {
					t.Fatalf("files remain: %v %v", files, err)
				}
			}
		})
	}
}
