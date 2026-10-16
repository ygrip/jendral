package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type compatInput struct {
	Value string `json:"value"`
}

type compatOutput struct {
	Data map[string]string `json:"data"`
}

func TestPiCompatShapesToolResultsByClient(t *testing.T) {
	for _, test := range []struct {
		name             string
		wantStructured   bool
		wantOutputSchema bool
	}{
		{name: "pi-mcp-test", wantStructured: false, wantOutputSchema: false},
		{name: "claude-code", wantStructured: true, wantOutputSchema: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := mcp.NewServer(&mcp.Implementation{Name: "test-server"}, nil)
			server.AddReceivingMiddleware(piCompatMiddleware)
			mcp.AddTool(server, &mcp.Tool{Name: "echo"}, func(_ context.Context, _ *mcp.CallToolRequest, input compatInput) (*mcp.CallToolResult, compatOutput, error) {
				return nil, compatOutput{Data: map[string]string{"value": input.Value}}, nil
			})
			server.AddTool(&mcp.Tool{Name: "manual", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{StructuredContent: map[string]string{"answer": "preserved"}}, nil
			})

			serverTransport, clientTransport := mcp.NewInMemoryTransports()
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- server.Run(ctx, serverTransport) }()
			client := mcp.NewClient(&mcp.Implementation{Name: test.name}, nil)
			session, err := client.Connect(ctx, clientTransport, nil)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = session.Close()
				cancel()
				if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			})

			listed, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			var echo *mcp.Tool
			for _, tool := range listed.Tools {
				if tool.Name == "echo" {
					echo = tool
					break
				}
			}
			if echo == nil || (echo.OutputSchema != nil) != test.wantOutputSchema {
				t.Fatalf("echo output schema present=%v, want %v", echo != nil && echo.OutputSchema != nil, test.wantOutputSchema)
			}
			called, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"value": "kept"}})
			if err != nil {
				t.Fatal(err)
			}
			if got := called.StructuredContent != nil; got != test.wantStructured {
				t.Fatalf("structuredContent present=%v, want %v", got, test.wantStructured)
			}
			if len(called.Content) == 0 {
				t.Fatal("result has no text content")
			}
			text := called.Content[0].(*mcp.TextContent).Text
			var payload map[string]any
			if err := json.Unmarshal([]byte(text), &payload); err != nil {
				t.Fatalf("text is not JSON: %q: %v", text, err)
			}
			data, ok := payload["data"].(map[string]any)
			if !ok || data["value"] != "kept" || !strings.Contains(text, "kept") {
				t.Fatalf("text payload=%#v text=%q", payload, text)
			}
			manual, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "manual"})
			if err != nil {
				t.Fatal(err)
			}
			if test.wantStructured {
				if manual.StructuredContent == nil || len(manual.Content) != 0 {
					t.Fatalf("non-pi manual result=%#v", manual)
				}
			} else {
				if manual.StructuredContent != nil || len(manual.Content) != 1 {
					t.Fatalf("pi manual result=%#v", manual)
				}
				text := manual.Content[0].(*mcp.TextContent).Text
				var payload map[string]string
				if err := json.Unmarshal([]byte(text), &payload); err != nil || payload["answer"] != "preserved" {
					t.Fatalf("manual text=%q payload=%#v err=%v", text, payload, err)
				}
			}
		})
	}
}
