package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/buildwait"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/logsnapshot"
	"github.com/ygrip/jendral/internal/report"
)

type Server struct {
	Service     *app.Service
	Snapshots   *logsnapshot.Manager
	waitContext context.Context
	waitWatches sync.Map
}
type Result struct {
	Data any `json:"data"`
}
type OrgInput struct {
	Name string `json:"name"`
}
type JobListInput struct {
	Org       string           `json:"org,omitempty"`
	Folder    string           `json:"folder,omitempty"`
	Recursive bool             `json:"recursive,omitempty"`
	Type      []domain.JobType `json:"type,omitempty"`
	Limit     int              `json:"limit,omitempty"`
	Cursor    string           `json:"cursor,omitempty"`
}
type SearchInput struct {
	Query   string `json:"query"`
	Org     string `json:"org,omitempty"`
	AllOrgs bool   `json:"allOrgs,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
}
type JobInput struct {
	Job string `json:"job"`
	Org string `json:"org,omitempty"`
}
type JobGetInput struct {
	Job    string   `json:"job"`
	Org    string   `json:"org,omitempty"`
	Fields []string `json:"fields,omitempty"`
}
type ScanLogInput struct {
	Job        string `json:"job"`
	Org        string `json:"org,omitempty"`
	LimitBytes int64  `json:"limitBytes,omitempty"`
}

type BuildListInput struct {
	Job    string               `json:"job"`
	Org    string               `json:"org,omitempty"`
	Status []domain.BuildStatus `json:"status,omitempty"`
	Limit  int                  `json:"limit,omitempty"`
	Cursor string               `json:"cursor,omitempty"`
	Fields []string             `json:"fields,omitempty"`
}
type BuildInput struct {
	Build string `json:"build"`
	Org   string `json:"org,omitempty"`
}
type BuildGetInput struct {
	Build  string   `json:"build"`
	Org    string   `json:"org,omitempty"`
	Fields []string `json:"fields,omitempty"`
}
type BuildWaitInput struct {
	Build          string `json:"build"`
	Org            string `json:"org,omitempty"`
	StageID        string `json:"stageId,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	Poll           string `json:"poll,omitempty"`
	Sync           bool   `json:"sync,omitempty"`
}
type BuildWaitOutput struct {
	domain.BuildDetail
	WaitedSeconds int64  `json:"waitedSeconds"`
	TimedOut      bool   `json:"timedOut"`
	Reason        string `json:"reason"`
}
type LogInput struct {
	Build      string `json:"build"`
	Org        string `json:"org,omitempty"`
	Offset     int64  `json:"offset,omitempty"`
	LimitBytes int64  `json:"limitBytes,omitempty"`
}
type ArtifactInput struct {
	Build string `json:"build"`
	Path  string `json:"path"`
	Org   string `json:"org,omitempty"`
}
type StartInput struct {
	Job        string         `json:"job"`
	Org        string         `json:"org,omitempty"`
	Parameters map[string]any `json:"parameters,omitempty"`
}
type artifactToken struct {
	V      int    `json:"v"`
	Org    string `json:"org"`
	Job    string `json:"job"`
	Number int    `json:"number"`
	Path   string `json:"path"`
}

