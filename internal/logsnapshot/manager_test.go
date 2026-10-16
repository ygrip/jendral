package logsnapshot

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ygrip/jendral/internal/domain"
)

func fixture(t *testing.T, text string, change func(*Config)) *Manager {
	t.Helper()
	cfg := Config{TempRoot: t.TempDir(), Fetch: Fetchers{
		GetBuild: func(context.Context, string, string) (domain.BuildDetail, error) { return domain.BuildDetail{}, nil },
		OpenLog: func(context.Context, string, string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(text)), nil
		},
	}}
	if change != nil {
		change(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}
func open(t *testing.T, m *Manager) Snapshot {
	t.Helper()
	s, e := m.Open(context.Background(), OpenRequest{Selector: "job#1", Org: "org"})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func read(t *testing.T, m *Manager, id string, start int64) QueryResult {
	t.Helper()
	r, e := m.Query(context.Background(), QueryRequest{SnapshotID: id, Mode: "read", StartLine: start})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func textOf(r QueryResult) string {
	var b strings.Builder
	for _, e := range r.Excerpts {
		for _, l := range e.Lines {
			b.WriteString(l.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func TestCompleteSnapshotPrivateAndIndexed(t *testing.T) {
	root := t.TempDir()
	m := fixture(t, "α\r\nsecond\nlast", func(c *Config) { c.TempRoot = root })
	s := open(t, m)
	if s.ID == "" || s.Generation != 1 || !s.Complete || s.LineCount != 3 || s.ByteCount != 15 {
		t.Fatalf("snapshot: %+v", s)
	}
	got := read(t, m, s.ID, 2)
	if textOf(got) != "second\nlast\n" || got.Excerpts[0].Lines[0].Number != 2 {
		t.Fatalf("read: %+v", got)
	}
	entries, err := os.ReadDir(m.tempDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("files: %v %v", entries, err)
	}
	info, err := entries[0].Info()
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	if strings.Contains(s.ID, "/") {
		t.Fatal("path exposed")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	entries, _ = os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatal("close left files")
	}
	if _, err := m.Open(context.Background(), OpenRequest{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("open after close: %v", err)
	}
}

func TestManagerOwnsPrivateTempDirectory(t *testing.T) {
	for _, defaultRoot := range []bool{false, true} {
		t.Run(map[bool]string{false: "configured parent", true: "default parent"}[defaultRoot], func(t *testing.T) {
			parent := t.TempDir()
			if err := os.Chmod(parent, 0755); err != nil {
				t.Fatal(err)
			}
			if defaultRoot {
				t.Setenv("TMPDIR", parent)
			}
			m := fixture(t, "private\n", func(c *Config) {
				c.TempRoot = parent
				if defaultRoot {
					c.TempRoot = ""
				}
			})
			children, err := os.ReadDir(parent)
			if err != nil || len(children) != 1 || !children[0].IsDir() {
				t.Fatalf("manager did not create an owned directory: %v, %v", children, err)
			}
			directory := filepath.Join(parent, children[0].Name())
			info, err := os.Stat(directory)
			if err != nil || info.Mode().Perm() != 0700 {
				t.Fatalf("directory permissions: %v, %v", info, err)
			}
			for range 2 {
				open(t, m)
			}
			files, err := os.ReadDir(directory)
			if err != nil || len(files) != 2 {
				t.Fatalf("snapshot files: %v, %v", files, err)
			}
			for _, file := range files {
				info, err := file.Info()
				if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
					t.Fatalf("file permissions: %v, %v", info, err)
				}
			}
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("owned directory survived Close: %v", err)
			}
			info, err = os.Stat(parent)
			if err != nil || info.Mode().Perm() != 0755 {
				t.Fatalf("parent changed: %v, %v", info, err)
			}
		})
	}
}

func TestCloseRetainsOwnedDirectoryUntilFileRemovalSucceeds(t *testing.T) {
	parent := t.TempDir()
	m := fixture(t, "private\n", func(c *Config) { c.TempRoot = parent })
	s := open(t, m)
	m.mu.Lock()
	path := m.entries[s.ID].path
	var allowRemoval atomic.Bool
	m.removeFile = func(path string) error {
		if !allowRemoval.Load() {
			return os.ErrPermission
		}
		return os.Remove(path)
	}
	m.mu.Unlock()
	if err := m.Close(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Close error: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "private\n" {
		t.Fatalf("failed removal lost file: %q, %v", data, err)
	}
	directory := filepath.Dir(path)
	if _, err := os.Stat(directory); err != nil {
		t.Fatalf("failed removal lost directory: %v", err)
	}
	allowRemoval.Store(true)
	if err := m.Close(); err != nil {
		t.Fatalf("Close retry: %v", err)
	}
	if directory == parent {
		t.Fatal("snapshot was stored directly in parent")
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Close retry retained directory: %v", err)
	}
	if _, err := os.Stat(parent); err != nil {
		t.Fatalf("Close removed parent: %v", err)
	}
}

func TestRunningRefreshAndCompletionReplacement(t *testing.T) {
	complete := false
	m := fixture(t, "canonical\n", func(c *Config) {
		c.Fetch.GetBuild = func(context.Context, string, string) (domain.BuildDetail, error) {
			return domain.BuildDetail{BuildSummary: domain.BuildSummary{Building: !complete}}, nil
		}
		c.Fetch.Log = func(_ context.Context, _, _ string, offset int64, limit int) (domain.BuildLogChunk, error) {
			if limit <= 0 {
				t.Fatal("unbounded chunk")
			}
			switch offset {
			case 0:
				return domain.BuildLogChunk{Text: "hel", NextOffset: 3}, nil
			case 3:
				return domain.BuildLogChunk{Text: "lo\nworld\n", StartOffset: 3, NextOffset: 12}, nil
			}
			t.Fatalf("offset %d", offset)
			return domain.BuildLogChunk{}, nil
		}
	})
	s := open(t, m)
	if s.Complete || textOf(read(t, m, s.ID, 1)) != "hel\n" {
		t.Fatalf("initial: %+v", s)
	}
	next, err := m.Refresh(context.Background(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if next.Generation != 2 || textOf(read(t, m, s.ID, 1)) != "hello\nworld\n" {
		t.Fatalf("refresh: %+v", next)
	}
	complete = true
	next, err = m.Refresh(context.Background(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !next.Complete || next.Generation != 3 || textOf(read(t, m, s.ID, 1)) != "canonical\n" {
		t.Fatalf("completion: %+v", next)
	}
}

func TestStageSelectionAndFallback(t *testing.T) {
	for _, tt := range []struct {
		name                             string
		available, known, complete, more bool
		nodes                            []domain.BuildStageNodeLog
		want                             string
		scope                            bool
		wantErr                          error
	}{
		{name: "ordered", available: true, known: true, complete: true, nodes: []domain.BuildStageNodeLog{{Order: 2, Text: "second\n"}, {Order: 1, Text: "first\n"}}, want: "first\nsecond\n", scope: true},
		{name: "unavailable", want: "console\n"},
		{name: "unknown", available: true, wantErr: ErrStageNotFound},
		{name: "incomplete", available: true, known: true, nodes: []domain.BuildStageNodeLog{{Text: "part"}}, want: "console\n"},
		{name: "hasMore", available: true, known: true, complete: true, nodes: []domain.BuildStageNodeLog{{Text: "part", HasMore: true}}, want: "console\n"},
		{name: "empty", available: true, known: true, complete: true, want: "console\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := fixture(t, "console\n", func(c *Config) {
				c.Fetch.BuildStages = func(context.Context, string, string) (domain.BuildStages, error) {
					v := domain.BuildStages{Available: tt.available}
					if tt.known {
						v.Stages = []domain.BuildStage{{ID: "s1"}}
					}
					return v, nil
				}
				c.Fetch.BuildStageLog = func(context.Context, string, string, string) (domain.BuildStageLog, error) {
					return domain.BuildStageLog{Complete: tt.complete, Nodes: tt.nodes}, nil
				}
			})
			s, err := m.Open(context.Background(), OpenRequest{StageID: "s1"})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v", err)
			}
			if err != nil {
				return
			}
			if s.ScopeApplied != tt.scope || (!tt.scope && s.ScopeReason == "") || textOf(read(t, m, s.ID, 1)) != tt.want {
				t.Fatalf("stage: %+v", s)
			}
		})
	}
}

type repeatedReader struct{ left int64 }

func (r *repeatedReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), r.left)
	for i := range p[:n] {
		p[i] = 'x'
	}
	r.left -= n
	return int(n), nil
}
func TestStreamingQuotasAndCleanup(t *testing.T) {
	for _, tt := range []struct {
		name        string
		item, total int64
		want        error
	}{{"item", 1 << 20, 8 << 20, ErrLogTooLarge}, {"process", 8 << 20, 1 << 20, ErrLogStorageLimit}} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			r := &repeatedReader{left: 1 << 30}
			m := fixture(t, "", func(c *Config) {
				c.TempRoot = root
				c.ItemQuota = tt.item
				c.ProcessQuota = tt.total
				c.Fetch.OpenLog = func(context.Context, string, string) (io.ReadCloser, error) { return io.NopCloser(r), nil }
			})
			_, err := m.Open(context.Background(), OpenRequest{})
			if !errors.Is(err, tt.want) {
				t.Fatalf("quota: %v", err)
			}
			if r.left < (1<<30)-(2<<20) {
				t.Fatal("stream read beyond quota")
			}
			entries, _ := os.ReadDir(m.tempDir)
			if len(entries) != 0 {
				t.Fatal("partial file leaked")
			}
		})
	}
}

func TestExpiryRenewalAndQuotaReclaim(t *testing.T) {
	now := time.Unix(100, 0)
	root := t.TempDir()
	m := fixture(t, "12345", func(c *Config) {
		c.Clock = func() time.Time { return now }
		c.TTL = time.Minute
		c.ProcessQuota = 5
		c.TempRoot = root
	})
	s := open(t, m)
	now = now.Add(50 * time.Second)
	read(t, m, s.ID, 1)
	now = now.Add(50 * time.Second)
	read(t, m, s.ID, 1)
	now = now.Add(time.Minute)
	if _, e := m.Query(context.Background(), QueryRequest{SnapshotID: s.ID, Mode: "tail"}); !errors.Is(e, ErrSnapshotNotFound) {
		t.Fatalf("expiry: %v", e)
	}
	open(t, m)
	now = now.Add(time.Minute)
	open(t, m)
	entries, _ := os.ReadDir(m.tempDir)
	if len(entries) != 1 {
		t.Fatalf("expired files: %d", len(entries))
	}
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func TestFailedRefreshPreservesPublishedSnapshot(t *testing.T) {
	fail := false
	root := t.TempDir()
	m := fixture(t, "", func(c *Config) {
		c.TempRoot = root
		c.Fetch.OpenLog = func(context.Context, string, string) (io.ReadCloser, error) {
			if fail {
				return io.NopCloser(failReader{}), nil
			}
			return io.NopCloser(strings.NewReader("old\n")), nil
		}
	})
	s := open(t, m)
	fail = true
	if _, e := m.Refresh(context.Background(), s.ID); !errors.Is(e, io.ErrUnexpectedEOF) {
		t.Fatalf("refresh error: %v", e)
	}
	if textOf(read(t, m, s.ID, 1)) != "old\n" {
		t.Fatal("published snapshot changed")
	}
	entries, _ := os.ReadDir(m.tempDir)
	if len(entries) != 1 {
		t.Fatal("partial leak")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := m.Open(ctx, OpenRequest{}); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel: %v", e)
	}
}

func TestConcurrentQueryRefresh(t *testing.T) {
	m := fixture(t, "one\ntwo\n", nil)
	s := open(t, m)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if _, err := m.Refresh(context.Background(), s.ID); err != nil {
					t.Error(err)
				}
				r, err := m.Query(context.Background(), QueryRequest{SnapshotID: s.ID, Mode: "tail"})
				if err != nil || textOf(r) != "one\ntwo\n" {
					t.Errorf("query: %+v %v", r, err)
				}
			}
		}()
	}
	wg.Wait()
}

