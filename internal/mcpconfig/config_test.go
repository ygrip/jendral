package mcpconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallConfiguresDetectedClientsIdempotently(t *testing.T) {
	home := t.TempDir()
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.Mkdir(filepath.Dir(codexPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexPath, []byte("model = \"gpt\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	claudePath := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudePath, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	results, err := Install("/tmp/jendral", home, "auto")
	if err != nil || len(results) != 2 || !results[0].Changed || !results[1].Changed {
		t.Fatalf("results=%#v err=%v", results, err)
	}
	codex, err := os.ReadFile(codexPath)
	if err != nil || !strings.Contains(string(codex), "[mcp_servers.jendral]") || !strings.Contains(string(codex), `command = "/tmp/jendral"`) {
		t.Fatalf("codex=%q err=%v", codex, err)
	}
	claude, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(claude, &root); err != nil {
		t.Fatal(err)
	}
	servers := root["mcpServers"].(map[string]any)
	if servers["jendral"].(map[string]any)["command"] != "/tmp/jendral" {
		t.Fatalf("servers=%#v", servers)
	}
	results, err = Install("/tmp/jendral", home, "auto")
	if err != nil || results[0].Changed || results[1].Changed || results[0].Message != "already configured" || results[1].Message != "already configured" {
		t.Fatalf("results=%#v err=%v", results, err)
	}
}

func TestInstallRejectsUnknownClient(t *testing.T) {
	if _, err := Install("/tmp/jendral", t.TempDir(), "other"); err == nil {
		t.Fatal("expected error")
	}
}