func boolPointer(value bool) *bool { return &value }
func annotation(readOnly, destructive, idempotent, openWorld bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: boolPointer(destructive), IdempotentHint: idempotent, OpenWorldHint: boolPointer(openWorld)}
}
func Run(ctx context.Context, service *app.Service) error {
	return run(ctx, service, &mcp.StdioTransport{})
}
func registerTools(server *Server) *mcp.Server {
	instructions := "Pass org when no default is configured; use org_list to discover configured organizations.\n" +
		"Selectors accept path#N or Jenkins job/build URLs.\n" +
		"Failure triage order: build_stage_list → build_log_snapshot → build_log_query.\n" +
		"Use build_wait instead of sleep-polling."
	m := mcp.NewServer(&mcp.Implementation{Name: "jendral"}, &mcp.ServerOptions{Instructions: instructions})
	m.AddReceivingMiddleware(piCompatMiddleware)
	read := annotation(true, false, true, true)
	local := annotation(true, false, true, false)
	start := annotation(false, false, false, true)
	scan := annotation(false, false, false, true)

	stop := annotation(false, true, true, true)
	mcp.AddTool(m, &mcp.Tool{Name: "org_list", Description: "List configured Jenkins organizations, including names, URLs, and default status.", Annotations: local}, server.orgList)
	mcp.AddTool(m, &mcp.Tool{Name: "org_get", Description: "Get one configured Jenkins organization by name.", Annotations: local}, server.orgGet)
	mcp.AddTool(m, &mcp.Tool{Name: "job_list", Description: "List Jenkins jobs; org selects an organization, and folder accepts a job path or Jenkins job URL.", Annotations: read}, server.jobList)
	mcp.AddTool(m, &mcp.Tool{Name: "job_search", Description: "Search Jenkins jobs by query; pass org to search one organization or allOrgs=true to search all.", Annotations: read}, server.search)
	mcp.AddTool(m, &mcp.Tool{Name: "job_get", Description: "Get Jenkins job details; job accepts a path or Jenkins job URL, and org selects an organization.", Annotations: read}, server.jobGet)
	mcp.AddTool(m, &mcp.Tool{Name: "job_parameters", Description: "List a job's build parameters; job accepts a path or Jenkins job URL, and org selects an organization.", Annotations: read}, server.parameters)
	mcp.AddTool(m, &mcp.Tool{Name: "build_list", Description: "List build history for a job path or Jenkins job URL; pass org to select an organization.", Annotations: read}, server.buildList)
	mcp.AddTool(m, &mcp.Tool{Name: "build_get", Description: "Get build details for build path#N or a Jenkins build URL; pass org to select an organization.", Annotations: read}, server.buildGet)
	mcp.AddTool(m, &mcp.Tool{Name: "build_wait", Description: "Schedule a detached wait for an exact build or stage. Returns a task receipt immediately. poll duration defaults 5s; sync=true explicitly uses the legacy blocking call.", Annotations: start}, server.scheduleWait)
	mcp.AddTool(m, &mcp.Tool{Name: "build_wait_status", Description: "Read durable wait receipt/results by ID", Annotations: local}, server.waitStatus)
	mcp.AddTool(m, &mcp.Tool{Name: "build_wait_result", Description: "Read durable wait receipt/results by ID", Annotations: local}, server.waitStatus)
	mcp.AddTool(m, &mcp.Tool{Name: "build_wait_list", Description: "List local wait task receipts", Annotations: local}, server.waitList)
	mcp.AddTool(m, &mcp.Tool{Name: "build_wait_cancel", Description: "Cancel polling only, not the Jenkins build", Annotations: start}, server.waitCancel)
	mcp.AddTool(m, &mcp.Tool{Name: "build_wait_resume", Description: "Recover a detached wait or retry notification", Annotations: start}, server.waitResume)
	mcp.AddTool(m, &mcp.Tool{Name: "build_log", Description: "Read a build log; build accepts path#N or a Jenkins build URL, and org selects an organization.", Annotations: read}, server.log)
	mcp.AddTool(m, &mcp.Tool{Name: "build_stage_list", Description: "Discover Jenkins build stages in execution order. stageSupport=false means stage discovery is unavailable; use a build-wide snapshot.", Annotations: read}, server.buildStageList)
	mcp.AddTool(m, &mcp.Tool{Name: "build_log_snapshot", Description: "Cache Jenkins log bytes locally without returning text. Open with build and optional org/stageId. Refresh only with snapshotId and refresh=true; omit build/org/stageId. Snapshots expire after 30 idle minutes or server shutdown. Inspect scopeApplied and fallbackReason before attributing failures to a stage.", Annotations: read}, server.buildLogSnapshot)
	mcp.AddTool(m, &mcp.Tool{Name: "build_log_query", Description: "Query a local log snapshot. Search defaults: literal, case-insensitive, beforeLines=2, afterLines=5, limit=20. Read requires startLine (1-based); read/tail default lineCount=100. Search uses limit, not lineCount. Read/tail reject all search fields; tail/search reject startLine. Repeat the original query with cursor to continue; refresh invalidates cursors. Complete serialized result is bounded to 16384 bytes.", Annotations: local}, server.buildLogQuery)
	mcp.AddTool(m, &mcp.Tool{Name: "artifact_list", Description: "List artifacts for build path#N or a Jenkins build URL; pass org to select an organization.", Annotations: read}, server.artifacts)
	mcp.AddTool(m, &mcp.Tool{Name: "artifact_get", Description: "Get an artifact by path for build path#N or a Jenkins build URL; pass org to select an organization.", Annotations: read}, server.artifact)
	mcp.AddTool(m, &mcp.Tool{Name: "build_start", Description: "Start a Jenkins job using a job path or Jenkins job URL, with optional org/parameters. Unparameterized first PR builds take no parameters; parameterized jobs require job_parameters first.", Annotations: start}, server.start)
	mcp.AddTool(m, &mcp.Tool{Name: "build_stop", Description: "Stop build path#N or a Jenkins build URL; pass org to select an organization.", Annotations: stop}, server.stop)
	mcp.AddTool(m, &mcp.Tool{Name: "scan_organization", Description: "Trigger a scan for one Jenkins Organization Folder.", Annotations: scan}, server.scanOrganization)
	mcp.AddTool(m, &mcp.Tool{Name: "scan_organization_log", Description: "Read scan log for one Jenkins Organization Folder.", Annotations: read}, server.scanOrganizationLog)
	mcp.AddTool(m, &mcp.Tool{Name: "scan_repository", Description: "Trigger a scan for one Jenkins Multibranch Pipeline.", Annotations: scan}, server.scanRepository)
	mcp.AddTool(m, &mcp.Tool{Name: "scan_repository_log", Description: "Read scan log for one Jenkins Multibranch Pipeline.", Annotations: read}, server.scanRepositoryLog)

	m.AddResourceTemplate(&mcp.ResourceTemplate{Name: "ci-artifact", URITemplate: "ci-artifact://{token}", Description: "Deferred Jenkins artifact content"}, server.resource)
	return m
}
func toolError(err error) *mcp.CallToolResult {
	payload, _ := json.Marshal(errs.PublicError(err))
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(payload)}}}
}
func (s *Server) orgList(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, Result, error) {
	snapshot := s.Service.Config()
	items := make([]domain.OrgSummary, 0, len(snapshot.Config.Orgs))
	for name, org := range snapshot.Config.Orgs {
		items = append(items, domain.OrgSummary{Name: name, URL: org.Normalized().URL, Default: snapshot.Config.DefaultOrg == name, Status: "configured"})
	}
	return nil, Result{Data: map[string]any{"orgs": items}}, nil
}
func (s *Server) orgGet(_ context.Context, _ *mcp.CallToolRequest, input OrgInput) (*mcp.CallToolResult, Result, error) {
	org, ok := s.Service.Config().Config.Orgs[input.Name]
	if !ok {
		return toolError(errs.OrgNotFound(input.Name)), Result{}, nil
	}
	detail := domain.OrgDetail{OrgSummary: domain.OrgSummary{Name: input.Name, URL: org.Normalized().URL, Default: s.Service.Config().Config.DefaultOrg == input.Name, Status: "configured"}, Username: org.Username, Token: domain.TokenInfo{Type: org.Token.Type, Reference: org.Token.Value, Available: "token_missing"}}
	return nil, Result{Data: detail}, nil
}
func (s *Server) jobList(ctx context.Context, _ *mcp.CallToolRequest, input JobListInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.ListJobs(ctx, input.Org, input.Folder, input.Recursive, input.Type, input.Limit, input.Cursor)
	return result(data, err)
}
func (s *Server) search(ctx context.Context, _ *mcp.CallToolRequest, input SearchInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.SearchJobs(ctx, app.SearchInput{Query: input.Query, Org: input.Org, AllOrgs: input.AllOrgs, Limit: input.Limit, Cursor: input.Cursor})
	return result(data, err)
}
func (s *Server) jobGet(ctx context.Context, _ *mcp.CallToolRequest, input JobGetInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.GetJob(ctx, input.Job, input.Org)
	var projected any = data
	if err == nil {
		projected, err = report.Project(data, input.Fields, false)
	}
	return result(projected, err)
}
func (s *Server) parameters(ctx context.Context, _ *mcp.CallToolRequest, input JobInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.JobParameters(ctx, input.Job, input.Org)
	return result(map[string]any{"parameters": data}, err)
}
func (s *Server) buildList(ctx context.Context, _ *mcp.CallToolRequest, input BuildListInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.ListBuilds(ctx, input.Job, input.Org, input.Status, input.Limit, input.Cursor)
	var projected any = data
	if err == nil {
		projected, err = report.Project(data, input.Fields, true)
	}
	return result(projected, err)
}
func (s *Server) buildGet(ctx context.Context, _ *mcp.CallToolRequest, input BuildGetInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.GetBuild(ctx, input.Build, input.Org)
	var projected any = data
	if err == nil {
		projected, err = report.Project(data, input.Fields, false)
	}
	return result(projected, err)
}
func (s *Server) buildWait(ctx context.Context, _ *mcp.CallToolRequest, input BuildWaitInput) (*mcp.CallToolResult, Result, error) {
	if input.TimeoutSeconds < 0 || input.TimeoutSeconds > 1800 {
		return result(nil, errs.InvalidArgument("timeoutSeconds must be between 0 and 1800"))
	}
	timeoutSeconds := input.TimeoutSeconds
	if timeoutSeconds == 0 {
		timeoutSeconds = 300
	}
	started := time.Now()
	deadline := started.Add(time.Duration(timeoutSeconds) * time.Second)
	waitCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	delay := 10 * time.Second
	var detail domain.BuildDetail
	for {
		if time.Until(deadline) <= 0 {
			return buildWaitResult(detail, started, "timeout", true)
		}
		current, err := s.Service.GetBuild(waitCtx, input.Build, input.Org)
		if err != nil {
			if ctx.Err() != nil {
				return nil, Result{}, ctx.Err()
			}
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return buildWaitResult(detail, started, "timeout", true)
			}
			return result(nil, err)
		}
		detail = current
		if input.StageID == "" {
			if !detail.Building {
				return buildWaitResult(detail, started, "build_finished", false)
			}
		} else {
			stages, err := s.Service.BuildStages(waitCtx, input.Build, input.Org)
			if err != nil {
				if ctx.Err() != nil {
					return nil, Result{}, ctx.Err()
				}
				if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
					return buildWaitResult(detail, started, "timeout", true)
				}
				return result(nil, err)
			}
			if !stages.Available {
				return result(nil, errs.New(errs.Refusal, "STAGE_STATUS_UNAVAILABLE", "Jenkins stage status is unavailable for this build"))
			}
			found := false
			for _, stage := range stages.Stages {
				if stage.ID != input.StageID {
					continue
				}
				found = true
				if terminalStageStatus(stage.Status) {
					return buildWaitResult(detail, started, "stage_finished", false)
				}
				break
			}
			if !detail.Building {
				if !found {
					return result(nil, errs.New(errs.Input, "STAGE_NOT_FOUND", "requested stage was not found in the completed build"))
				}
				return buildWaitResult(detail, started, "build_finished", false)
			}
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return buildWaitResult(detail, started, "timeout", true)
		}
		wait := delay
		if wait > remaining {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, Result{}, ctx.Err()
		case <-timer.C:
		}
		if delay < 30*time.Second {
			delay *= 2
			if delay > 30*time.Second {
				delay = 30 * time.Second
			}
		}
	}
}