type closeFailure struct{ io.Reader }

func (closeFailure) Close() error { return io.ErrClosedPipe }

func TestReaderCloseFailureDoesNotPublishOrLeak(t *testing.T) {
	root := t.TempDir()
	m := fixture(t, "", func(c *Config) {
		c.TempRoot = root
		c.Fetch.OpenLog = func(context.Context, string, string) (io.ReadCloser, error) {
			return closeFailure{strings.NewReader("partial\n")}, nil
		}
	})
	if _, err := m.Open(context.Background(), OpenRequest{}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("close failure: %v", err)
	}
	entries, _ := os.ReadDir(m.tempDir)
	if len(entries) != 0 {
		t.Fatalf("close failure published %d files", len(entries))
	}
}

type blockedReader struct {
	closed  chan struct{}
	once    sync.Once
	started chan struct{}
}

func (r *blockedReader) Read([]byte) (int, error) { close(r.started); <-r.closed; return 0, io.EOF }
func (r *blockedReader) Close() error             { r.once.Do(func() { close(r.closed) }); return nil }
func TestCancellationInterruptsBlockedStream(t *testing.T) {
	root := t.TempDir()
	r := &blockedReader{closed: make(chan struct{}), started: make(chan struct{})}
	m := fixture(t, "", func(c *Config) {
		c.TempRoot = root
		c.Fetch.OpenLog = func(context.Context, string, string) (io.ReadCloser, error) { return r, nil }
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := m.Open(ctx, OpenRequest{}); done <- err }()
	<-r.started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked read ignored cancellation")
	}
	entries, _ := os.ReadDir(m.tempDir)
	if len(entries) != 0 {
		t.Fatal("cancel leaked partial")
	}
}

