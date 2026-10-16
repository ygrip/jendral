package domain

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type BuildStatus string

const (
	BuildQueued   BuildStatus = "queued"
	BuildRunning  BuildStatus = "running"
	BuildSuccess  BuildStatus = "success"
	BuildFailure  BuildStatus = "failure"
	BuildUnstable BuildStatus = "unstable"
	BuildAborted  BuildStatus = "aborted"
	BuildNotBuilt BuildStatus = "not_built"
	BuildUnknown  BuildStatus = "unknown"
)

type JobStatus string

const (
	JobSuccess    JobStatus = "success"
	JobFailure    JobStatus = "failure"
	JobUnstable   JobStatus = "unstable"
	JobRunning    JobStatus = "running"
	JobDisabled   JobStatus = "disabled"
	JobNeverBuilt JobStatus = "never_built"
	JobUnknown    JobStatus = "unknown"
)

type JobType string

const (
	JobFolder      JobType = "folder"
	JobMultibranch JobType = "multibranch"
	JobPipeline    JobType = "pipeline"
	JobFreestyle   JobType = "freestyle"
	JobOther       JobType = "other"
)

type ScanTarget string

const (
	ScanOrganization ScanTarget = "organization"
	ScanRepository   ScanTarget = "repository"
)

type JobSelector struct{ Org, Path string }
type BuildSelector struct {
	Org, Job string
	Number   int
}
type JobRef struct{ Org, Path string }
type BuildRef struct {
	Org, Job string
	Number   int
}

func (r JobRef) String() string { return EscapeComponent(r.Org) + "::" + EscapePath(r.Path) }
func (r BuildRef) String() string {
	return JobRef{Org: r.Org, Path: r.Job}.String() + "#" + strconv.Itoa(r.Number)
}
func (r JobRef) MarshalJSON() ([]byte, error)   { return json.Marshal(r.String()) }
func (r BuildRef) MarshalJSON() ([]byte, error) { return json.Marshal(r.String()) }

func EscapeComponent(value string) string { return escape(value, false) }
func EscapePath(value string) string      { return escape(value, true) }
func escape(value string, keepSlash bool) string {
	var b strings.Builder
	for _, c := range []byte(value) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", rune(c)) || keepSlash && c == '/' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func ParseJobSelector(value string) (JobSelector, error) {
	if value == "" || hasControl(value) {
		return JobSelector{}, fmt.Errorf("job selector is empty or contains control bytes")
	}
	if strings.Count(value, "::") > 1 {
		return JobSelector{}, fmt.Errorf("canonical selector has unescaped ::")
	}
	if strings.Contains(value, "::") {
		if strings.Contains(value, "#") {
			return JobSelector{}, fmt.Errorf("canonical selector has unescaped #")
		}
		parts := strings.SplitN(value, "::", 2)
		org, err := unescapeCanonical(parts[0])
		if err != nil {
			return JobSelector{}, err
		}
		path, err := unescapeCanonical(parts[1])
		if err != nil {
			return JobSelector{}, err
		}
		if err := validateOrgPath(org, path); err != nil {
			return JobSelector{}, err
		}
		return JobSelector{Org: org, Path: path}, nil
	}
	if strings.Contains(value, "#") {
		return JobSelector{}, fmt.Errorf("job selector contains build delimiter")
	}
	if err := validatePath(value); err != nil {
		return JobSelector{}, err
	}
	return JobSelector{Path: value}, nil
}

func ParseBuildSelector(value string) (BuildSelector, error) {
	if value == "" || hasControl(value) {
		return BuildSelector{}, fmt.Errorf("build selector is empty or contains control bytes")
	}
	canonical := strings.Contains(value, "::")
	if strings.Count(value, "#") != 1 {
		return BuildSelector{}, fmt.Errorf("build selector requires one #")
	}
	parts := strings.SplitN(value, "#", 2)
	number, err := strconv.Atoi(parts[1])
	if err != nil || number <= 0 {
		return BuildSelector{}, fmt.Errorf("build number must be positive")
	}
	job, err := ParseJobSelector(parts[0])
	if err != nil {
		return BuildSelector{}, err
	}
	if canonical && job.Org == "" {
		return BuildSelector{}, fmt.Errorf("canonical build selector requires org")
	}
	return BuildSelector{Org: job.Org, Job: job.Path, Number: number}, nil
}

