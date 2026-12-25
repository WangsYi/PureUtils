//go:build windows

package purevideo

import (
	"testing"

	"pureutils/pkg/purekit/config"
)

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

func TestComputeStageRectAndPlayerInsets(t *testing.T) {
	// Windowed at 96 DPI (100%): stage starts below 40px top bar and stops above 70px bottom bar.
	x, y, w, h := computeStageRect(1080, 700, 96, topBarDIP, transportBarDIP)
	if x != 0 || y != 40 || w != 1080 || h != 590 {
		t.Fatalf("96 DPI windowed = (%d,%d,%d,%d), want (0,40,1080,590)", x, y, w, h)
	}

	// Windowed at 144 DPI (150%): 40 -> 60px top, 70 -> 105px bottom.
	x, y, w, h = computeStageRect(1620, 1050, 144, topBarDIP, transportBarDIP)
	if x != 0 || y != 60 || w != 1620 || h != 885 {
		t.Fatalf("144 DPI windowed = (%d,%d,%d,%d), want (0,60,1620,885)", x, y, w, h)
	}

	// Windowed at 192 DPI (200%): 40 -> 80px top, 70 -> 140px bottom.
	x, y, w, h = computeStageRect(2160, 1400, 192, topBarDIP, transportBarDIP)
	if x != 0 || y != 80 || w != 2160 || h != 1180 {
		t.Fatalf("192 DPI windowed = (%d,%d,%d,%d), want (0,80,2160,1180)", x, y, w, h)
	}

	// Fullscreen (topBarDIP=0, bottomBarDIP=0): fills entire screen edge-to-edge.
	x, y, w, h = computeStageRect(1920, 1080, 144, 0, 0)
	if x != 0 || y != 0 || w != 1920 || h != 1080 {
		t.Fatalf("fullscreen = (%d,%d,%d,%d), want (0,0,1920,1080)", x, y, w, h)
	}

	// Tiny/collapsed window clamps cleanly without negative dimensions.
	x, y, w, h = computeStageRect(0, 30, 96, topBarDIP, transportBarDIP)
	if x != 0 || y != 30 || w != 1 || h != 0 {
		t.Fatalf("tiny window = (%d,%d,%d,%d), want (0,30,1,0)", x, y, w, h)
	}

	// Player.stageInsetsDIP reflects windowed chrome vs fullscreen edge-to-edge.
	p := NewPlayer(config.DefaultPureVideoConfig(), PlayerCallbacks{Headless: true})
	defer p.Shutdown()
	top, bot := p.stageInsetsDIP()
	if top != topBarDIP || bot != transportBarDIP {
		t.Fatalf("windowed stageInsetsDIP = (%v,%v), want (%v,%v)", top, bot, topBarDIP, transportBarDIP)
	}
	p.chromeTopH = 44
	top, bot = p.stageInsetsDIP()
	if top != 44 || bot != transportBarDIP {
		t.Fatalf("taller titlebar stageInsetsDIP = (%v,%v), want (44,%v)", top, bot, transportBarDIP)
	}
	p.fullscreen = true
	top, bot = p.stageInsetsDIP()
	if top != 0 || bot != 0 {
		t.Fatalf("fullscreen stageInsetsDIP = (%v,%v), want (0,0)", top, bot)
	}
}