func TestJanitorRemovesIdleFilesWithoutQuery(t *testing.T) {
	root := t.TempDir()
	m := fixture(t, "idle", func(c *Config) { c.TempRoot = root; c.TTL = 20 * time.Millisecond })
	open(t, m)
	deadline := time.After(time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline:
			t.Fatal("janitor left expired file")
		case <-ticker.C:
			entries, err := os.ReadDir(m.tempDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) == 0 {
				return
			}
		}
	}
}

func TestProcessQuotaIncludesExistingSnapshots(t *testing.T) {
	m := fixture(t, "12345", func(c *Config) { c.ProcessQuota = 9 })
	s := open(t, m)
	if _, err := m.Open(context.Background(), OpenRequest{}); !errors.Is(err, ErrLogStorageLimit) {
		t.Fatalf("combined quota: %v", err)
	}
	if textOf(read(t, m, s.ID, 1)) != "12345\n" {
		t.Fatal("quota removed live snapshot")
	}
}

func TestBlockedRefreshDoesNotBlockOtherSnapshot(t *testing.T) {
	blocked := false
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	m := fixture(t, "", func(c *Config) {
		c.Fetch.OpenLog = func(_ context.Context, selector, _ string) (io.ReadCloser, error) {
			if selector == "A" && blocked {
				close(started)
				<-release
			}
			return io.NopCloser(strings.NewReader(selector + "\n")), nil
		}
	})
	a, err := m.Open(context.Background(), OpenRequest{Selector: "A"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Open(context.Background(), OpenRequest{Selector: "B"})
	if err != nil {
		t.Fatal(err)
	}
	blocked = true
	refreshDone := make(chan error, 1)
	go func() { _, e := m.Refresh(context.Background(), a.ID); refreshDone <- e }()
	<-started
	queried := make(chan error, 1)
	go func() {
		r, e := m.Query(context.Background(), QueryRequest{SnapshotID: b.ID, Mode: "tail"})
		if e == nil && textOf(r) != "B\n" {
			e = errors.New("wrong snapshot contents")
		}
		queried <- e
	}()
	select {
	case e := <-queried:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("blocked refresh serialized unrelated snapshot query")
	}
}

func TestProgressiveCompletionUsesCanonicalStream(t *testing.T) {
	m := fixture(t, "canonical\n", func(c *Config) {
		c.Fetch.GetBuild = func(context.Context, string, string) (domain.BuildDetail, error) {
			return domain.BuildDetail{BuildSummary: domain.BuildSummary{Building: true}}, nil
		}
		c.Fetch.Log = func(context.Context, string, string, int64, int) (domain.BuildLogChunk, error) {
			return domain.BuildLogChunk{Text: "partial", NextOffset: 7, Complete: true}, nil
		}
	})
	s := open(t, m)
	if !s.Complete || textOf(read(t, m, s.ID, 1)) != "canonical\n" {
		t.Fatalf("completion: %+v", s)
	}
}

type cancelOnCloseReader struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelOnCloseReader) Close() error { r.cancel(); return nil }

func TestCancellationOnReaderClosePreservesGeneration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refresh := false
	m := fixture(t, "", func(c *Config) {
		c.Fetch.OpenLog = func(context.Context, string, string) (io.ReadCloser, error) {
			if refresh {
				return cancelOnCloseReader{Reader: strings.NewReader("replacement\n"), cancel: cancel}, nil
			}
			return io.NopCloser(strings.NewReader("original\n")), nil
		}
	})
	s := open(t, m)
	refresh = true
	if _, err := m.Refresh(ctx, s.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation during Close: %v", err)
	}
	r := read(t, m, s.ID, 1)
	if r.Generation != 1 || textOf(r) != "original\n" {
		t.Fatalf("canceled refresh replaced generation: %+v", r)
	}
}

