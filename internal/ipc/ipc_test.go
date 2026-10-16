package ipc

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var testIDCounter int64

// shortID keeps the resulting unix socket path well under the OS sun_path
// limit (104 bytes on Darwin) — t.TempDir() embeds the full test name and
// is too long for that once combined with RunDir()+id+".sock".
func shortID(prefix string) string {
	return fmt.Sprintf("%s%d", prefix, atomic.AddInt64(&testIDCounter, 1))
}

func withShortRunDir(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ipc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("JENDRAL_RUN_DIR", dir)
}

func TestServeAndNotifyRoundTrip(t *testing.T) {
	withShortRunDir(t)
	id := shortID("a")
	var reloads int32
	done := make(chan struct{})
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- Serve(id, func() error {
			atomic.AddInt32(&reloads, 1)
			return nil
		}, done)
	}()
	waitForSocket(t, id)

	if err := Notify(id); err != nil {
		t.Fatalf("notify: %v", err)
	}
	if got := atomic.LoadInt32(&reloads); got != 1 {
		t.Fatalf("reloads = %d, want 1", got)
	}

	close(done)
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not stop after done was closed")
	}
}

func TestNotifyWithNoListenerFails(t *testing.T) {
	withShortRunDir(t)
	id := shortID("b")
	err := Notify(id)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, syscall.ENOENT) {
		t.Fatalf("expected ENOENT, got %v", err)
	}
}

func waitForSocket(t *testing.T, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(SocketPath(id)); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("socket for %q never appeared", id)
}
