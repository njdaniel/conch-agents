//go:build unix

package secret

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestPipeIsRefusedWithoutWaiting(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := FromFile(pipe); done <- err }()
	select {
	case err := <-done:
		if err != Unreadable {
			t.Errorf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a pipe blocked the loader")
	}
}
