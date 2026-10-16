package logsnapshot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ygrip/jendral/internal/domain"
)

const indexStride = 128
const progressiveLimit = 1 << 20

type entry struct {
	mu sync.Mutex
	Snapshot
	request    OpenRequest
	path       string
	offsets    []int64
	nextOffset int64
}

// Manager locks only registry and quota bookkeeping. Each snapshot serializes
// its own queries and refreshes; unrelated snapshots never wait for Jenkins I/O.
type Manager struct {
	mu            sync.Mutex
	cfg           Config
	tempDir       string
	entries       map[string]*entry
	pending       map[string]int64
	used          int64
	closed        bool
	stop          chan struct{}
	done          chan struct{}
	secret        [32]byte
	backgroundErr error // Historical janitor errors are reported by Close, not admission.
	active        sync.WaitGroup
	closeOnce     sync.Once
	removeFile    func(string) error
}

func New(cfg Config) (*Manager, error) {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.TTL == 0 {
		cfg.TTL = 30 * time.Minute
	}
	if cfg.ItemQuota == 0 {
		cfg.ItemQuota = 256 << 20
	}
	if cfg.ProcessQuota == 0 {
		cfg.ProcessQuota = 1 << 30
	}
	if cfg.TTL < 0 || cfg.ItemQuota < 0 || cfg.ProcessQuota < 0 || cfg.Fetch.GetBuild == nil || cfg.Fetch.OpenLog == nil {
		return nil, fmt.Errorf("invalid snapshot configuration")
	}
	if cfg.TempRoot == "" {
		cfg.TempRoot = os.TempDir()
	}
	if err := os.MkdirAll(cfg.TempRoot, 0700); err != nil {
		return nil, err
	}
	m := &Manager{cfg: cfg, entries: make(map[string]*entry), pending: make(map[string]int64), stop: make(chan struct{}), done: make(chan struct{}), removeFile: os.Remove}
	if _, err := rand.Read(m.secret[:]); err != nil {
		return nil, err
	}
	directory, err := os.MkdirTemp(cfg.TempRoot, "jendral-logs-*")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(directory, 0700); err != nil {
		return nil, errors.Join(err, os.Remove(directory))
	}
	m.tempDir = directory
	go m.janitor()
	return m, nil
}

func (m *Manager) janitor() {
	defer close(m.done)
	ticker := time.NewTicker(min(m.cfg.TTL/2+time.Nanosecond, time.Minute))
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			m.mu.Lock()
			if !m.closed {
				m.backgroundErr = errors.Join(m.backgroundErr, m.purgeExpired(), m.retryPending())
			}
			m.mu.Unlock()
		}
	}
}

func (m *Manager) purgeExpired() error {
	now := m.cfg.Clock()
	var result error
	for id, e := range m.entries {
		if !e.mu.TryLock() {
			continue
		}
		if !now.Before(e.ExpiresAt) {
			if err := m.removeFile(e.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				result = errors.Join(result, err)
				e.mu.Unlock()
				continue
			}
			m.used -= e.ByteCount
			delete(m.entries, id)
		}
		e.mu.Unlock()
	}
	return result
}

func (m *Manager) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.closed {
		return ErrClosed
	}
	return m.purgeExpired()
}

func (m *Manager) Open(ctx context.Context, req OpenRequest) (Snapshot, error) {
	if err := m.begin(ctx); err != nil {
		return Snapshot{}, err
	}
	defer m.active.Done()
	var token [24]byte
	if _, err := rand.Read(token[:]); err != nil {
		return Snapshot{}, err
	}
	e := &entry{Snapshot: Snapshot{ID: hex.EncodeToString(token[:])}, request: req}
	next, err := m.publish(ctx, e)
	if err != nil {
		return Snapshot{}, err
	}
	m.mu.Lock()
	m.entries[next.ID] = next
	m.mu.Unlock()
	return next.Snapshot, nil
}

func (m *Manager) Refresh(ctx context.Context, id string) (Snapshot, error) {
	if err := m.begin(ctx); err != nil {
		return Snapshot{}, err
	}
	defer m.active.Done()
	e, err := m.lockEntry(ctx, id)
	if err != nil {
		return Snapshot{}, err
	}
	defer e.mu.Unlock()
	next, err := m.publish(ctx, e)
	if err != nil {
		return Snapshot{}, err
	}
	e.Snapshot = next.Snapshot
	e.path = next.path
	e.offsets = next.offsets
	e.nextOffset = next.nextOffset
	return e.Snapshot, nil
}