func unescapeCanonical(value string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("empty canonical selector component")
	}
	result, err := url.PathUnescape(value)
	if err != nil || hasControl(result) || !utf8.ValidString(result) {
		return "", fmt.Errorf("malformed canonical selector escape")
	}
	return result, nil
}
func hasControl(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
func validateOrgPath(org, path string) error {
	if org == "" || hasControl(org) {
		return fmt.Errorf("invalid org")
	}
	return validatePath(path)
}
func validatePath(path string) error {
	if path == "" || strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") || strings.Contains(path, "//") || hasControl(path) {
		return fmt.Errorf("invalid job path")
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "" {
			return fmt.Errorf("invalid job path")
		}
	}
	return nil
}

type TokenInfo struct {
	Type      string `json:"type"`
	Reference string `json:"reference"`
	Available string `json:"available"`
}
type OrgSummary struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Default bool   `json:"default"`
	Status  string `json:"status"`
}
type OrgDetail struct {
	OrgSummary
	Username string    `json:"username"`
	Token    TokenInfo `json:"token"`
}
type ProviderInfo struct {
	Name          string `json:"name"`
	Reachable     bool   `json:"reachable"`
	Authenticated bool   `json:"authenticated"`
	Version       string `json:"version,omitempty"`
	LatencyMS     int64  `json:"latencyMs"`
}
type BuildState struct {
	Number   int         `json:"number"`
	Status   BuildStatus `json:"status"`
	Result   *string     `json:"result"`
	Building bool        `json:"building"`
	Duration int64       `json:"duration"`
}
type JobSummary struct {
	Ref       JobRef      `json:"ref"`
	Org       string      `json:"org"`
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	Type      JobType     `json:"type"`
	Status    JobStatus   `json:"status"`
	Buildable bool        `json:"buildable"`
	LastBuild *BuildState `json:"lastBuild,omitempty"`
}
type JobDetail struct {
	JobSummary
	Description         string      `json:"description,omitempty"`
	Disabled            bool        `json:"disabled"`
	Parameterized       bool        `json:"parameterized"`
	LastSuccessfulBuild *BuildState `json:"lastSuccessfulBuild,omitempty"`
	LastFailedBuild     *BuildState `json:"lastFailedBuild,omitempty"`
	Health              any         `json:"health,omitempty"`
	EstimatedDuration   int64       `json:"estimatedDuration"`
	URL                 string      `json:"url"`
}
type JobParameter struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Required     bool     `json:"required"`
	DefaultValue any      `json:"defaultValue,omitempty"`
	Choices      []string `json:"choices,omitempty"`
	Description  string   `json:"description,omitempty"`
	ProviderType string   `json:"providerType,omitempty"`
	HasDefault   bool     `json:"-"`
}
type BuildSummary struct {
	Ref        BuildRef    `json:"ref"`
	Org        string      `json:"org"`
	Job        string      `json:"job"`
	Number     int         `json:"number"`
	Status     BuildStatus `json:"status"`
	Result     *string     `json:"result"`
	Building   bool        `json:"building"`
	Timestamp  time.Time   `json:"timestamp"`
	DurationMS int64       `json:"durationMs"`
	Duration   int64       `json:"duration"`
}
type Cause struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}
type BuildDetail struct {
	BuildSummary
	StartedAt  time.Time      `json:"startedAt"`
	Parameters map[string]any `json:"parameters,omitempty"`
	Causes     []Cause        `json:"causes,omitempty"`
	Artifacts  []Artifact     `json:"artifacts,omitempty"`
	URL        string         `json:"url"`
}
type BuildLogChunk struct {
	Text        string `json:"text"`
	StartOffset int64  `json:"startOffset"`
	NextOffset  int64  `json:"nextOffset"`
	Complete    bool   `json:"complete"`
}
type StageStatus string

const (
	StageQueued   StageStatus = "queued"
	StageRunning  StageStatus = "running"
	StageSuccess  StageStatus = "success"
	StageFailure  StageStatus = "failure"
	StageUnstable StageStatus = "unstable"
	StageAborted  StageStatus = "aborted"
	StageNotBuilt StageStatus = "not_built"
	StageUnknown  StageStatus = "unknown"
)

