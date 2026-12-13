//go:build windows

package platform

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskbarMessagesAndShellWindow(t *testing.T) {
	msg := RegisterTaskbarCreatedMessage()
	if msg == 0 {
		t.Fatal("RegisterTaskbarCreatedMessage() returned 0")
	}

	// Ensure UIPI exemption setup does not panic or fail.
	AllowTaskbarMessages()

	// Just verify ShellTrayWindow executes safely (may be non-zero on desktop, 0 in headless sessions).
	_ = ShellTrayWindow()
}

func TestTaskbarWatcherBroadcastAndClose(t *testing.T) {
	msg := RegisterTaskbarCreatedMessage()
	if msg == 0 {
		t.Fatal("RegisterTaskbarCreatedMessage() returned 0")
	}

	var calls atomic.Int32
	fired := make(chan struct{}, 4)
	w, err := WatchTaskbarCreated(func() {
		calls.Add(1)
		select {
		case fired <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatalf("WatchTaskbarCreated failed: %v", err)
	}
	if w.HWND() == 0 {
		w.Close()
		t.Fatal("WatchTaskbarCreated returned HWND=0")
	}

	r, _, postErr := procPostMessageW.Call(uintptr(w.HWND()), uintptr(msg), 0, 0)
	if r == 0 {
		w.Close()
		t.Fatalf("PostMessageW(TaskbarCreated) failed: %v", postErr)
	}

	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		w.Close()
		t.Fatal("timed out waiting for TaskbarCreated callback")
	}

	if got := calls.Load(); got != 1 {
		w.Close()
		t.Fatalf("calls = %d, want 1", got)
	}

	// Verify Close is idempotent and waits cleanly.
	done := make(chan struct{})
	go func() {
		w.Close()
		w.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for idempotent TaskbarWatcher.Close()")
	}
}