func (m *Manager) begin(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ready(ctx); err != nil {
		return err
	}
	m.active.Add(1)
	return nil
}

// Lock order is entry then manager. Retirement uses TryLock while holding the
// manager lock, so a busy snapshot never blocks unrelated registry operations.
func (m *Manager) lockEntry(ctx context.Context, id string) (*entry, error) {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e == nil {
		return nil, ErrSnapshotNotFound
	}
	e.mu.Lock()
	m.mu.Lock()
	present := m.entries[id] == e
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	if !present || !m.cfg.Clock().Before(e.ExpiresAt) {
		e.mu.Unlock()
		return nil, ErrSnapshotNotFound
	}
	return e, nil
}

func (m *Manager) reserve(n int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.used+n > m.cfg.ProcessQuota {
		cleanupErr := errors.Join(m.purgeExpired(), m.retryPending())
		if m.used+n > m.cfg.ProcessQuota {
			return errors.Join(ErrLogStorageLimit, cleanupErr)
		}
		if cleanupErr != nil {
			return cleanupErr
		}
	}
	m.used += n
	return nil
}
func (m *Manager) release(n int64) { m.mu.Lock(); m.used -= n; m.mu.Unlock() }

// Failed removals keep both their path and reservation until a later cleanup
// succeeds. Callers hold m.mu when retrying the pending registry.
func (m *Manager) retryPending() error {
	var result error
	for path, size := range m.pending {
		if err := m.removeFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
			continue
		}
		m.used -= size
		delete(m.pending, path)
	}
	return result
}

func (m *Manager) removePartial(path string, size int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.removeFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.pending[path] = size
		return err
	}
	m.used -= size
	return nil
}

// source returns a complete replacement or a progressive suffix. The boolean
// says whether the previously published bytes must prefix the new stream.
func (m *Manager) source(ctx context.Context, e *entry) (reader io.ReadCloser, appendOld bool, complete bool, offset int64, scope bool, reason string, err error) {
	req := e.request
	build, err := m.cfg.Fetch.GetBuild(ctx, req.Selector, req.Org)
	if err != nil {
		return nil, false, false, 0, false, "", err
	}
	if req.StageID != "" {
		reason = "Stage logs are unavailable"
		if m.cfg.Fetch.BuildStages != nil {
			stages, stageErr := m.cfg.Fetch.BuildStages(ctx, req.Selector, req.Org)
			if stageErr != nil {
				if ctx.Err() != nil {
					return nil, false, false, 0, false, "", ctx.Err()
				}
				reason = "Stage discovery is unavailable"
			} else if stages.Available {
				found := false
				for _, s := range stages.Stages {
					if s.ID == req.StageID {
						found = true
						break
					}
				}
				if !found {
					return nil, false, false, 0, false, "", ErrStageNotFound
				}
				if m.cfg.Fetch.BuildStageLog != nil {
					log, logErr := m.cfg.Fetch.BuildStageLog(ctx, req.Selector, req.Org, req.StageID)
					if logErr != nil {
						if ctx.Err() != nil {
							return nil, false, false, 0, false, "", ctx.Err()
						}
						reason = "Stage logs are unavailable"
					} else {
						valid := log.Complete
						usable := false
						for _, node := range log.Nodes {
							valid = valid && !node.HasMore
							usable = usable || strings.TrimSpace(node.Text) != ""
						}
						if valid && usable {
							nodes := append([]domain.BuildStageNodeLog(nil), log.Nodes...)
							sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Order < nodes[j].Order })
							readers := make([]io.Reader, 0, len(nodes))
							for _, node := range nodes {
								readers = append(readers, strings.NewReader(node.Text))
							}
							return io.NopCloser(io.MultiReader(readers...)), false, true, 0, true, "", nil
						}
						reason = "Complete stage text is unavailable"
					}
				}
			} else {
				reason = "Stage discovery is unavailable"
			}
		}
	}
	if !build.Building {
		r, err := m.cfg.Fetch.OpenLog(ctx, req.Selector, req.Org)
		return r, false, true, 0, false, reason, err
	}
	if m.cfg.Fetch.Log == nil {
		return nil, false, false, 0, false, "", fmt.Errorf("progressive log fetch is unavailable")
	}
	start := e.nextOffset
	if e.ScopeApplied {
		start = 0
	}
	chunk, err := m.cfg.Fetch.Log(ctx, req.Selector, req.Org, start, progressiveLimit)
	if err != nil {
		return nil, false, false, 0, false, "", err
	}
	if chunk.Complete {
		r, err := m.cfg.Fetch.OpenLog(ctx, req.Selector, req.Org)
		return r, false, true, 0, false, reason, err
	}
	if chunk.StartOffset != start || chunk.NextOffset < start || (chunk.Text != "" && chunk.NextOffset == start) {
		return nil, false, false, 0, false, "", fmt.Errorf("invalid progressive log offsets")
	}
	return io.NopCloser(strings.NewReader(chunk.Text)), e.path != "" && !e.ScopeApplied, false, chunk.NextOffset, false, reason, nil
}

