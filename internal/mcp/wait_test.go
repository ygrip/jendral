package mcpserver

import (
	"context"
	"testing"

	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/provider"
)

type buildWaitProvider struct {
	provider.Provider
	builds []domain.BuildDetail
	stages domain.BuildStages
	calls  int
}

func (p *buildWaitProvider) GetBuild(_ context.Context, ref domain.BuildRef) (domain.BuildDetail, error) {
	index := p.calls
	p.calls++
	if index >= len(p.builds) {
		index = len(p.builds) - 1
	}
	detail := p.builds[index]
	detail.Ref = ref
	detail.BuildSummary.Ref = ref
	return detail, nil
}

func (p *buildWaitProvider) GetBuildStages(_ context.Context, _ domain.BuildRef) (domain.BuildStages, error) {
	return p.stages, nil
}

func buildWaitService(p *buildWaitProvider) *app.Service {
	store := configstore.New(orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{
		"work": {URL: "https://work.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
	}}, "config.toml")
	return app.New(store.Load, "", nil, func(string, orgconfig.Org, string) (provider.Provider, error) { return p, nil })
}

func TestBuildWaitReturnsWhenBuildCompletes(t *testing.T) {
	fake := &buildWaitProvider{builds: []domain.BuildDetail{{}}}
	fake.builds[0].Building = false
	server := &Server{Service: buildWaitService(fake)}
	_, response, err := server.buildWait(context.Background(), nil, BuildWaitInput{Build: "folder/job#7"})
	if err != nil {
		t.Fatal(err)
	}
	waited, ok := response.Data.(BuildWaitOutput)
	if !ok || waited.TimedOut || waited.Reason != "build_finished" || fake.calls != 1 {
		t.Fatalf("waited=%#v calls=%d", response.Data, fake.calls)
	}
}

func TestBuildWaitReturnsTimeoutForRunningBuild(t *testing.T) {
	fake := &buildWaitProvider{builds: []domain.BuildDetail{{}}}
	fake.builds[0].Building = true
	server := &Server{Service: buildWaitService(fake)}
	_, response, err := server.buildWait(context.Background(), nil, BuildWaitInput{Build: "folder/job#7", TimeoutSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	waited, ok := response.Data.(BuildWaitOutput)
	if !ok || !waited.TimedOut || waited.Reason != "timeout" || waited.WaitedSeconds < 1 || fake.calls < 1 {
		t.Fatalf("waited=%#v calls=%d", response.Data, fake.calls)
	}
}

func TestBuildWaitReturnsWhenRequestedStageIsTerminal(t *testing.T) {
	fake := &buildWaitProvider{
		builds: []domain.BuildDetail{{}},
		stages: domain.BuildStages{Available: true, Stages: []domain.BuildStage{{ID: "stage-1", Status: domain.StageFailure}}},
	}
	fake.builds[0].Building = true
	server := &Server{Service: buildWaitService(fake)}
	_, response, err := server.buildWait(context.Background(), nil, BuildWaitInput{Build: "folder/job#7", StageID: "stage-1", TimeoutSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	waited, ok := response.Data.(BuildWaitOutput)
	if !ok || waited.TimedOut || waited.Reason != "stage_finished" || fake.calls != 1 {
		t.Fatalf("waited=%#v calls=%d", response.Data, fake.calls)
	}
}
