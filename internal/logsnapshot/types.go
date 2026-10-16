// Package logsnapshot owns ephemeral, private build-log files and bounded queries.
package logsnapshot

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/ygrip/jendral/internal/domain"
)

// MaxResultBytes leaves room for the MCP data wrapper, duplicated structured
// content, and JSON escaping of TextContent within a 16,384-byte tool result.
// Each JSON byte expands to at most two when embedded as JSON text; reserve
// 256 bytes for envelopes in addition to three copies of this payload budget.
const MaxResultBytes = (16384 - 256) / 3 // 5,376 bytes

var (
	ErrSnapshotNotFound = errors.New("SNAPSHOT_NOT_FOUND")
	ErrStageNotFound    = errors.New("STAGE_NOT_FOUND")
	ErrInvalidPattern   = errors.New("INVALID_PATTERN")
	ErrStaleCursor      = errors.New("STALE_CURSOR")
	ErrLogTooLarge      = errors.New("LOG_TOO_LARGE")
	ErrLogStorageLimit  = errors.New("LOG_STORAGE_LIMIT")
	ErrInvalidQuery     = errors.New("INVALID_QUERY")
	ErrClosed           = errors.New("SNAPSHOT_MANAGER_CLOSED")
)

// Fetchers are supplied by the application layer. Readers must support Close
// concurrently with Read so cancellation can interrupt a stalled stream.
type Fetchers struct {
	GetBuild      func(context.Context, string, string) (domain.BuildDetail, error)
	OpenLog       func(context.Context, string, string) (io.ReadCloser, error)
	Log           func(context.Context, string, string, int64, int) (domain.BuildLogChunk, error)
	BuildStages   func(context.Context, string, string) (domain.BuildStages, error)
	BuildStageLog func(context.Context, string, string, string) (domain.BuildStageLog, error)
}

type Config struct {
	TempRoot     string // Parent for the manager's private temporary directory.
	Clock        func() time.Time
	TTL          time.Duration
	ItemQuota    int64
	ProcessQuota int64
	Fetch        Fetchers
}

type OpenRequest struct{ Selector, Org, StageID string }

type Snapshot struct {
	// Retain canonical identity for transport metadata across refreshes.
	Build        string    `json:"-"`
	StageID      string    `json:"-"`
	ID           string    `json:"snapshotId"`
	Generation   uint64    `json:"generation"`
	Complete     bool      `json:"complete"`
	ByteCount    int64     `json:"byteCount"`
	LineCount    int64     `json:"lineCount"`
	ScopeApplied bool      `json:"scopeApplied"`
	ScopeReason  string    `json:"scopeReason,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// Limit counts matching lines in search and returned lines in read/tail.
// Zero selects the default of 100. Cursor must repeat the original query.
type QueryRequest struct {
	SnapshotID    string `json:"snapshotId"`
	Mode          string `json:"mode"`
	Pattern       string `json:"pattern,omitempty"`
	Regex         bool   `json:"regex,omitempty"`
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	Before        int    `json:"before,omitempty"`
	After         int    `json:"after,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	StartLine     int64  `json:"startLine,omitempty"`
	Cursor        string `json:"cursor,omitempty"`
}
type Line struct {
	Number    int64  `json:"line"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}
type Excerpt struct {
	Lines []Line `json:"lines"`
}
type QueryResult struct {
	SnapshotID string    `json:"snapshotId"`
	Generation uint64    `json:"generation"`
	Mode       string    `json:"mode"`
	Excerpts   []Excerpt `json:"excerpts"`
	MatchLines []int64   `json:"matchLines,omitempty"`
	Truncated  bool      `json:"truncated"`
	Cursor     string    `json:"cursor,omitempty"`
}