func buildWaitResult(detail domain.BuildDetail, started time.Time, reason string, timedOut bool) (*mcp.CallToolResult, Result, error) {
	return nil, Result{Data: BuildWaitOutput{
		BuildDetail:   detail,
		WaitedSeconds: int64(time.Since(started) / time.Second),
		TimedOut:      timedOut,
		Reason:        reason,
	}}, nil
}

func terminalStageStatus(status domain.StageStatus) bool {
	switch status {
	case domain.StageSuccess, domain.StageFailure, domain.StageUnstable, domain.StageAborted, domain.StageNotBuilt:
		return true
	default:
		return false
	}
}
func (s *Server) log(ctx context.Context, request *mcp.CallToolRequest, input LogInput) (*mcp.CallToolResult, Result, error) {
	supplied, err := argumentPresence(request)
	if err != nil {
		return result(nil, err)
	}
	if !supplied.hasAny("limitBytes") {
		input.LimitBytes = 8192
	}
	data, err := s.Service.Log(ctx, input.Build, input.Org, input.Offset, input.LimitBytes)
	return result(data, err)
}
func (s *Server) artifacts(ctx context.Context, _ *mcp.CallToolRequest, input BuildInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.Artifacts(ctx, input.Build, input.Org)
	return result(map[string]any{"artifacts": data}, err)
}
func (s *Server) artifact(ctx context.Context, _ *mcp.CallToolRequest, input ArtifactInput) (*mcp.CallToolResult, Result, error) {
	stream, err := s.Service.Artifact(ctx, input.Build, input.Path, input.Org)
	if err != nil {
		return result(nil, err)
	}
	defer stream.Reader.Close()
	data, err := io.ReadAll(io.LimitReader(stream.Reader, 65537))
	if err == nil && len(data) <= 65536 && utf8.Valid(data) {
		return nil, Result{Data: domain.ArtifactResult{Artifact: stream.Artifact, Content: string(data)}}, nil
	}
	ref, resolveErr := s.Service.ResolveBuildRef(input.Build, input.Org)
	if resolveErr != nil {
		return result(nil, resolveErr)
	}
	token, _ := json.Marshal(artifactToken{V: 1, Org: ref.Org, Job: ref.Job, Number: ref.Number, Path: input.Path})
	return nil, Result{Data: domain.ArtifactResult{Artifact: stream.Artifact, Resource: "ci-artifact://" + base64.RawURLEncoding.EncodeToString(token)}}, nil
}
func (s *Server) start(ctx context.Context, _ *mcp.CallToolRequest, input StartInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.Start(ctx, input.Job, input.Org, input.Parameters)
	return result(data, err)
}
func (s *Server) stop(ctx context.Context, _ *mcp.CallToolRequest, input BuildInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.Stop(ctx, input.Build, input.Org)
	return result(data, err)
}
func (s *Server) scanOrganization(ctx context.Context, _ *mcp.CallToolRequest, input JobInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.ScanOrganization(ctx, input.Job, input.Org)
	return result(data, err)
}
func (s *Server) scanOrganizationLog(ctx context.Context, _ *mcp.CallToolRequest, input ScanLogInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.ScanOrganizationLog(ctx, input.Job, input.Org, input.LimitBytes)
	return result(data, err)
}
func (s *Server) scanRepository(ctx context.Context, _ *mcp.CallToolRequest, input JobInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.ScanRepository(ctx, input.Job, input.Org)
	return result(data, err)
}
func (s *Server) scanRepositoryLog(ctx context.Context, _ *mcp.CallToolRequest, input ScanLogInput) (*mcp.CallToolResult, Result, error) {
	data, err := s.Service.ScanRepositoryLog(ctx, input.Job, input.Org, input.LimitBytes)
	return result(data, err)
}

