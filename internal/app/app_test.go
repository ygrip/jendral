package app

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/provider"
)

func TestValidateParametersRedactsPasswordDefaultAndRejectsUnknown(t *testing.T) {
	definitions := []domain.JobParameter{{Name: "TEXT", Type: "string", Required: true}, {Name: "ENABLED", Type: "boolean", HasDefault: true, DefaultValue: false}, {Name: "SECRET", Type: "password", HasDefault: true}}
	values, err := validateParameters(definitions, map[string]any{"TEXT": "ok"})
	if err != nil || values["ENABLED"] != false {
		t.Fatalf("values %#v %v", values, err)
	}
	if _, present := values["SECRET"]; present {
		t.Fatal("password default submitted")
	}
	_, err = validateParameters(definitions, map[string]any{"TEXT": "ok", "NOPE": "x"})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "PARAMETER_UNKNOWN" {
		t.Fatalf("%T %v", err, err)
	}
}

func TestValidateParametersRejectsMissingRequired(t *testing.T) {
	definitions := []domain.JobParameter{{Name: "TEXT", Type: "string", Required: true}}
	_, err := validateParameters(definitions, map[string]any{})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "PARAMETER_REQUIRED" {
		t.Fatalf("%T %v", err, err)
	}
}

func TestValidateParametersRejectsInvalidChoiceWithAllowedList(t *testing.T) {
	definitions := []domain.JobParameter{{Name: "ENVIRONMENT", Type: "choice", Choices: []string{"STAGING", "PREPROD"}}}
	_, err := validateParameters(definitions, map[string]any{"ENVIRONMENT": "prod"})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "PARAMETER_INVALID" {
		t.Fatalf("%T %v", err, err)
	}
	details, ok := coded.Details.(map[string]any)
	if !ok {
		t.Fatalf("details %#v", coded.Details)
	}
	allowed, ok := details["allowed"].([]string)
	if !ok || len(allowed) != 2 || allowed[0] != "STAGING" || allowed[1] != "PREPROD" {
		t.Fatalf("allowed %#v", details["allowed"])
	}
}

func TestValidateParametersRejectsWrongType(t *testing.T) {
	definitions := []domain.JobParameter{{Name: "ENABLED", Type: "boolean"}}
	_, err := validateParameters(definitions, map[string]any{"ENABLED": "yes"})
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "PARAMETER_INVALID" {
		t.Fatalf("%T %v", err, err)
	}
}

type scanProvider struct {
	provider.Provider
	scan    domain.ScanInput
	scanLog domain.ScanLogInput
	calls   int
}

type buildLogProvider struct {
	provider.Provider
	stagesInput domain.BuildRef
	logInput    domain.BuildRef
	nodeInput   domain.BuildStageLogInput
}

func (p *buildLogProvider) GetBuildStages(_ context.Context, ref domain.BuildRef) (domain.BuildStages, error) {
	p.stagesInput = ref
	return domain.BuildStages{Available: true, Stages: []domain.BuildStage{{ID: "stage-1"}}}, nil
}

func (p *buildLogProvider) OpenBuildLog(_ context.Context, ref domain.BuildRef) (io.ReadCloser, error) {
	p.logInput = ref
	return io.NopCloser(strings.NewReader("console")), nil
}

func (p *buildLogProvider) GetBuildStageLog(_ context.Context, input domain.BuildStageLogInput) (domain.BuildStageLog, error) {
	p.nodeInput = input
	return domain.BuildStageLog{Complete: true}, nil
}

func (p *scanProvider) Scan(_ context.Context, input domain.ScanInput) (domain.ScanResult, error) {
	p.calls++
	p.scan = input
	return domain.ScanResult{Ref: input.Ref, Target: input.Target, Status: "scan_requested"}, nil
}

func (p *scanProvider) GetScanLog(_ context.Context, input domain.ScanLogInput) (domain.ScanLog, error) {
	p.calls++
	p.scanLog = input
	return domain.ScanLog{Ref: input.Ref, Target: input.Target, Text: "log"}, nil
}

func TestScansResolveSelectorsAndForwardFixedTargets(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(directory+"/.jendral.toml", []byte("org = \"personal\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &scanProvider{}
	store := configstore.New(orgconfig.File{
		Version:    orgconfig.Version,
		DefaultOrg: "work",
		Orgs: map[string]orgconfig.Org{
			"work":     {URL: "https://work.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
			"personal": {URL: "https://personal.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
		},
	}, "config.toml")
	service := New(store.Load, directory, nil, func(_ string, _ orgconfig.Org, _ string) (provider.Provider, error) {
		return client, nil
	})

	result, err := service.ScanOrganization(context.Background(), "org-scan", "")
	if err != nil || result.Ref != (domain.JobRef{Org: "personal", Path: "org-scan"}) || client.scan.Target != domain.ScanOrganization {
		t.Fatalf("result=%#v scan=%#v err=%v", result, client.scan, err)
	}
	log, err := service.ScanRepositoryLog(context.Background(), "work::repository-scan", "", 32)
	if err != nil || log.Ref != (domain.JobRef{Org: "work", Path: "repository-scan"}) || client.scanLog.Target != domain.ScanRepository || client.scanLog.LimitBytes != 32 {
		t.Fatalf("log=%#v scanLog=%#v err=%v", log, client.scanLog, err)
	}
}

func TestScansRejectCanonicalOrgConflictBeforeProvider(t *testing.T) {
	client := &scanProvider{}
	store := configstore.New(orgconfig.File{
		Version:    orgconfig.Version,
		DefaultOrg: "work",
		Orgs: map[string]orgconfig.Org{
			"work":     {URL: "https://work.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
			"personal": {URL: "https://personal.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
		},
	}, "config.toml")
	service := New(store.Load, "", nil, func(_ string, _ orgconfig.Org, _ string) (provider.Provider, error) {
		return client, nil
	})

	_, err := service.ScanRepository(context.Background(), "work::repository-scan", "personal")
	coded, ok := err.(*errs.Error)
	if !ok || coded.Code != "ORG_CONFLICT" || client.calls != 0 {
		t.Fatalf("err=%v calls=%d", err, client.calls)
	}
}

func TestBuildLogPrimitivesResolveBuildSelectorAndForward(t *testing.T) {
	client := &buildLogProvider{}
	store := configstore.New(orgconfig.File{
		Version:    orgconfig.Version,
		DefaultOrg: "work",
		Orgs: map[string]orgconfig.Org{
			"work": {URL: "https://work.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
		},
	}, "config.toml")
	service := New(store.Load, "", nil, func(_ string, _ orgconfig.Org, _ string) (provider.Provider, error) {
		return client, nil
	})

	stages, err := service.BuildStages(context.Background(), "demo#7", "")
	if err != nil || !stages.Available || client.stagesInput != (domain.BuildRef{Org: "work", Job: "demo", Number: 7}) {
		t.Fatalf("stages=%#v input=%#v err=%v", stages, client.stagesInput, err)
	}
	stream, err := service.OpenLog(context.Background(), "demo#7", "")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if data, _ := io.ReadAll(stream); string(data) != "console" || client.logInput != client.stagesInput {
		t.Fatalf("log=%q input=%#v", data, client.logInput)
	}
	_, err = service.BuildStageLog(context.Background(), "demo#7", "", "stage-1")
	if err != nil || client.nodeInput.Ref != client.stagesInput || client.nodeInput.StageID != "stage-1" {
		t.Fatalf("input=%#v err=%v", client.nodeInput, err)
	}
}
