package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/logsnapshot"
)

func run(ctx context.Context, service *app.Service, transport mcp.Transport) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	manager, err := logsnapshot.New(logsnapshot.Config{
		TTL: 30 * time.Minute, ItemQuota: 256 << 20, ProcessQuota: 1 << 30,
		Fetch: logsnapshot.Fetchers{
			GetBuild: service.GetBuild, OpenLog: service.OpenLog,
			Log: func(ctx context.Context, build, org string, offset int64, limit int) (domain.BuildLogChunk, error) {
				return service.Log(ctx, build, org, offset, int64(limit))
			},
			BuildStages: service.BuildStages, BuildStageLog: service.BuildStageLog,
		},
	})
	if err != nil {
		cancel()
		return snapshotError(err)
	}
	defer func() {
		// Stop request work before Close waits for admitted snapshot operations.
		cancel()
		err = errors.Join(err, manager.Close())
	}()
	return registerTools(&Server{Service: service, Snapshots: manager, waitContext: ctx}).Run(ctx, transport)
}

type SnapshotInput struct {
	Build      *string `json:"build,omitempty" jsonschema:"Required when opening a snapshot; omit when refreshing."`
	Org        *string `json:"org,omitempty"`
	StageID    *string `json:"stageId,omitempty"`
	SnapshotID *string `json:"snapshotId,omitempty" jsonschema:"Required only when refresh=true."`
	Refresh    bool    `json:"refresh,omitempty"`
}

type SnapshotOutput struct {
	SnapshotID     string    `json:"snapshotId"`
	Build          string    `json:"build"`
	Generation     uint64    `json:"generation"`
	ByteCount      int64     `json:"byteCount"`
	LineCount      int64     `json:"lineCount"`
	Complete       bool      `json:"complete"`
	ScopeRequested string    `json:"scopeRequested"`
	ScopeApplied   bool      `json:"scopeApplied"`
	FallbackReason string    `json:"fallbackReason"`
	ExpiresAt      time.Time `json:"expiresAt"`
}
type SnapshotResult struct {
	Data SnapshotOutput `json:"data"`
}
type StageOutput struct {
	StageSupport bool                `json:"stageSupport"`
	Stages       []domain.BuildStage `json:"stages"`
}
type StageResult struct {
	Data StageOutput `json:"data"`
}
type QueryResult struct {
	Data logsnapshot.QueryResult `json:"data"`
}

type QueryInput struct {
	SnapshotID    string  `json:"snapshotId"`
	Mode          string  `json:"mode" jsonschema:"search, read, or tail"`
	Pattern       *string `json:"pattern,omitempty" jsonschema:"Required for search only."`
	Regex         *bool   `json:"regex,omitempty" jsonschema:"Search only; defaults to false (literal)."`
	CaseSensitive *bool   `json:"caseSensitive,omitempty" jsonschema:"Search only; defaults to false."`
	BeforeLines   *int    `json:"beforeLines,omitempty" jsonschema:"Search only; defaults to 2."`
	AfterLines    *int    `json:"afterLines,omitempty" jsonschema:"Search only; defaults to 5."`
	Limit         *int    `json:"limit,omitempty" jsonschema:"Search match limit; defaults to 20."`
	StartLine     *int64  `json:"startLine,omitempty" jsonschema:"Required for read only; first line is 1."`
	LineCount     *int    `json:"lineCount,omitempty" jsonschema:"Read or tail only; defaults to 100."`
	Cursor        string  `json:"cursor,omitempty"`
}

// Decode keys separately because a pointer cannot distinguish null from absent.
type argumentKeys map[string]json.RawMessage

func argumentPresence(request *mcp.CallToolRequest) (argumentKeys, error) {
	if request == nil || request.Params == nil || len(request.Params.Arguments) == 0 {
		return nil, nil
	}
	var keys argumentKeys
	if err := json.Unmarshal(request.Params.Arguments, &keys); err != nil {
		return nil, errs.InvalidArgument("tool arguments must be an object")
	}
	return keys, nil
}

func (keys argumentKeys) hasAny(names ...string) bool {
	for _, name := range names {
		if _, present := keys[name]; present {
			return true
		}
	}
	return false
}

func (s *Server) buildStageList(ctx context.Context, _ *mcp.CallToolRequest, input BuildInput) (*mcp.CallToolResult, StageResult, error) {
	stages, err := s.Service.BuildStages(ctx, input.Build, input.Org)
	if err != nil {
		return toolError(err), StageResult{Data: StageOutput{Stages: []domain.BuildStage{}}}, nil
	}
	if stages.Stages == nil {
		stages.Stages = []domain.BuildStage{}
	}
	return nil, StageResult{Data: StageOutput{StageSupport: stages.Available, Stages: stages.Stages}}, nil
}

func value[T any](p *T, fallback T) T {
	if p != nil {
		return *p
	}
	return fallback
}

