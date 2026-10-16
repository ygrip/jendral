package jenkins

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
)

type buildDetailWire struct {
	buildWire
	Actions   []json.RawMessage `json:"actions"`
	Artifacts []artifactWire    `json:"artifacts"`
}
type artifactWire struct {
	FileName     string `json:"fileName"`
	DisplayPath  string `json:"displayPath"`
	RelativePath string `json:"relativePath"`
}

func resultValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func buildSummary(ref domain.BuildRef, wire buildWire) domain.BuildSummary {
	return domain.BuildSummary{Ref: ref, Org: ref.Org, Job: ref.Job, Number: wire.Number, Status: statusResult(resultValue(wire.Result), wire.Building), Result: wire.Result, Building: wire.Building, Timestamp: time.UnixMilli(wire.Timestamp).UTC(), DurationMS: wire.Duration, Duration: wire.Duration}
}
func (c *Client) ListBuilds(ctx context.Context, input domain.ListBuildsInput) (domain.BuildPage, error) {
	limit, err := domain.Limit(input.Limit, 20)
	if err != nil {
		return domain.BuildPage{}, errs.InvalidArgument(err.Error())
	}
	target := c.jobEndpoint(input.Ref, "api", "json")
	target.RawQuery = "tree=" + url.QueryEscape("builds[number,url,result,building,timestamp,duration]")
	var wire struct {
		Builds []buildWire `json:"builds"`
	}
	if _, err := c.json(ctx, http.MethodGet, target, &wire); err != nil {
		return domain.BuildPage{}, err
	}
	builds := make([]domain.BuildSummary, 0, len(wire.Builds))
	wanted := map[domain.BuildStatus]bool{}
	for _, status := range input.Statuses {
		wanted[status] = true
	}
	for _, build := range wire.Builds {
		summary := buildSummary(domain.BuildRef{Org: input.Ref.Org, Job: input.Ref.Path, Number: build.Number}, build)
		if len(wanted) == 0 || wanted[summary.Status] {
			builds = append(builds, summary)
		}
	}
	sort.Slice(builds, func(i, j int) bool { return builds[i].Number > builds[j].Number })
	before := 0
	if input.Cursor != "" {
		_, before, err = domain.DecodeCursor(input.Cursor, "builds", input.Ref.Org, "", strings.Join(statusStrings(input.Statuses), ","))
		if err != nil {
			return domain.BuildPage{}, errs.InvalidCursor()
		}
	}
	start := 0
	if before > 0 {
		for start < len(builds) && builds[start].Number >= before {
			start++
		}
	}
	end := start + limit
	if end > len(builds) {
		end = len(builds)
	}
	page := domain.BuildPage{Builds: builds[start:end]}
	if end < len(builds) {
		cursor := domain.EncodeCursor("builds", input.Ref.Org, "", strings.Join(statusStrings(input.Statuses), ","), "", builds[end-1].Number)
		page.NextCursor = &cursor
	}
	return page, nil
}
func statusStrings(statuses []domain.BuildStatus) []string {
	out := make([]string, len(statuses))
	for i, status := range statuses {
		out[i] = string(status)
	}
	sort.Strings(out)
	return out
}
func (c *Client) GetBuild(ctx context.Context, ref domain.BuildRef) (domain.BuildDetail, error) {
	target := c.buildEndpoint(ref, "api", "json")
	target.RawQuery = "tree=" + url.QueryEscape("number,url,result,building,timestamp,duration,actions[parameters[name,value,_class],causes[_class,shortDescription]],artifacts[fileName,displayPath,relativePath]")
	var wire buildDetailWire
	if _, err := c.json(ctx, http.MethodGet, target, &wire); err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			return domain.BuildDetail{}, errs.BuildNotFound(ref.String())
		}
		return domain.BuildDetail{}, err
	}
	summary := buildSummary(ref, wire.buildWire)
	detail := domain.BuildDetail{BuildSummary: summary, StartedAt: summary.Timestamp, Parameters: map[string]any{}, URL: wire.URL}
	for _, action := range wire.Actions {
		var parsed struct {
			Parameters []struct {
				Name  string `json:"name"`
				Value any    `json:"value"`
				Class string `json:"_class"`
			} `json:"parameters"`
			Causes []struct {
				Class       string `json:"_class"`
				Description string `json:"shortDescription"`
			} `json:"causes"`
		}
		if json.Unmarshal(action, &parsed) != nil {
			continue
		}
		for _, parameter := range parsed.Parameters {
			if strings.Contains(strings.ToLower(parameter.Class), "password") {
				detail.Parameters[parameter.Name] = "[REDACTED]"
			} else {
				detail.Parameters[parameter.Name] = parameter.Value
			}
		}
		for _, cause := range parsed.Causes {
			detail.Causes = append(detail.Causes, domain.Cause{Type: cause.Class, Description: cause.Description})
		}
	}
	for _, artifact := range wire.Artifacts {
		detail.Artifacts = append(detail.Artifacts, normalizeArtifact(artifact))
	}
	return detail, nil
}
func normalizeArtifact(wire artifactWire) domain.Artifact {
	path := wire.RelativePath
	if path == "" {
		path = wire.DisplayPath
	}
	return domain.Artifact{Name: wire.FileName, Path: path}
}
func (c *Client) GetBuildLog(ctx context.Context, input domain.BuildLogInput) (domain.BuildLogChunk, error) {
	if input.Offset < 0 {
		return domain.BuildLogChunk{}, errs.InvalidArgument("offset must be non-negative")
	}
	limit := input.LimitBytes
	if limit == 0 {
		limit = 65536
	}
	if limit < 1 || limit > 1<<20 {
		return domain.BuildLogChunk{}, errs.InvalidArgument("limitBytes must be between 1 and 1048576")
	}
	target := c.buildEndpoint(input.Ref, "logText", "progressiveText")
	target.RawQuery = "start=" + strconv.FormatInt(input.Offset, 10)
	response, err := c.request(ctx, http.MethodGet, target, nil)
	if err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			return domain.BuildLogChunk{}, errs.BuildNotFound(input.Ref.String())
		}
		return domain.BuildLogChunk{}, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+4))
	if err != nil {
		return domain.BuildLogChunk{}, errs.Wrap(errs.Provider, "PROVIDER_ERROR", "read Jenkins log", err)
	}
	truncated := int64(len(data)) > limit
	if truncated {
		data = data[:limit]
		for !utf8.Valid(data) {
			data = data[:len(data)-1]
		}
		return domain.BuildLogChunk{Text: string(data), StartOffset: input.Offset, NextOffset: input.Offset + int64(len(data)), Complete: false}, nil
	}
	next, err := strconv.ParseInt(response.Header.Get("X-Text-Size"), 10, 64)
	if err != nil || next < input.Offset+int64(len(data)) {
		return domain.BuildLogChunk{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins log offset response is invalid")
	}
	return domain.BuildLogChunk{Text: string(data), StartOffset: input.Offset, NextOffset: next, Complete: !strings.EqualFold(response.Header.Get("X-More-Data"), "true")}, nil
}

