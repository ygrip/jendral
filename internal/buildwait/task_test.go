package buildwait

import (
	"context"
	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/provider"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fakeProvider struct {
	provider.Provider
	calls         int
	running       bool
	alwaysRunning bool
	err           error
	stages        domain.BuildStages
}

func (p *fakeProvider) GetBuild(_ context.Context, ref domain.BuildRef) (domain.BuildDetail, error) {
	p.calls++
	if p.err != nil {
		return domain.BuildDetail{}, p.err
	}
	status := domain.BuildStatus("success")
	if p.alwaysRunning || (p.running && p.calls == 1) {
		status = "running"
	}
	return domain.BuildDetail{BuildSummary: domain.BuildSummary{Ref: ref, Status: status, Building: status == "running"}}, nil
}
func (p *fakeProvider) GetBuildStages(_ context.Context, _ domain.BuildRef) (domain.BuildStages, error) {
	return p.stages, nil
}
func fixture(t *testing.T, p *fakeProvider) (*Manager, *app.Service) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JENDRAL_WAIT_DIR", filepath.Join(dir, "tasks"))
	t.Setenv("JENDRAL_WAIT_NOTIFY", "")
	t.Setenv("JENDRAL_WAIT_TARGET", "")
	cfg := orgconfig.File{Version: 1, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{"work": {URL: "https://jenkins.example", Username: "user", Token: orgconfig.Token{Type: "plain", Value: "secret-token"}}}}
	store := configstore.New(cfg, filepath.Join(dir, "config.toml"))
	s := app.New(store.Load, dir, nil, func(string, orgconfig.Org, string) (provider.Provider, error) { return p, nil })
	m, e := New()
	if e != nil {
		t.Fatal(e)
	}
	m.Launch = func(string) error { return nil }
	return m, s
}
func TestDetachedReceiptCoalescesAndPollsExactBuild(t *testing.T) {
	p := &fakeProvider{running: true}
	m, s := fixture(t, p)
	a, e := m.Start(s, "folder/job#7", "", "", "1s", 10)
	if e != nil {
		t.Fatal(e)
	}
	b, e := m.Start(s, "work::folder/job#7", "", "", "1s", 10)
	if e != nil || a.ID != b.ID || p.calls != 0 || a.State != "scheduled" {
		t.Fatalf("%+v %+v %v", a, b, e)
	}
	start := time.Now()
	if e = m.Run(context.Background(), a.ID, func() (*app.Service, error) { return s, nil }); e != nil {
		t.Fatal(e)
	}
	if time.Since(start) < time.Second || p.calls != 2 {
		t.Fatalf("poll interval/calls: %d", p.calls)
	}
	r, e := m.Status(a.ID)
	if e != nil || r.State != "finished" || r.Status != "success" || r.Build != "work::folder/job#7" {
		t.Fatalf("%+v %v", r, e)
	}
	raw, _ := os.ReadFile(m.path(a.ID))
	if strings.Contains(string(raw), "secret-token") {
		t.Fatal("secret persisted")
	}
}
func TestCancelAndBounds(t *testing.T) {
	p := &fakeProvider{}
	m, s := fixture(t, p)
	if _, e := m.Start(s, "job#1", "", "", "1ms", 10); e == nil {
		t.Fatal("accepted tight loop")
	}
	a, e := m.Start(s, "job#1", "", "", "5s", 10)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.Cancel(a.ID); e != nil {
		t.Fatal(e)
	}
	if e = m.Run(context.Background(), a.ID, func() (*app.Service, error) { return s, nil }); e != nil {
		t.Fatal(e)
	}
	r, _ := m.Status(a.ID)
	if r.State != "cancelled" || p.calls != 0 {
		t.Fatalf("%+v", r)
	}
}
func TestStageResultAndAutomaticHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test receiver")
	}
	p := &fakeProvider{stages: domain.BuildStages{Available: true, Stages: []domain.BuildStage{{ID: "stage-2", Status: domain.StageFailure}}}}
	m, s := fixture(t, p)
	dir := t.TempDir()
	hook := filepath.Join(dir, "receiver.sh")
	dest := filepath.Join(dir, "event.json")
	// Receiver selects the exact target; use absolute /bin/cat with stripped env.
	if e := os.WriteFile(hook, []byte("#!/bin/sh\n/bin/cat > \"$1\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("JENDRAL_WAIT_NOTIFY", hook)
	t.Setenv("JENDRAL_WAIT_TARGET", dest)
	r, e := m.Start(s, "job#2", "", "stage-2", "5s", 10)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.Run(context.Background(), r.ID, func() (*app.Service, error) { return s, nil }); e != nil {
		t.Fatal(e)
	}
	r, e = m.Status(r.ID)
	if e != nil || r.StageStatus != domain.StageFailure || r.Delivery != "acknowledged" {
		t.Fatalf("%+v %v", r, e)
	}
	b, e := os.ReadFile(dest)
	if e != nil || !strings.Contains(string(b), r.ID) || strings.Contains(string(b), "secret-token") {
		t.Fatalf("notification %q %v", b, e)
	}
}

func TestTimeoutAndResumeOriginalDeadline(t *testing.T) {
	p := &fakeProvider{alwaysRunning: true}
	m, s := fixture(t, p)
	r, e := m.Start(s, "work::job#7", "", "", "1s", 1)
	if e != nil {
		t.Fatal(e)
	}
	before := r.Deadline
	if _, e = m.Resume(r.ID); e != nil {
		t.Fatal(e)
	}
	if e = m.Run(context.Background(), r.ID, func() (*app.Service, error) { return s, nil }); e != nil {
		t.Fatal(e)
	}
	r, e = m.Status(r.ID)
	if e != nil || r.State != "timeout" || !r.Deadline.Equal(before) || r.Finished == nil {
		t.Fatalf("%+v %v", r, e)
	}
	if p.calls != 1 {
		t.Fatalf("calls=%d", p.calls)
	}
}

func TestConfigChangeRefusesBeforeProviderCall(t *testing.T) {
	p := &fakeProvider{}
	m, s := fixture(t, p)
	r, e := m.Start(s, "job#7", "", "", "1s", 10)
	if e != nil {
		t.Fatal(e)
	}
	old := s.Config()
	cfg := old.Config
	changed := cfg.Orgs["work"]
	changed.URL = "https://changed.example"
	cfg.Orgs["work"] = changed
	st := configstore.New(cfg, old.Path)
	other := app.New(st.Load, "", nil, func(string, orgconfig.Org, string) (provider.Provider, error) { return p, nil })
	if e = m.Run(context.Background(), r.ID, func() (*app.Service, error) { return other, nil }); e != nil {
		t.Fatal(e)
	}
	got, e := m.Status(r.ID)
	if e != nil || got.ErrorCode != "ORG_CHANGED" || got.State != "error" || p.calls != 0 {
		t.Fatalf("%+v %v calls=%d", got, e, p.calls)
	}
}
func TestAuthenticationErrorStopsAndStaysSanitized(t *testing.T) {
	p := &fakeProvider{err: errs.New(errs.Provider, "AUTH_FAILED", "fake-token-secret")}
	m, s := fixture(t, p)
	r, e := m.Start(s, "job#7", "", "", "1s", 10)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.Run(context.Background(), r.ID, func() (*app.Service, error) { return s, nil }); e != nil {
		t.Fatal(e)
	}
	got, e := m.Status(r.ID)
	if e != nil || got.ErrorCode != "AUTH_FAILED" || got.State != "error" || p.calls != 1 {
		t.Fatalf("%+v %v calls=%d", got, e, p.calls)
	}
	b, e := os.ReadFile(m.path(r.ID))
	if e != nil || strings.Contains(string(b), "fake-token-secret") {
		t.Fatalf("unsafe record %v", e)
	}
}

func TestStatusNotFoundReturnsStructuredCode(t *testing.T) {
	p := &fakeProvider{}
	m, _ := fixture(t, p)
	_, e := m.Status("0123456789abcdef0123456789abcdef")
	if e == nil || errs.PublicError(e).Code != "WAIT_NOT_FOUND" {
		t.Fatalf("expected WAIT_NOT_FOUND, got %v", e)
	}
}

func TestCoalesceSkipsRedundantLaunchWhenWorkerRunning(t *testing.T) {
	p := &fakeProvider{running: true}
	m, s := fixture(t, p)
	launches := 0
	m.Launch = func(string) error { launches++; return nil }
	a, e := m.Start(s, "job#11", "", "", "1s", 10)
	if e != nil || launches != 1 {
		t.Fatalf("first start: %+v launches=%d err=%v", a, launches, e)
	}
	// Simulate an active worker holding the per-task OS lock.
	workerLock, e := lock(filepath.Join(m.Dir, a.ID+".lock"))
	if e != nil || workerLock == nil {
		t.Fatalf("acquire worker lock: %v", e)
	}
	defer workerLock.Close()
	b, e := m.Start(s, "job#11", "", "", "1s", 10)
	if e != nil || b.ID != a.ID || launches != 1 {
		t.Fatalf("coalesce should not relaunch active worker: b=%+v launches=%d err=%v", b, launches, e)
	}
}

func TestConcurrentStartWaitsForAdmissionLock(t *testing.T) {
	p := &fakeProvider{running: true}
	m, s := fixture(t, p)
	held, e := lock(filepath.Join(m.Dir, "admission.lock"))
	if e != nil || held == nil {
		t.Fatalf("acquire admission lock: %v", e)
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		held.Close()
	}()
	r, e := m.Start(s, "job#12", "", "", "1s", 10)
	if e != nil || r.State != "scheduled" {
		t.Fatalf("expected Start to wait for admission lock, got %+v err=%v", r, e)
	}
}

func TestTransientProviderErrorRecovers(t *testing.T) {
	calls := 0
	p := &transientProvider{failCount: 1, calls: &calls}
	dir := t.TempDir()
	t.Setenv("JENDRAL_WAIT_DIR", filepath.Join(dir, "tasks"))
	t.Setenv("JENDRAL_WAIT_NOTIFY", "")
	t.Setenv("JENDRAL_WAIT_TARGET", "")
	cfg := orgconfig.File{Version: 1, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{"work": {URL: "https://jenkins.example", Username: "user", Token: orgconfig.Token{Type: "plain", Value: "secret-token"}}}}
	store := configstore.New(cfg, filepath.Join(dir, "config.toml"))
	s := app.New(store.Load, dir, nil, func(string, orgconfig.Org, string) (provider.Provider, error) { return p, nil })
	m, e := New()
	if e != nil {
		t.Fatal(e)
	}
	m.Launch = func(string) error { return nil }
	r, e := m.Start(s, "job#13", "", "", "1s", 10)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.Run(context.Background(), r.ID, func() (*app.Service, error) { return s, nil }); e != nil {
		t.Fatal(e)
	}
	got, e := m.Status(r.ID)
	if e != nil || got.State != "finished" || got.Status != "success" || calls != 2 {
		t.Fatalf("expected recovery after transient error: %+v calls=%d err=%v", got, calls, e)
	}
}

type transientProvider struct {
	provider.Provider
	failCount int
	calls     *int
}

func (p *transientProvider) GetBuild(_ context.Context, ref domain.BuildRef) (domain.BuildDetail, error) {
	*p.calls++
	if *p.calls <= p.failCount {
		return domain.BuildDetail{}, errs.New(errs.Provider, "UPSTREAM_503", "temporary unavailable")
	}
	return domain.BuildDetail{BuildSummary: domain.BuildSummary{Ref: ref, Status: "success", Building: false}}, nil
}
