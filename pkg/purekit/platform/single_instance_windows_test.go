//go:build windows

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestSingleInstanceLockAckFramingAndBurst(t *testing.T) {
	appName := fmt.Sprintf("PureUtils-TestSingleInstance-%d", time.Now().UnixNano())
	lock, acquired, err := AcquireSingleInstanceLock(appName, []string{"--background"})
	if err != nil {
		t.Fatalf("AcquireSingleInstanceLock failed: %v", err)
	}
	if !acquired || lock == nil {
		t.Fatalf("expected primary lock acquired=true, got acquired=%v lock=%v", acquired, lock)
	}
	defer lock.Close()

	// Early forward before SetHandler should buffer cleanly and flush in order.
	if lock2, acq2, err2 := AcquireSingleInstanceLock(appName, []string{"--early-first"}); err2 != nil || acq2 || lock2 != nil {
		t.Fatalf("expected early forward acq=false, got lock=%v acq=%v err=%v", lock2, acq2, err2)
	}

	var mu sync.Mutex
	var got [][]string
	allDone := make(chan struct{}, 1)
	const burstCount = 50
	lock.SetHandler(func(args []string) {
		mu.Lock()
		got = append(got, args)
		if len(got) == 1+burstCount {
			select {
			case allDone <- struct{}{}:
			default:
			}
		}
		mu.Unlock()
	})

	start := time.Now()
	for i := 0; i < burstCount; i++ {
		if i%2 == 0 {
			if !ForwardSingleInstanceArgs(appName, []string{fmt.Sprintf("--cmd-%d", i)}) {
				t.Fatalf("ForwardSingleInstanceArgs[%d] returned false", i)
			}
		} else {
			l2, acq, lerr := AcquireSingleInstanceLock(appName, []string{fmt.Sprintf("--cmd-%d", i)})
			if lerr != nil || acq || l2 != nil {
				t.Fatalf("AcquireSingleInstanceLock forward[%d] got lock=%v acq=%v err=%v", i, l2, acq, lerr)
			}
		}
	}
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("50 forwards took %v, want < 2s", elapsed)
	}

	select {
	case <-allDone:
	case <-time.After(2 * time.Second):
		mu.Lock()
		n := len(got)
		mu.Unlock()
		t.Fatalf("timed out waiting for %d messages, got %d", 1+burstCount, n)
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got[0], []string{"--early-first"}) {
		t.Fatalf("got[0] = %v, want [--early-first]", got[0])
	}
	for i := 0; i < burstCount; i++ {
		want := []string{fmt.Sprintf("--cmd-%d", i)}
		if !slices.Equal(got[1+i], want) {
			t.Fatalf("got[%d] = %v, want %v", 1+i, got[1+i], want)
		}
	}

	// Idempotent Close and socket file cleanup.
	sockPath := singleInstanceSocketPath(appName)
	lock.Close()
	lock.Close()
	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket %s to be removed on Close, stat err=%v", sockPath, err)
	}
}

func TestSingleInstanceStaleSocketCleanup(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "stale.sock")
	if err := os.WriteFile(sockPath, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	lock, acquired, err := acquireSingleInstanceLockAt(sockPath, []string{"--background"})
	if err != nil {
		t.Fatalf("acquireSingleInstanceLockAt on stale socket failed: %v", err)
	}
	if !acquired || lock == nil {
		t.Fatalf("expected acquired=true after removing stale socket")
	}
	lock.Close()
}