func (m *Manager) publish(ctx context.Context, old *entry) (next *entry, err error) {
	source, appendOld, complete, offset, scope, reason, err := m.source(ctx, old)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, fmt.Errorf("log fetch returned no reader")
	}
	var closeOnce sync.Once
	var sourceCloseErr error
	closeSource := func() error {
		closeOnce.Do(func() { sourceCloseErr = source.Close() })
		return sourceCloseErr
	}
	stopCancel := context.AfterFunc(ctx, func() { closeSource() })
	defer func() { stopCancel(); err = errors.Join(err, closeSource()) }()
	partial, err := os.CreateTemp(m.tempDir, "jendral-log-*.partial")
	if err != nil {
		return nil, err
	}
	partialPath := partial.Name()
	written := int64(0)
	published := false
	defer func() {
		if partial != nil {
			err = errors.Join(err, partial.Close())
		}
		if !published {
			err = errors.Join(err, m.removePartial(partialPath, written))
		}
	}()
	if err := partial.Chmod(0600); err != nil {
		return nil, err
	}
	next = &entry{Snapshot: Snapshot{ID: old.ID, Build: old.request.Selector, StageID: old.request.StageID, Generation: old.Generation + 1, Complete: complete, ScopeApplied: scope, ScopeReason: reason}, request: old.request, nextOffset: offset, offsets: []int64{0}}
	var input io.Reader = source
	var previous *os.File
	if appendOld {
		var openErr error
		previous, openErr = os.Open(old.path)
		if openErr != nil {
			return nil, openErr
		}
		defer func() {
			if previous != nil {
				err = errors.Join(err, previous.Close())
			}
		}()
		input = io.MultiReader(previous, source)
	}
	buf := make([]byte, 32<<10)
	newlines := int64(0)
	last := byte(0)
	emptyReads := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, readErr := input.Read(buf)
		if n > 0 {
			emptyReads = 0
			if written+int64(n) > m.cfg.ItemQuota {
				return nil, ErrLogTooLarge
			}
			if err := m.reserve(int64(n)); err != nil {
				return nil, err
			}
			if stored, writeErr := partial.Write(buf[:n]); writeErr != nil {
				m.release(int64(n - stored))
				written += int64(stored)
				return nil, writeErr
			}
			for i, b := range buf[:n] {
				if b == '\n' {
					newlines++
					if newlines%indexStride == 0 {
						next.offsets = append(next.offsets, written+int64(i)+1)
					}
				}
			}
			last = buf[n-1]
			written += int64(n)
		} else if readErr == nil {
			emptyReads++
			if emptyReads >= 100 {
				return nil, io.ErrNoProgress
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				return nil, readErr
			}
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := closeSource(); err != nil {
		return nil, err
	}
	if previous != nil {
		closeErr := previous.Close()
		previous = nil
		if closeErr != nil {
			return nil, closeErr
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	next.ByteCount = written
	next.LineCount = newlines
	if written > 0 && last != '\n' {
		next.LineCount++
	}
	if err := partial.Close(); err != nil {
		partial = nil
		return nil, err
	}
	partial = nil
	next.path = filepath.Join(m.tempDir, "jendral-log-"+old.ID)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.Rename(partialPath, next.path); err != nil {
		return nil, err
	}
	published = true
	m.release(old.ByteCount)
	next.ExpiresAt = m.cfg.Clock().Add(m.cfg.TTL)
	return next, nil
}

func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		close(m.stop)
		m.mu.Unlock()
		m.active.Wait()
		<-m.done
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	result := m.backgroundErr
	m.backgroundErr = nil
	for id, e := range m.entries {
		if err := m.removeFile(e.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
			continue
		}
		m.used -= e.ByteCount
		delete(m.entries, id)
	}
	result = errors.Join(result, m.retryPending())
	if len(m.entries) == 0 && len(m.pending) == 0 {
		if err := os.Remove(m.tempDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	return result
}
