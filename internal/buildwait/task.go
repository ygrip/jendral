package buildwait

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
)

type Receipt struct {
	ID          string             `json:"id"`
	Build       string             `json:"build"`
	Org         string             `json:"org"`
	StageID     string             `json:"stageId,omitempty"`
	Poll        string             `json:"poll"`
	State       string             `json:"state"`
	Created     time.Time          `json:"createdAt"`
	Deadline    time.Time          `json:"deadline"`
	Finished    *time.Time         `json:"finishedAt,omitempty"`
	Status      domain.BuildStatus `json:"status,omitempty"`
	StageStatus domain.StageStatus `json:"stageStatus,omitempty"`
	Result      *string            `json:"result,omitempty"`
	Reason      string             `json:"reason,omitempty"`
	ErrorCode   string             `json:"errorCode,omitempty"`
	Delivery    string             `json:"delivery"`
}
type record struct {
	Version int `json:"version"`
	Receipt
	ConfigPath  string `json:"configPath"`
	Fingerprint string `json:"fingerprint"`
	Hook        string `json:"hook,omitempty"`
	Target      string `json:"target,omitempty"`
}
type Manager struct {
	Dir    string
	Launch func(string) error
}

func New() (*Manager, error) {
	dir := os.Getenv("JENDRAL_WAIT_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, "jendral", "wait")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("invalid wait directory")
	}
	if err = privateDirectory(info); err != nil {
		return nil, err
	}
	m := &Manager{Dir: dir}
	m.Launch = m.launch
	return m, nil
}
func (m *Manager) launch(id string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "_wait-worker", id)
	cmd.Env = append(os.Environ(), "JENDRAL_WAIT_DIR="+m.Dir)
	detach(cmd)
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
func validID(id string) bool {
	b, e := hex.DecodeString(id)
	return e == nil && len(b) == 16 && hex.EncodeToString(b) == id
}
func (m *Manager) path(id string) string { return filepath.Join(m.Dir, id+".json") }
func (m *Manager) read(id string) (record, error) {
	var r record
	if !validID(id) {
		return r, errs.InvalidArgument("invalid wait task ID")
	}
	b, e := os.ReadFile(m.path(id))
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return r, errs.New(errs.Input, "WAIT_NOT_FOUND", "wait task not found")
		}
		return r, e
	}
	e = json.Unmarshal(b, &r)
	if e != nil || r.ID != id || r.Version != 1 {
		return r, fmt.Errorf("invalid wait task record")
	}
	return r, nil
}
func (m *Manager) ensureLaunched(id string) error {
	guard, e := lock(filepath.Join(m.Dir, id+".lock"))
	if e != nil {
		return e
	}
	if guard == nil {
		return nil
	}
	guard.Close()
	return m.Launch(id)
}
func (m *Manager) write(r record) error {
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(m.Dir, ".task-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if e = f.Chmod(0600); e != nil {
		return e
	}
	if _, e = f.Write(b); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(f.Name(), m.path(r.ID))
}
func (m *Manager) records() ([]record, error) {
	files, e := os.ReadDir(m.Dir)
	if e != nil {
		return nil, e
	}
	var list []record
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(f.Name(), ".json")
		if !validID(id) {
			continue
		}
		r, e := m.read(id)
		if e != nil {
			return nil, e
		}
		list = append(list, r)
	}
	return list, nil
}
func (m *Manager) List() ([]Receipt, error) {
	rs, e := m.records()
	out := make([]Receipt, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Receipt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, e
}
func (m *Manager) Status(id string) (Receipt, error) { r, e := m.read(id); return r.Receipt, e }
func (m *Manager) Cancel(id string) (Receipt, error) {
	r, e := m.read(id)
	if e != nil {
		return Receipt{}, e
	}
	if r.Finished == nil {
		f, e := os.OpenFile(filepath.Join(m.Dir, id+".cancel"), os.O_CREATE|os.O_WRONLY, 0600)
		if e != nil {
			return Receipt{}, e
		}
		f.Close()
		// A dead worker can be recovered to observe cancellation.
		if e = m.ensureLaunched(id); e != nil {
			return r.Receipt, e
		}
	}
	return r.Receipt, nil
}
func (m *Manager) Resume(id string) (Receipt, error) {
	r, e := m.read(id)
	if e != nil {
		return Receipt{}, e
	}
	if r.Finished == nil || r.Delivery == "pending" || r.Delivery == "retryable" {
		e = m.ensureLaunched(id)
	}
	return r.Receipt, e
}
func fingerprint(o orgconfig.Org) string {
	data, _ := json.Marshal(o.Normalized())
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func (m *Manager) Start(s *app.Service, build, org, stage, poll string, timeout int) (Receipt, error) {
	if poll == "" {
		poll = "5s"
	}
	interval, e := time.ParseDuration(poll)
	if e != nil || interval < time.Second || interval > time.Minute {
		return Receipt{}, errs.InvalidArgument("poll must be between 1s and 60s")
	}
	if timeout == 0 {
		timeout = 300
	}
	if timeout < 1 || timeout > 1800 {
		return Receipt{}, errs.InvalidArgument("timeoutSeconds must be between 1 and 1800")
	}
	ref, e := s.ResolveBuildRef(build, org)
	if e != nil {
		return Receipt{}, e
	}
	snap := s.Config()
	cfg, ok := snap.Config.Orgs[ref.Org]
	if !ok {
		return Receipt{}, errs.OrgNotFound(ref.Org)
	}
	path, e := filepath.Abs(snap.Path)
	if e != nil {
		return Receipt{}, e
	}
	hook, target := os.Getenv("JENDRAL_WAIT_NOTIFY"), os.Getenv("JENDRAL_WAIT_TARGET")
	if hook != "" && (!filepath.IsAbs(hook) || target == "" || len(target) > 1024) {
		return Receipt{}, errs.InvalidArgument("notification requires trusted absolute JENDRAL_WAIT_NOTIFY and JENDRAL_WAIT_TARGET")
	}
	// Serialize admission across CLI and MCP processes. OS releases locks on death.
	var guard *os.File
	lockPath := filepath.Join(m.Dir, "admission.lock")
	lockDeadline := time.Now().Add(2 * time.Second)
	for {
		guard, e = lock(lockPath)
		if e != nil {
			return Receipt{}, e
		}
		if guard != nil {
			break
		}
		if !time.Now().Before(lockDeadline) {
			return Receipt{}, errs.New(errs.Runtime, "WAIT_BUSY", "another task is being scheduled; retry")
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer guard.Close()
	list, e := m.records()
	if e != nil {
		return Receipt{}, e
	}
	now := time.Now().UTC()
	active := 0
	for _, r := range list {
		if r.Finished == nil && now.Before(r.Deadline) {
			active++
			if r.Build == ref.String() && r.StageID == stage && r.Poll == interval.String() && r.ConfigPath == path && r.Fingerprint == fingerprint(cfg) && r.Hook == hook && r.Target == target && r.Deadline.Sub(r.Created) == time.Duration(timeout)*time.Second {
				if e = m.ensureLaunched(r.ID); e != nil {
					return r.Receipt, e
				}
				return r.Receipt, nil
			}
		}
	}
	if active >= 16 || len(list) >= 1024 {
		return Receipt{}, errs.New(errs.Refusal, "WAIT_LIMIT", "wait task storage or active task limit reached")
	}
	var idBytes [16]byte
	if _, e = rand.Read(idBytes[:]); e != nil {
		return Receipt{}, e
	}
	id := hex.EncodeToString(idBytes[:])
	delivery := "inbox"
	if hook != "" {
		delivery = "pending"
	}
	r := record{Version: 1, Receipt: Receipt{ID: id, Build: ref.String(), Org: ref.Org, StageID: stage, Poll: interval.String(), State: "scheduled", Created: now, Deadline: now.Add(time.Duration(timeout) * time.Second), Delivery: delivery}, ConfigPath: path, Fingerprint: fingerprint(cfg), Hook: hook, Target: target}
	if e = m.write(r); e != nil {
		return Receipt{}, e
	}
	if e = m.Launch(id); e != nil {
		return r.Receipt, e
	}
	return r.Receipt, nil
}
func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func statusChanged(prevStatus domain.BuildStatus, prevStage domain.StageStatus, prevResult string, r record) bool {
	return r.Status != prevStatus || r.StageStatus != prevStage || derefString(r.Result) != prevResult
}
func terminalBuild(status domain.BuildStatus) bool {
	switch string(status) {
	case "success", "failure", "unstable", "aborted", "not_built":
		return true
	}
	return false
}
func terminalStage(status domain.StageStatus) bool {
	switch status {
	case domain.StageSuccess, domain.StageFailure, domain.StageUnstable, domain.StageAborted, domain.StageNotBuilt:
		return true
	}
	return false
}

// Run is entered only by the detached executable. A worker lease lives for its process lifetime.
func (m *Manager) Run(ctx context.Context, id string, load func() (*app.Service, error)) error {
	if !validID(id) {
		return errs.InvalidArgument("invalid wait task ID")
	}
	guard, e := lock(filepath.Join(m.Dir, id+".lock"))
	if e != nil {
		return e
	}
	if guard == nil {
		return nil
	}
	defer guard.Close()
	r, e := m.read(id)
	if e != nil {
		return e
	}
	if r.Finished != nil {
		return m.deliver(ctx, &r)
	}
	interval, e := time.ParseDuration(r.Poll)
	if e != nil || interval < time.Second || interval > time.Minute {
		return fmt.Errorf("invalid persisted poll")
	}
	finish := func(state, reason, code string) error {
		now := time.Now().UTC()
		r.State = state
		r.Reason = reason
		r.ErrorCode = code
		r.Finished = &now
		if e := m.write(r); e != nil {
			return e
		}
		return m.deliver(ctx, &r)
	}
	r.State = "running"
	if e = m.write(r); e != nil {
		return e
	}
	prevStatus, prevStageStatus, prevResult := r.Status, r.StageStatus, derefString(r.Result)
	failures := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, e = os.Stat(filepath.Join(m.Dir, id+".cancel")); e == nil {
			return finish("cancelled", "cancelled", "")
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if !time.Now().Before(r.Deadline) {
			return finish("timeout", "timeout", "")
		}
		svc, e := load()
		if e != nil {
			return finish("error", "config_unavailable", "INVALID_ORG_CONFIG")
		}
		snap := svc.Config()
		path, e := filepath.Abs(snap.Path)
		cfg, ok := snap.Config.Orgs[r.Org]
		if e != nil || !ok || path != r.ConfigPath || fingerprint(cfg) != r.Fingerprint {
			return finish("error", "organization_changed", "ORG_CHANGED")
		}
		call, cancel := context.WithDeadline(ctx, r.Deadline)
		detail, e := svc.GetBuild(call, r.Build, r.Org)
		reason, code := "", ""
		if e == nil {
			r.Status = detail.Status
			r.Result = detail.Result
			if r.StageID == "" {
				if !detail.Building && terminalBuild(detail.Status) {
					reason = "build_finished"
				}
			} else {
				stages, stageErr := svc.BuildStages(call, r.Build, r.Org)
				e = stageErr
				if e == nil {
					if !stages.Available {
						code = "STAGE_STATUS_UNAVAILABLE"
					} else {
						found := false
						for _, stage := range stages.Stages {
							if stage.ID == r.StageID {
								found = true
								r.StageStatus = stage.Status
								if terminalStage(stage.Status) {
									reason = "stage_finished"
								}
								break
							}
						}
						if reason == "" && !detail.Building && terminalBuild(detail.Status) {
							if !found {
								code = "STAGE_NOT_FOUND"
							} else {
								code = "STAGE_STATUS_UNKNOWN"
							}
						}
					}
				}
			}
		}
		cancel()
		// Cancellation observed while the request was in flight wins over completion.
		if _, cancelErr := os.Stat(filepath.Join(m.Dir, id+".cancel")); cancelErr == nil {
			return finish("cancelled", "cancelled", "")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if code != "" {
			return finish("error", "stage_unavailable", code)
		}
		if reason != "" {
			return finish("finished", reason, "")
		}
		if !time.Now().Before(r.Deadline) {
			return finish("timeout", "timeout", "")
		}
		if e != nil {
			failures++
			code = errs.PublicError(e).Code
			if failures >= 3 || strings.Contains(code, "AUTH") || strings.Contains(code, "TOKEN") || strings.Contains(code, "FORBIDDEN") || strings.Contains(code, "NOT_FOUND") {
				return finish("error", "provider_error", code)
			}
		} else {
			failures = 0
		}
		if statusChanged(prevStatus, prevStageStatus, prevResult, r) {
			if e = m.write(r); e != nil {
				return e
			}
			prevStatus, prevStageStatus, prevResult = r.Status, r.StageStatus, derefString(r.Result)
		}
		delay := interval
		if failures > 0 {
			delay *= time.Duration(1 << failures)
			if delay > time.Minute {
				delay = time.Minute
			}
		}
		if remain := time.Until(r.Deadline); delay > remain {
			delay = remain
		}
		// Check only cancellation marker periodically; Jenkins remains at requested cadence.
		until := time.Now().Add(delay)
		for time.Now().Before(until) {
			if _, e = os.Stat(filepath.Join(m.Dir, id+".cancel")); e == nil {
				break
			}
			pause := time.Until(until)
			if pause > 250*time.Millisecond {
				pause = 250 * time.Millisecond
			}
			timer := time.NewTimer(pause)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
}
func (m *Manager) deliver(ctx context.Context, r *record) error {
	if r.Hook == "" || r.Delivery == "acknowledged" {
		return nil
	}
	payload, _ := json.Marshal(struct {
		Event string `json:"event"`
		Receipt
	}{"jendral.wait.completed", r.Receipt})
	for i := 0; i < 3; i++ {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(attempt, r.Hook, r.Target)
		// Explicit executable + exact target argument. Never run a shell or export Jenkins credentials.
		cmd.Env = []string{}
		cmd.Stdin = bytes.NewReader(payload)
		e := cmd.Run()
		cancel()
		if e == nil {
			r.Delivery = "acknowledged"
			return m.write(*r)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if i < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(1<<i) * time.Second):
			}
		}
	}
	r.Delivery = "retryable"
	return m.write(*r)
}