type buildStageWire struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Status          string          `json:"status"`
	StartTimeMillis int64           `json:"startTimeMillis"`
	EndTimeMillis   int64           `json:"endTimeMillis"`
	DurationMillis  int64           `json:"durationMillis"`
	Error           json.RawMessage `json:"error"`
}

func stageStatus(status string) domain.StageStatus {
	switch strings.ToUpper(status) {
	case "QUEUED":
		return domain.StageQueued
	case "IN_PROGRESS", "PAUSED_PENDING_INPUT", "PAUSED_PENDING_APPROVAL":
		return domain.StageRunning
	case "SUCCESS":
		return domain.StageSuccess
	case "FAILED", "FAILURE":
		return domain.StageFailure
	case "UNSTABLE":
		return domain.StageUnstable
	case "ABORTED":
		return domain.StageAborted
	case "NOT_BUILT", "NOT_EXECUTED", "SKIPPED":
		return domain.StageNotBuilt
	default:
		return domain.StageUnknown
	}
}

func normalizeStageError(raw json.RawMessage) (string, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", ""
	}
	var wire struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &wire) == nil {
		return wire.Type, wire.Message
	}
	var message string
	if json.Unmarshal(raw, &message) == nil {
		return "", message
	}
	return "", ""
}

func normalizeStage(wire buildStageWire) domain.BuildStage {
	stage := domain.BuildStage{
		ID:         wire.ID,
		Name:       wire.Name,
		Status:     stageStatus(wire.Status),
		DurationMS: wire.DurationMillis,
	}
	if wire.StartTimeMillis != 0 {
		stage.StartedAt = time.UnixMilli(wire.StartTimeMillis).UTC()
	}
	if wire.EndTimeMillis != 0 {
		stage.EndedAt = time.UnixMilli(wire.EndTimeMillis).UTC()
	} else if wire.StartTimeMillis != 0 && wire.DurationMillis > 0 {
		stage.EndedAt = time.UnixMilli(wire.StartTimeMillis + wire.DurationMillis).UTC()
	}
	stage.ErrorType, stage.ErrorMessage = normalizeStageError(wire.Error)
	return stage
}

