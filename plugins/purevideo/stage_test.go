//go:build windows

package purevideo

import "testing"

func TestStagePointerStatePreventsTitlebarMaximizePauseAndSupportsDrag(t *testing.T) {
	var ps stagePointerState

	// 1. Stray WM_LBUTTONUP (e.g. double-clicking native titlebar to maximize moves the
	//    video stage under the held cursor before button release) must NEVER trigger play/pause.
	if ps.onLeftUp() {
		t.Fatal("stray WM_LBUTTONUP without prior WM_LBUTTONDOWN must not trigger click")
	}

	// 2. Normal single click with sub-threshold jitter triggers click without dragging.
	ps.onLeftDown(100, 100)
	if ps.onMouseMove(102, 103, true, 5, 5) {
		t.Fatal("sub-threshold jitter must not initiate window drag")
	}
	if !ps.onLeftUp() {
		t.Fatal("normal down+up on video stage must trigger play/pause click")
	}

	// 3. Pressing and dragging past threshold initiates window drag and suppresses play/pause.
	ps.onLeftDown(100, 100)
	if !ps.onMouseMove(108, 101, true, 5, 5) {
		t.Fatal("movement past drag threshold must initiate window drag")
	}
	if ps.onMouseMove(130, 110, true, 5, 5) {
		t.Fatal("subsequent movement after drag started must not re-trigger drag")
	}
	if ps.onLeftUp() {
		t.Fatal("releasing after window drag must not trigger play/pause")
	}

	// 4. Double-click resets pointer state so the second release never triggers play/pause.
	ps.onLeftDown(200, 200)
	ps.reset()
	if ps.onLeftUp() {
		t.Fatal("release after double-click/cancel reset must not trigger play/pause")
	}

	// 5. Moving without LMB held clears pressed state safely.
	ps.onLeftDown(50, 50)
	if ps.onMouseMove(90, 90, false, 5, 5) {
		t.Fatal("mouse move without left button held must not start drag")
	}
	if ps.onLeftUp() {
		t.Fatal("up after button was no longer held must not trigger click")
	}

	// 6. Pack/unpack signed screen/client coordinate round-trip (multi-monitor negative coords).
	lp := packPointLParam(-320, 480)
	gx, gy := unpackLParamPoint(lp)
	if gx != -320 || gy != 480 {
		t.Fatalf("pack/unpack (-320, 480) = (%d, %d)", gx, gy)
	}
}
