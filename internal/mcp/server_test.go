package mcpserver

import (
	"context"
	"strings"
	"testing"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/provider"
)

func TestRegisterTools(t *testing.T) {
	server := registerTools(&Server{})
	if server == nil {
		t.Fatal("nil server")
	}
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go server.Run(ctx, serverTransport)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 26 {
		t.Fatalf("tools=%d", len(tools.Tools))
	}
	for _, tool := range tools.Tools {
		if tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Fatalf("tool %s lacks object schemas", tool.Name)
		}
	}
	for _, name := range []string{"org_list", "org_get", "job_list", "job_search", "job_get", "job_parameters", "build_list", "build_get", "build_log", "artifact_list", "artifact_get", "build_start", "build_stop", "build_wait", "build_wait_status", "build_wait_result", "build_wait_list", "build_wait_cancel", "build_wait_resume"} {
		var description string
		for _, tool := range tools.Tools {
			if tool.Name == name {
				description = tool.Description
				break
			}
		}
		if strings.TrimSpace(description) == "" {
			t.Errorf("tool %s has no description", name)
		}
	}
	for _, name := range []string{"job_get", "build_get", "build_list"} {
		var tool *mcp.Tool
		for _, candidate := range tools.Tools {
			if candidate.Name == name {
				tool = candidate
				break
			}
		}
		input := tool.InputSchema.(map[string]any)
		properties := input["properties"].(map[string]any)
		if _, ok := properties["fields"]; !ok {
			t.Fatalf("tool %s missing fields", name)
		}
	}
}

type scanTestProvider struct {
	provider.Provider
	scan    domain.ScanInput
	scanLog domain.ScanLogInput
}

func (p *scanTestProvider) Scan(_ context.Context, input domain.ScanInput) (domain.ScanResult, error) {
	p.scan = input
	return domain.ScanResult{Ref: input.Ref, Target: input.Target, Status: "scan_requested"}, nil
}

func (p *scanTestProvider) GetScanLog(_ context.Context, input domain.ScanLogInput) (domain.ScanLog, error) {
	p.scanLog = input
	return domain.ScanLog{Ref: input.Ref, Target: input.Target, Text: "scan log"}, nil
}

func TestScanToolsSchemasAnnotationsAndCalls(t *testing.T) {
	fake := &scanTestProvider{}
	store := configstore.New(orgconfig.File{Version: orgconfig.Version, DefaultOrg: "work", Orgs: map[string]orgconfig.Org{
		"work": {URL: "https://work.example", Username: "alice", Token: orgconfig.Token{Type: "plain", Value: "secret"}},
	}}, "config.toml")
	service := app.New(store.Load, "", nil, func(_ string, _ orgconfig.Org, _ string) (provider.Provider, error) {
		return fake, nil
	})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go registerTools(&Server{Service: service}).Run(ctx, serverTransport)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool
	}
	for _, name := range []string{"scan_organization", "scan_organization_log", "scan_repository", "scan_repository_log"} {
		tool := byName[name]
		if tool == nil {
			t.Fatalf("missing tool %s", name)
		}
		input, inputOK := tool.InputSchema.(map[string]any)
		output, outputOK := tool.OutputSchema.(map[string]any)
		if !inputOK || input["type"] != "object" || !outputOK || output["type"] != "object" {
			t.Fatalf("missing object schema for %s", name)
		}
		if !strings.Contains(tool.Description, "Jenkins") {
			t.Fatalf("description=%q", tool.Description)
		}
	}
	for _, name := range []string{"scan_organization", "scan_repository"} {
		annotations := byName[name].Annotations
		if annotations.ReadOnlyHint || annotations.DestructiveHint == nil || *annotations.DestructiveHint || annotations.IdempotentHint || annotations.OpenWorldHint == nil || !*annotations.OpenWorldHint {
			t.Fatalf("annotations=%#v", annotations)
		}
	}
	for _, name := range []string{"scan_organization_log", "scan_repository_log"} {
		annotations := byName[name].Annotations
		if !annotations.ReadOnlyHint || annotations.DestructiveHint == nil || *annotations.DestructiveHint || !annotations.IdempotentHint || annotations.OpenWorldHint == nil || !*annotations.OpenWorldHint {
			t.Fatalf("annotations=%#v", annotations)
		}
	}
	trigger, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "scan_organization", Arguments: map[string]any{"job": "org-scan"}})
	if err != nil || trigger.IsError || fake.scan.Target != domain.ScanOrganization || fake.scan.Ref.String() != "work::org-scan" {
		t.Fatalf("trigger=%#v scan=%#v err=%v", trigger, fake.scan, err)
	}
	log, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "scan_repository_log", Arguments: map[string]any{"job": "repository-scan", "limitBytes": 32}})
	if err != nil || log.IsError || fake.scanLog.Target != domain.ScanRepository || fake.scanLog.LimitBytes != 32 {
		t.Fatalf("log=%#v scanLog=%#v err=%v", log, fake.scanLog, err)
	}
	failure, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "scan_repository", Arguments: map[string]any{"job": "work::repository-scan", "org": "personal"}})
	if err != nil || !failure.IsError || len(failure.Content) != 1 || !strings.Contains(failure.Content[0].(*mcp.TextContent).Text, `"code":"ORG_CONFLICT"`) {
		t.Fatalf("failure=%#v err=%v", failure, err)
	}
}
