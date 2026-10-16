package mcpconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Result struct {
	Client  string
	Path    string
	Changed bool
	Message string
}

func Install(binary, home, client string) ([]Result, error) {
	if client == "" {
		client = "auto"
	}
	if client != "auto" && client != "codex" && client != "claude" {
		return nil, fmt.Errorf("unknown MCP client %q; use auto, codex, or claude", client)
	}
	results := make([]Result, 0, 2)
	if client == "auto" || client == "codex" {
		result, err := configureCodex(filepath.Join(home, ".codex", "config.toml"), binary)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	if client == "auto" || client == "claude" {
		result, err := configureClaude(filepath.Join(home, ".claude.json"), binary)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

func configureCodex(path, binary string) (Result, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return Result{Client: "codex", Path: path, Message: "not detected"}, nil
	} else if err != nil {
		return Result{}, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Result{}, err
	}
	if strings.Contains(string(content), "[mcp_servers.jendral]") {
		return Result{Client: "codex", Path: path, Message: "already configured"}, nil
	}
	if err := backup(path); err != nil {
		return Result{}, err
	}
	entry := fmt.Sprintf("\n[mcp_servers.jendral]\ncommand = %q\nargs = [\"mcp\"]\n", binary)
	if err := os.WriteFile(path, append(content, []byte(entry)...), 0o600); err != nil {
		return Result{}, err
	}
	return Result{Client: "codex", Path: path, Changed: true, Message: "configured"}, nil
}

func configureClaude(path, binary string) (Result, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return Result{Client: "claude", Path: path, Message: "not detected"}, nil
	} else if err != nil {
		return Result{}, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Result{}, err
	}
	var root map[string]any
	if err := json.Unmarshal(content, &root); err != nil {
		return Result{}, fmt.Errorf("parse Claude settings: %w", err)
	}
	servers, _ := root["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
		root["mcpServers"] = servers
	}
	if _, exists := servers["jendral"]; exists {
		return Result{Client: "claude", Path: path, Message: "already configured"}, nil
	}
	if err := backup(path); err != nil {
		return Result{}, err
	}
	servers["jendral"] = map[string]any{"command": binary, "args": []string{"mcp"}}
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return Result{}, err
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		return Result{}, err
	}
	return Result{Client: "claude", Path: path, Changed: true, Message: "configured"}, nil
}

func backup(path string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path+".jendral-backup-"+time.Now().UTC().Format("20060102150405"), content, 0o600)
}