func result(data any, err error) (*mcp.CallToolResult, Result, error) {
	if err != nil {
		return toolError(err), Result{}, nil
	}
	return nil, Result{Data: data}, nil
}
func (s *Server) resource(ctx context.Context, request *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	encoded := strings.TrimPrefix(request.Params.URI, "ci-artifact://")
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, mcp.ResourceNotFoundError(request.Params.URI)
	}
	var token artifactToken
	if json.Unmarshal(raw, &token) != nil || token.V != 1 || token.Org == "" || token.Job == "" || token.Number <= 0 || token.Path == "" {
		return nil, mcp.ResourceNotFoundError(request.Params.URI)
	}
	stream, err := s.Service.Artifact(ctx, domain.BuildRef{Org: token.Org, Job: token.Job, Number: token.Number}.String(), token.Path, token.Org)
	if err != nil {
		return nil, err
	}
	defer stream.Reader.Close()
	data, err := io.ReadAll(io.LimitReader(stream.Reader, 16<<20+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 16<<20 {
		return nil, errs.New(errs.Refusal, "ARTIFACT_TOO_LARGE", "artifact exceeds resource limit")
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: request.Params.URI, MIMEType: stream.Artifact.MIMEType, Blob: data}}}, nil
}

type WaitTaskInput struct {
	ID string `json:"id"`
}