func TestFailedPartialRemovalRetainsQuotaAndCloseRetries(t *testing.T) {
	root := t.TempDir()
	failRead := true
	m := fixture(t, "", func(c *Config) {
		c.TempRoot = root
		c.ProcessQuota = 7
		c.Fetch.OpenLog = func(context.Context, string, string) (io.ReadCloser, error) {
			var source io.Reader = strings.NewReader("1234")
			if failRead {
				source = io.MultiReader(source, failReader{})
			}
			return io.NopCloser(source), nil
		}
	})
	var allowRemoval atomic.Bool
	m.mu.Lock()
	m.removeFile = func(path string) error {
		if strings.HasSuffix(path, ".partial") && !allowRemoval.Load() {
			return os.ErrPermission
		}
		return os.Remove(path)
	}
	m.mu.Unlock()
	_, err := m.Open(context.Background(), OpenRequest{})
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("failed read and cleanup: %v", err)
	}
	files, err := os.ReadDir(m.tempDir)
	if err != nil || len(files) != 1 {
		t.Fatalf("unremoved partial: %v %v", files, err)
	}
	info, err := files[0].Info()
	if err != nil || info.Size() != 4 {
		t.Fatalf("partial bytes: %v %v", info, err)
	}
	failRead = false
	if _, err := m.Open(context.Background(), OpenRequest{}); !errors.Is(err, ErrLogStorageLimit) {
		t.Errorf("unremoved bytes bypassed process quota: %v", err)
	}
	if err := m.Close(); !errors.Is(err, os.ErrPermission) {
		t.Errorf("Close did not retry failed cleanup: %v", err)
	}
	allowRemoval.Store(true)
	if err := m.Close(); err != nil {
		t.Fatalf("Close retry: %v", err)
	}
	files, err = os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Fatalf("Close retry left files: %v %v", files, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.used != 0 {
		t.Fatalf("quota not released after removal: %d", m.used)
	}
}

