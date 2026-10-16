package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func piCompatMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, request)
		if err != nil || !isPiClient(request) {
			return result, err
		}
		switch method {
		case "tools/list":
			if listed, ok := result.(*mcp.ListToolsResult); ok {
				tools := make([]*mcp.Tool, len(listed.Tools))
				for i, tool := range listed.Tools {
					if tool == nil {
						continue
					}
					copy := *tool
					copy.OutputSchema = nil
					tools[i] = &copy
				}
				listed.Tools = tools
			}
		case "tools/call":
			if called, ok := result.(*mcp.CallToolResult); ok {
				if len(called.Content) == 0 && called.StructuredContent != nil {
					data, marshalErr := json.Marshal(called.StructuredContent)
					if marshalErr != nil {
						return nil, marshalErr
					}
					called.Content = []mcp.Content{&mcp.TextContent{Text: string(data)}}
				}
				called.StructuredContent = nil
			}
		}
		return result, nil
	}
}

func isPiClient(request mcp.Request) bool {
	serverSession, ok := request.GetSession().(*mcp.ServerSession)
	if !ok || serverSession == nil {
		return false
	}
	initialized := serverSession.InitializeParams()
	if initialized == nil || initialized.ClientInfo == nil {
		return false
	}
	return strings.HasPrefix(strings.ToLower(initialized.ClientInfo.Name), "pi-mcp")
}