type BuildStage struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Status       StageStatus `json:"status"`
	StartedAt    time.Time   `json:"startedAt"`
	EndedAt      time.Time   `json:"endedAt"`
	DurationMS   int64       `json:"durationMs"`
	ErrorType    string      `json:"errorType,omitempty"`
	ErrorMessage string      `json:"errorMessage,omitempty"`
}
type BuildStages struct {
	Available         bool         `json:"available"`
	UnavailableReason string       `json:"unavailableReason,omitempty"`
	Stages            []BuildStage `json:"stages"`
}
type BuildStageLogInput struct {
	Ref     BuildRef
	StageID string
}
type BuildStageNodeLog struct {
	Order   int    `json:"order"`
	NodeID  string `json:"nodeId"`
	Text    string `json:"text"`
	HasMore bool   `json:"hasMore"`
}
type BuildStageLog struct {
	Nodes    []BuildStageNodeLog `json:"nodes"`
	Complete bool                `json:"complete"`
}
type Artifact struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Size     *int64 `json:"size,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}
type ArtifactResult struct {
	Artifact Artifact `json:"artifact"`
	Content  string   `json:"content,omitempty"`
	Resource string   `json:"resource,omitempty"`
}
type JobPage struct {
	Jobs       []JobSummary `json:"jobs"`
	NextCursor *string      `json:"nextCursor"`
}
type SearchMatch struct {
	JobSummary
	Score     float64  `json:"score"`
	MatchedOn []string `json:"matchedOn"`
}
type SearchPage struct {
	Matches    []SearchMatch `json:"matches"`
	NextCursor *string       `json:"nextCursor"`
}
type BuildPage struct {
	Builds     []BuildSummary `json:"builds"`
	NextCursor *string        `json:"nextCursor"`
}

type ListJobsInput struct {
	Org       string
	Folder    string
	Recursive bool
	Types     []JobType
	Limit     int
	Cursor    string
}
type SearchJobsInput struct {
	Org    string
	Query  string
	Limit  int
	Cursor string
}
type ListBuildsInput struct {
	Ref      JobRef
	Statuses []BuildStatus
	Limit    int
	Cursor   string
}
type BuildLogInput struct {
	Ref        BuildRef
	Offset     int64
	LimitBytes int64
}
type ArtifactInput struct {
	Ref  BuildRef
	Path string
}
type ArtifactStream struct {
	Artifact Artifact
	Reader   io.ReadCloser
}
type ValidatedStartBuildInput struct {
	Ref        JobRef
	Parameters map[string]any
}

type ScanInput struct {
	Ref    JobRef
	Target ScanTarget
}
type ScanLogInput struct {
	Ref        JobRef
	Target     ScanTarget
	LimitBytes int64
}
type ScanResult struct {
	Ref    JobRef     `json:"ref"`
	Target ScanTarget `json:"target"`
	Status string     `json:"status"`
}
type ScanLog struct {
	Ref       JobRef     `json:"ref"`
	Target    ScanTarget `json:"target"`
	Text      string     `json:"text"`
	Truncated bool       `json:"truncated"`
}
type BuildStartResult struct {
	Status  string    `json:"status"`
	QueueID int       `json:"queueId"`
	Build   *BuildRef `json:"build,omitempty"`
}
type BuildStopResult struct {
	Status string   `json:"status"`
	Build  BuildRef `json:"build"`
}

type cursor struct {
	V      int    `json:"v"`
	Kind   string `json:"kind"`
	Org    string `json:"org"`
	Query  string `json:"query,omitempty"`
	Filter string `json:"filter,omitempty"`
	After  string `json:"after,omitempty"`
	Before int    `json:"before,omitempty"`
}

func EncodeCursor(kind, org, query, filter, after string, before int) string {
	raw, _ := json.Marshal(cursor{V: 1, Kind: kind, Org: org, Query: query, Filter: filter, After: after, Before: before})
	return base64.RawURLEncoding.EncodeToString(raw)
}
func DecodeCursor(value, kind, org, query, filter string) (after string, before int, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return "", 0, fmt.Errorf("invalid cursor")
	}
	var c cursor
	if err = json.Unmarshal(raw, &c); err != nil || c.V != 1 || c.Kind != kind || c.Org != org || c.Query != query || c.Filter != filter {
		return "", 0, fmt.Errorf("invalid cursor")
	}
	return c.After, c.Before, nil
}
func Limit(value, fallback int) (int, error) {
	if value == 0 {
		return fallback, nil
	}
	if value < 1 || value > 200 {
		return 0, fmt.Errorf("limit must be between 1 and 200")
	}
	return value, nil
}