func (s *Server) buildLogSnapshot(ctx context.Context, request *mcp.CallToolRequest, input SnapshotInput) (*mcp.CallToolResult, SnapshotResult, error) {
	supplied, err := argumentPresence(request)
	if err != nil {
		return toolError(err), SnapshotResult{}, nil
	}
	var snapshot logsnapshot.Snapshot
	if input.Refresh {
		if input.SnapshotID == nil || *input.SnapshotID == "" || supplied.hasAny("build", "org", "stageId") {
			return toolError(errs.InvalidArgument("refresh requires snapshotId and rejects build, org, and stageId")), SnapshotResult{}, nil
		}
		snapshot, err = s.Snapshots.Refresh(ctx, *input.SnapshotID)
	} else {
		if input.Build == nil || *input.Build == "" || supplied.hasAny("snapshotId") {
			return toolError(errs.InvalidArgument("opening a snapshot requires build and rejects snapshotId")), SnapshotResult{}, nil
		}
		var detail domain.BuildDetail
		detail, err = s.Service.GetBuild(ctx, *input.Build, value(input.Org, ""))
		if err == nil {
			snapshot, err = s.Snapshots.Open(ctx, logsnapshot.OpenRequest{Selector: detail.Ref.String(), Org: detail.Ref.Org, StageID: value(input.StageID, "")})
		}
	}
	if err != nil {
		return toolError(snapshotError(err)), SnapshotResult{}, nil
	}
	scope := snapshot.StageID
	if scope == "" {
		scope = "build"
	}
	return nil, SnapshotResult{Data: SnapshotOutput{
		SnapshotID: snapshot.ID, Build: snapshot.Build, Generation: snapshot.Generation,
		ByteCount: snapshot.ByteCount, LineCount: snapshot.LineCount, Complete: snapshot.Complete,
		ScopeRequested: scope, ScopeApplied: snapshot.ScopeApplied, FallbackReason: snapshot.ScopeReason, ExpiresAt: snapshot.ExpiresAt,
	}}, nil
}

func (input QueryInput) request(supplied argumentKeys) (logsnapshot.QueryRequest, error) {
	q := logsnapshot.QueryRequest{SnapshotID: input.SnapshotID, Mode: input.Mode, Cursor: input.Cursor}
	if input.SnapshotID == "" {
		return q, logsnapshot.ErrInvalidQuery
	}
	switch input.Mode {
	case "search":
		if supplied.hasAny("startLine", "lineCount") {
			return q, logsnapshot.ErrInvalidQuery
		}
		q.Pattern = value(input.Pattern, "")
		q.Regex = value(input.Regex, false)
		q.CaseSensitive = value(input.CaseSensitive, false)
		q.Before = value(input.BeforeLines, 2)
		q.After = value(input.AfterLines, 5)
		q.Limit = value(input.Limit, 20)
	case "read", "tail":
		if supplied.hasAny("pattern", "regex", "caseSensitive", "beforeLines", "afterLines", "limit") || input.Mode == "tail" && supplied.hasAny("startLine") {
			return q, logsnapshot.ErrInvalidQuery
		}
		q.StartLine = value(input.StartLine, 0)
		q.Limit = value(input.LineCount, 100)
	default:
		return q, logsnapshot.ErrInvalidQuery
	}
	return q, nil
}

func (s *Server) buildLogQuery(ctx context.Context, call *mcp.CallToolRequest, input QueryInput) (*mcp.CallToolResult, QueryResult, error) {
	empty := QueryResult{Data: logsnapshot.QueryResult{Excerpts: []logsnapshot.Excerpt{}}}
	supplied, err := argumentPresence(call)
	if err != nil {
		return toolError(err), empty, nil
	}
	request, err := input.request(supplied)
	if err != nil {
		return toolError(snapshotError(err)), empty, nil
	}
	data, err := s.Snapshots.Query(ctx, request)
	if err != nil {
		return toolError(snapshotError(err)), empty, nil
	}
	if data.Excerpts == nil {
		data.Excerpts = []logsnapshot.Excerpt{}
	}
	return nil, QueryResult{Data: data}, nil
}

func snapshotError(err error) error {
	if err == nil {
		return nil
	}
	var coded *errs.Error
	if errors.As(err, &coded) {
		return err
	}
	for _, known := range []struct {
		sentinel      error
		code, message string
	}{
		{logsnapshot.ErrSnapshotNotFound, "SNAPSHOT_NOT_FOUND", "snapshot was not found or has expired"},
		{logsnapshot.ErrStageNotFound, "STAGE_NOT_FOUND", "stage was not found"},
		{logsnapshot.ErrInvalidPattern, "INVALID_PATTERN", "search pattern is invalid"},
		{logsnapshot.ErrStaleCursor, "STALE_CURSOR", "cursor is invalid for this query or snapshot generation"},
		{logsnapshot.ErrLogTooLarge, "LOG_TOO_LARGE", "log exceeds the snapshot size limit"},
		{logsnapshot.ErrLogStorageLimit, "LOG_STORAGE_LIMIT", "snapshot storage limit reached"},
		{logsnapshot.ErrInvalidQuery, "INVALID_ARGUMENT", "query fields are invalid for this mode"},
	} {
		if errors.Is(err, known.sentinel) {
			return errs.Wrap(errs.Input, known.code, known.message, err)
		}
	}
	return errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "local snapshot operation failed", err)
}