func (c *Client) GetBuildStages(ctx context.Context, ref domain.BuildRef) (domain.BuildStages, error) {
	var wire struct {
		Stages []buildStageWire `json:"stages"`
	}
	if _, err := c.json(ctx, http.MethodGet, c.buildEndpoint(ref, "wfapi", "describe"), &wire); err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			if _, err := c.GetBuild(ctx, ref); err != nil {
				return domain.BuildStages{}, err
			}
			return domain.BuildStages{UnavailableReason: "Pipeline REST API is unavailable"}, nil
		}
		return domain.BuildStages{}, err
	}
	stages := make([]domain.BuildStage, 0, len(wire.Stages))
	for _, stage := range wire.Stages {
		stages = append(stages, normalizeStage(stage))
	}
	return domain.BuildStages{Available: true, Stages: stages}, nil
}

func (c *Client) OpenBuildLog(ctx context.Context, ref domain.BuildRef) (io.ReadCloser, error) {
	response, err := c.request(ctx, http.MethodGet, c.buildEndpoint(ref, "consoleText"), nil)
	if err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			return nil, errs.BuildNotFound(ref.String())
		}
		return nil, err
	}
	return response.Body, nil
}

func (c *Client) GetBuildStageLog(ctx context.Context, input domain.BuildStageLogInput) (domain.BuildStageLog, error) {
	if !validFlowNodeID(input.StageID) {
		return domain.BuildStageLog{}, errs.InvalidArgument("stage ID must contain only decimal digits")
	}
	var stage struct {
		Nodes []struct {
			ID    string `json:"id"`
			Links struct {
				Log *struct {
					Href string `json:"href"`
				} `json:"log"`
			} `json:"_links"`
		} `json:"stageFlowNodes"`
	}
	if _, err := c.json(ctx, http.MethodGet, c.buildEndpoint(input.Ref, "execution", "node", input.StageID, "wfapi", "describe"), &stage); err != nil {
		return domain.BuildStageLog{}, err
	}
	log := domain.BuildStageLog{Complete: true}
	for order, node := range stage.Nodes {
		if node.Links.Log == nil || node.Links.Log.Href == "" {
			continue
		}
		if !validFlowNodeID(node.ID) {
			return domain.BuildStageLog{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned an invalid stage node ID")
		}
		var wire struct {
			Text    string `json:"text"`
			HasMore bool   `json:"hasMore"`
		}
		// Links identify logged nodes, but never control the request origin or path.
		if _, err := c.json(ctx, http.MethodGet, c.buildEndpoint(input.Ref, "execution", "node", node.ID, "wfapi", "log"), &wire); err != nil {
			return domain.BuildStageLog{}, err
		}
		log.Nodes = append(log.Nodes, domain.BuildStageNodeLog{Order: order, NodeID: node.ID, Text: plainStageLog(wire.Text), HasMore: wire.HasMore})
		log.Complete = log.Complete && !wire.HasMore
	}
	return log, nil
}

func validFlowNodeID(id string) bool {
	if id == "" {
		return false
	}
	for _, digit := range id {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// Pipeline REST renders node logs as HTML. Strip annotation tags before
// decoding entities so escaped log text such as a&lt;b remains searchable.
func plainStageLog(rendered string) string {
	var plain strings.Builder
	plain.Grow(len(rendered))
	for i := 0; i < len(rendered); {
		if rendered[i] != '<' {
			plain.WriteByte(rendered[i])
			i++
			continue
		}
		end := i + 1
		var quote byte
		for ; end < len(rendered); end++ {
			ch := rendered[end]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '\'' || ch == '"' {
				quote = ch
			} else if ch == '>' {
				break
			}
		}
		if end == len(rendered) {
			plain.WriteString(rendered[i:])
			break
		}
		tag := strings.TrimSpace(rendered[i+1 : end])
		if stop := strings.IndexAny(tag, " \t\r\n/"); stop >= 0 {
			tag = tag[:stop]
		}
		if strings.EqualFold(tag, "br") {
			plain.WriteByte('\n')
		}
		i = end + 1
	}
	return html.UnescapeString(plain.String())
}
func (c *Client) ListArtifacts(ctx context.Context, ref domain.BuildRef) ([]domain.Artifact, error) {
	target := c.buildEndpoint(ref, "api", "json")
	target.RawQuery = "tree=" + url.QueryEscape("artifacts[fileName,displayPath,relativePath]")
	var wire struct {
		Artifacts []artifactWire `json:"artifacts"`
	}
	if _, err := c.json(ctx, http.MethodGet, target, &wire); err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			return nil, errs.BuildNotFound(ref.String())
		}
		return nil, err
	}
	artifacts := make([]domain.Artifact, 0, len(wire.Artifacts))
	for _, artifact := range wire.Artifacts {
		artifacts = append(artifacts, normalizeArtifact(artifact))
	}
	sort.Slice(artifacts, func(i, j int) bool { return artifacts[i].Path < artifacts[j].Path })
	return artifacts, nil
}
func (c *Client) GetArtifact(ctx context.Context, input domain.ArtifactInput) (domain.ArtifactStream, error) {
	requested, err := cleanArtifactPath(input.Path)
	if err != nil {
		return domain.ArtifactStream{}, errs.InvalidArgument(err.Error())
	}
	artifacts, err := c.ListArtifacts(ctx, input.Ref)
	if err != nil {
		return domain.ArtifactStream{}, err
	}
	var artifact *domain.Artifact
	for i := range artifacts {
		if artifacts[i].Path == requested {
			artifact = &artifacts[i]
			break
		}
	}
	if artifact == nil {
		return domain.ArtifactStream{}, errs.New(errs.Input, "ARTIFACT_NOT_FOUND", "artifact was not found on build")
	}
	segments := append([]string{"artifact"}, strings.Split(requested, "/")...)
	response, err := c.request(ctx, http.MethodGet, c.buildEndpoint(input.Ref, segments...), nil)
	if err != nil {
		return domain.ArtifactStream{}, err
	}
	if size, err := strconv.ParseInt(response.Header.Get("Content-Length"), 10, 64); err == nil && size >= 0 {
		artifact.Size = &size
	}
	artifact.MIMEType = response.Header.Get("Content-Type")
	return domain.ArtifactStream{Artifact: *artifact, Reader: response.Body}, nil
}
func (c *Client) StartBuild(ctx context.Context, input domain.ValidatedStartBuildInput) (domain.BuildStartResult, error) {
	endpoint := "build"
	var body io.Reader
	if len(input.Parameters) > 0 {
		endpoint = "buildWithParameters"
		values := url.Values{}
		for name, value := range input.Parameters {
			switch typed := value.(type) {
			case string:
				values.Set(name, typed)
			case bool:
				values.Set(name, strconv.FormatBool(typed))
			default:
				return domain.BuildStartResult{}, errs.InvalidArgument("validated parameter has unsupported type")
			}
		}
		body = strings.NewReader(values.Encode())
	}
	response, err := c.request(ctx, http.MethodPost, c.jobEndpoint(input.Ref, endpoint), body)
	if err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			return domain.BuildStartResult{}, errs.JobNotFound(input.Ref.String())
		}
		return domain.BuildStartResult{}, err
	}
	location := response.Header.Get("Location")
	response.Body.Close()
	if location == "" {
		return domain.BuildStartResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins did not return a queue location")
	}
	queueURL, err := url.Parse(location)
	if err != nil {
		return domain.BuildStartResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned invalid queue location")
	}
	if !queueURL.IsAbs() {
		queueURL = c.base.ResolveReference(queueURL)
	}
	if !sameOrigin(c.base, queueURL) {
		return domain.BuildStartResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned cross-origin queue location")
	}
	parts := strings.Split(strings.Trim(queueURL.Path, "/"), "/")
	id, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil || id <= 0 {
		return domain.BuildStartResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned invalid queue location")
	}
	deadline := c.now().Add(c.queueWait)
	delay := 250 * time.Millisecond
	for c.now().Before(deadline) {
		var item struct {
			Cancelled  bool `json:"cancelled"`
			Executable *struct {
				Number int    `json:"number"`
				URL    string `json:"url"`
			} `json:"executable"`
		}
		if _, err := c.json(ctx, http.MethodGet, c.endpoint("queue", "item", strconv.Itoa(id), "api", "json"), &item); err != nil {
			return domain.BuildStartResult{}, err
		}
		if item.Cancelled {
			return domain.BuildStartResult{}, errs.New(errs.Refusal, "QUEUE_REJECTED", "Jenkins cancelled queued build")
		}
		if item.Executable != nil && item.Executable.Number > 0 {
			return domain.BuildStartResult{Status: "started", QueueID: id, Build: &domain.BuildRef{Org: input.Ref.Org, Job: input.Ref.Path, Number: item.Executable.Number}}, nil
		}
		time.Sleep(delay)
		if delay < time.Second {
			delay *= 2
			if delay > time.Second {
				delay = time.Second
			}
		}
	}
	return domain.BuildStartResult{Status: "queued", QueueID: id}, nil
}
func (c *Client) StopBuild(ctx context.Context, ref domain.BuildRef) (domain.BuildStopResult, error) {
	detail, err := c.GetBuild(ctx, ref)
	if err != nil {
		return domain.BuildStopResult{}, err
	}
	if !detail.Building {
		return domain.BuildStopResult{}, errs.New(errs.Refusal, "BUILD_NOT_RUNNING", "build is already terminal")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.buildEndpoint(ref, "stop").String(), bytes.NewReader(nil))
	if err != nil {
		return domain.BuildStopResult{}, err
	}
	request.SetBasicAuth(c.username, c.token)
	request.Header.Set("User-Agent", "jendral/1")
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return domain.BuildStopResult{}, errs.Wrap(errs.Provider, "PROVIDER_TIMEOUT", "Jenkins stop request timed out", ctx.Err())
		}
		return domain.BuildStopResult{}, errs.Wrap(errs.Provider, "ORG_UNREACHABLE", "request Jenkins stop", err)
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		location, err := url.Parse(response.Header.Get("Location"))
		if err != nil || !sameOrigin(c.base, c.base.ResolveReference(location)) {
			return domain.BuildStopResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned unsafe stop redirect")
		}
	} else if response.StatusCode < 200 || response.StatusCode >= 300 {
		return domain.BuildStopResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins rejected stop request")
	}
	return domain.BuildStopResult{Status: "stop_requested", Build: ref}, nil
}
