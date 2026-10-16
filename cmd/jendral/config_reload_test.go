package main

import (
	"bytes"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ygrip/jendral/internal/ipc"
)

func shortRunDir(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cfg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("JENDRAL_RUN_DIR", dir)
}

func TestConfigReloadWithNoRunningMCPReportsNotReloaded(t *testing.T) {
	shortRunDir(t)
	var stdout, stderr bytes.Buffer
	if code := configCommand([]string{"reload"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode %q: %v", stdout.String(), err)
	}
	if reloaded, _ := result["reloaded"].(bool); reloaded {
		t.Fatalf("expected reloaded=false, got %#v", result)
	}
}

func TestConfigReloadNotifiesRunningMCP(t *testing.T) {
	shortRunDir(t)
	var reloads int32
	done := make(chan struct{})
	defer close(done)
	go ipc.Serve(ipcServerID, func() error {
		atomic.AddInt32(&reloads, 1)
		return nil
	}, done)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ipc.SocketPath(ipcServerID)); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var stdout, stderr bytes.Buffer
	if code := configCommand([]string{"reload"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	var result map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode %q: %v", stdout.String(), err)
	}
	if reloaded, _ := result["reloaded"].(bool); !reloaded {
		t.Fatalf("expected reloaded=true, got %#v", result)
	}
	if atomic.LoadInt32(&reloads) != 1 {
		t.Fatalf("reload callback not invoked")
	}
}
