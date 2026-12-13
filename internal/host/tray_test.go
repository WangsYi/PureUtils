package host

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestTrayRecoveryBootRaceThenHealthy(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.trayWanted.Store(true)
	a.trayVerifyDelays = []time.Duration{
		10 * time.Millisecond,
		10 * time.Millisecond,
		10 * time.Millisecond,
		10 * time.Millisecond,
		10 * time.Millisecond,
	}

	var shellChecks atomic.Int32
	var healthy atomic.Bool
	var recreates atomic.Int32
	restoredCh := make(chan struct{}, 1)

	a.trayShellReadyFn = func() bool {
		// Taskbar not ready on first two probes, becomes ready on the 3rd.
		return shellChecks.Add(1) >= 3
	}
	a.trayHealthyFn = func() bool {
		if healthy.Load() {
			select {
			case restoredCh <- struct{}{}:
			default:
			}
			return true
		}
		return false
	}
	a.trayRecreateFn = func() error {
		recreates.Add(1)
		healthy.Store(true)
		return nil
	}

	a.scheduleTrayVerify(0)

	select {
	case <-restoredCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for tray recovery (shellChecks=%d recreates=%d)", shellChecks.Load(), recreates.Load())
	}

	// Ensure wave stops cleanly once healthy and no extra recreates occur.
	time.Sleep(80 * time.Millisecond)
	if got := recreates.Load(); got != 1 {
		t.Fatalf("recreates = %d, want 1", got)
	}
	if got := shellChecks.Load(); got != 4 {
		t.Fatalf("shellChecks = %d, want 4 (2 unready + 1 unhealthy + 1 verified)", got)
	}
}

func TestTrayRecoveryHealthySkipsRecreate(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.trayWanted.Store(true)
	a.trayVerifyDelays = []time.Duration{
		10 * time.Millisecond,
		10 * time.Millisecond,
		10 * time.Millisecond,
	}

	var checks atomic.Int32
	var recreates atomic.Int32
	doneCh := make(chan struct{}, 1)

	a.trayShellReadyFn = func() bool { return true }
	a.trayHealthyFn = func() bool {
		checks.Add(1)
		select {
		case doneCh <- struct{}{}:
		default:
		}
		return true
	}
	a.trayRecreateFn = func() error {
		recreates.Add(1)
		return nil
	}

	a.scheduleTrayVerify(0)

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for healthy verification")
	}

	time.Sleep(60 * time.Millisecond)
	if got := recreates.Load(); got != 0 {
		t.Fatalf("recreates = %d, want 0 when already healthy", got)
	}
	if got := checks.Load(); got != 1 {
		t.Fatalf("checks = %d, want 1", got)
	}
}

func TestTrayRecoveryBoundedCapAndShutdownCancel(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.trayWanted.Store(true)
	a.trayVerifyDelays = []time.Duration{
		10 * time.Millisecond,
		10 * time.Millisecond,
		10 * time.Millisecond,
	}

	var recreates atomic.Int32
	var checks atomic.Int32

	a.trayShellReadyFn = func() bool { return true }
	a.trayHealthyFn = func() bool {
		checks.Add(1)
		return false
	}
	a.trayRecreateFn = func() error {
		recreates.Add(1)
		return nil
	}

	a.scheduleTrayVerify(0)
	deadline := time.Now().Add(2 * time.Second)
	for recreates.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)
	if got := recreates.Load(); got != 3 {
		t.Fatalf("bounded recreates = %d, want 3", got)
	}
	if got := checks.Load(); got != 3 {
		t.Fatalf("bounded checks = %d, want 3", got)
	}

	// Now verify Shutdown cancels an in-flight recovery wave with no callbacks after Shutdown.
	a2 := testHostWithModules(t, CompiledModules(), nil, nil)
	a2.trayWanted.Store(true)
	a2.trayVerifyDelays = []time.Duration{
		15 * time.Millisecond,
		15 * time.Millisecond,
		15 * time.Millisecond,
		15 * time.Millisecond,
	}

	var callsAfterShutdown atomic.Int32
	firstAttempt := make(chan struct{}, 1)
	a2.trayShellReadyFn = func() bool { return true }
	a2.trayHealthyFn = func() bool {
		if a2.shuttingDown.Load() {
			callsAfterShutdown.Add(1)
		}
		return false
	}
	a2.trayRecreateFn = func() error {
		if a2.shuttingDown.Load() {
			callsAfterShutdown.Add(1)
		}
		select {
		case firstAttempt <- struct{}{}:
		default:
		}
		return nil
	}

	a2.scheduleTrayVerify(0)
	select {
	case <-firstAttempt:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first attempt before Shutdown")
	}

	a2.Shutdown()
	time.Sleep(80 * time.Millisecond)
	if got := callsAfterShutdown.Load(); got != 0 {
		t.Fatalf("callbacks observed after Shutdown = %d, want 0", got)
	}
}

func TestTrayRecoveryCoalescesBurst(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.trayWanted.Store(true)
	a.trayVerifyDelays = []time.Duration{
		40 * time.Millisecond,
		40 * time.Millisecond,
	}

	var checks atomic.Int32
	var recreates atomic.Int32
	doneCh := make(chan struct{}, 1)

	a.trayShellReadyFn = func() bool { return true }
	a.trayHealthyFn = func() bool {
		if recreates.Load() > 0 {
			checks.Add(1)
			select {
			case doneCh <- struct{}{}:
			default:
			}
			return true
		}
		checks.Add(1)
		return false
	}
	a.trayRecreateFn = func() error {
		recreates.Add(1)
		return nil
	}

	// Burst of triggers should coalesce into a single verification wave.
	for range 10 {
		a.scheduleTrayVerify(35 * time.Millisecond)
	}

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for coalesced verification wave")
	}

	time.Sleep(100 * time.Millisecond)
	if got := recreates.Load(); got != 1 {
		t.Fatalf("coalesced recreates = %d, want 1", got)
	}
	if got := checks.Load(); got != 2 {
		t.Fatalf("coalesced checks = %d, want 2", got)
	}
}