func TestJanitorCleanupFailureDoesNotPoisonRecoveredManager(t *testing.T) {
	var clockNanos atomic.Int64
	clockNanos.Store(time.Unix(100, 0).UnixNano())
	m := fixture(t, "available\n", func(c *Config) {
		c.TTL = 20 * time.Millisecond
		c.Clock = func() time.Time { return time.Unix(0, clockNanos.Load()) }
	})
	var attempts atomic.Int32
	recovered := make(chan struct{})
	m.mu.Lock()
	m.removeFile = func(path string) error {
		attempt := attempts.Add(1)
		if attempt == 1 {
			return os.ErrPermission
		}
		err := os.Remove(path)
		if attempt == 2 && err == nil {
			close(recovered)
		}
		return err
	}
	m.mu.Unlock()
	open(t, m)
	clockNanos.Add(int64(20 * time.Millisecond))
	select {
	case <-recovered:
	case <-time.After(time.Second):
		t.Fatal("janitor did not recover from transient removal failure")
	}
	s, err := m.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Errorf("recovered cleanup still blocks admission: %v", err)
	} else {
		r := read(t, m, s.ID, 1)
		if textOf(r) != "available\n" {
			t.Errorf("query after recovery: %+v", r)
		}
		if _, err := m.Refresh(context.Background(), s.ID); err != nil {
			t.Errorf("refresh after recovery: %v", err)
		}
	}
	if err := m.Close(); !errors.Is(err, os.ErrPermission) {
		t.Errorf("original janitor failure became unobservable: %v", err)
	}
}