func (s *Server) scheduleWait(ctx context.Context, req *mcp.CallToolRequest, in BuildWaitInput) (*mcp.CallToolResult, Result, error) {
	if in.Sync {
		if in.Poll != "" {
			return result(nil, errs.InvalidArgument("poll cannot be used with sync"))
		}
		return s.buildWait(ctx, req, in)
	}
	m, e := buildwait.New()
	if e != nil {
		return result(nil, e)
	}
	v, e := m.Start(s.Service, in.Build, in.Org, in.StageID, in.Poll, in.TimeoutSeconds)
	if e == nil && req != nil && req.Session != nil {
		s.watchWaitReceipt(m, req.Session, v)
	}
	return result(v, e)
}
func (s *Server) waitStatus(_ context.Context, _ *mcp.CallToolRequest, in WaitTaskInput) (*mcp.CallToolResult, Result, error) {
	m, e := buildwait.New()
	if e != nil {
		return result(nil, e)
	}
	v, e := m.Status(in.ID)
	return result(v, e)
}
func (s *Server) waitList(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, Result, error) {
	m, e := buildwait.New()
	if e != nil {
		return result(nil, e)
	}
	v, e := m.List()
	return result(v, e)
}
func (s *Server) waitCancel(_ context.Context, _ *mcp.CallToolRequest, in WaitTaskInput) (*mcp.CallToolResult, Result, error) {
	m, e := buildwait.New()
	if e != nil {
		return result(nil, e)
	}
	v, e := m.Cancel(in.ID)
	return result(v, e)
}
func (s *Server) waitResume(_ context.Context, req *mcp.CallToolRequest, in WaitTaskInput) (*mcp.CallToolResult, Result, error) {
	m, e := buildwait.New()
	if e != nil {
		return result(nil, e)
	}
	v, e := m.Resume(in.ID)
	if e == nil && req != nil && req.Session != nil && v.Finished == nil {
		s.watchWaitReceipt(m, req.Session, v)
	}
	return result(v, e)
}

// Observe only local task state, never issue additional Jenkins requests. MCP logging is
// best-effort and is sent only to the session that scheduled the task; the durable inbox
// and configured receiver do not depend on this connection or on logging negotiation.
func (s *Server) watchWaitReceipt(m *buildwait.Manager, session *mcp.ServerSession, receipt buildwait.Receipt) {
	if s.waitContext == nil {
		return
	}
	key := struct {
		session *mcp.ServerSession
		id      string
	}{session, receipt.ID}
	if _, present := s.waitWatches.LoadOrStore(key, struct{}{}); present {
		return
	}
	go func() {
		defer s.waitWatches.Delete(key)
		ctx, cancel := context.WithDeadline(s.waitContext, receipt.Deadline.Add(5*time.Second))
		defer cancel()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			r, err := m.Status(receipt.ID)
			if err == nil && r.Finished != nil {
				_ = session.Log(ctx, &mcp.LoggingMessageParams{Level: "info", Logger: "jendral.wait", Data: struct {
					Event string `json:"event"`
					buildwait.Receipt
				}{"jendral.wait.completed", r}})
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
