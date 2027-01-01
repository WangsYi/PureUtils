//go:build windows

package platform

import (
	"runtime"
	"sync"
	"syscall"
	"testing"
	"unsafe"
)

func TestIsWindows10OrEarlierVersion(t *testing.T) {
	tests := []struct {
		name  string
		major uint32
		build uint32
		want  bool
	}{
		{"Win7", 6, 7601, true},
		{"Win10_1809_LTSC", 10, 17763, true},
		{"Win10_22H2", 10, 19045, true},
		{"Win11_21H2", 10, 22000, false},
		{"Win11_24H2", 10, 26100, false},
		{"Future", 11, 100, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isWindows10OrEarlierVersion(tc.major, tc.build); got != tc.want {
				t.Fatalf("isWindows10OrEarlierVersion(%d, %d) = %v, want %v", tc.major, tc.build, got, tc.want)
			}
		})
	}
	if b := WindowsBuildNumber(); b == 0 {
		t.Fatalf("expected WindowsBuildNumber() > 0, got 0")
	}
}

func TestShouldExpandWin10HiddenTitleBarToFullRect(t *testing.T) {
	if !shouldExpandWin10HiddenTitleBarToFullRect(false, wsThickFrame) {
		t.Fatal("expected true for restored resizable window")
	}
	if shouldExpandWin10HiddenTitleBarToFullRect(true, wsThickFrame) {
		t.Fatal("expected false for maximized window")
	}
	if shouldExpandWin10HiddenTitleBarToFullRect(false, 0) {
		t.Fatal("expected false without WS_THICKFRAME")
	}
}

func TestWin10ResizeHitTest(t *testing.T) {
	wr := Rect{Left: 100, Top: 100, Right: 500, Bottom: 400}
	border, corner := win10ResizeBorderPx(96)
	if border != 6 || corner != 12 {
		t.Fatalf("unexpected 96 DPI metrics: border=%d corner=%d", border, corner)
	}

	tests := []struct {
		name       string
		pt         Point
		includeTop bool
		want       uintptr
	}{
		{"left", Point{100, 250}, true, htLeft},
		{"right", Point{499, 250}, true, htRight},
		{"bottom", Point{300, 399}, true, htBottom},
		{"top_included", Point{300, 100}, true, htTop},
		{"top_excluded", Point{300, 100}, false, 0},
		{"top_left_included", Point{102, 102}, true, htTopLeft},
		{"top_right_excluded", Point{497, 102}, false, 0},
		{"top_right_included", Point{497, 102}, true, htTopRight},
		{"bottom_left", Point{102, 397}, false, htBottomLeft},
		{"bottom_right", Point{497, 397}, false, htBottomRight},
		{"interior", Point{300, 250}, true, 0},
		{"outside", Point{99, 250}, true, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := win10ResizeHitTest(tc.pt, wr, border, corner, tc.includeTop); got != tc.want {
				t.Fatalf("win10ResizeHitTest(%+v, includeTop=%v) = %d, want %d", tc.pt, tc.includeTop, got, tc.want)
			}
		})
	}

	// Negative multi-monitor coordinates.
	negX, negY := int32(-40), int32(-120)
	pt := decodeScreenPointLParam(packPointLParam(negX, negY))
	if pt.X != -40 || pt.Y != -120 {
		t.Fatalf("decodeScreenPointLParam = %+v, want (-40, -120)", pt)
	}
}

func TestApplyWin10HiddenTitleBarFrameFixZeroHWND(t *testing.T) {
	if ApplyWin10HiddenTitleBarFrameFix(0) {
		t.Fatal("expected false for zero HWND")
	}
}

var (
	testWin10FrameClassOnce sync.Once
	testWin10FrameClassErr  error
	testWin10FrameClassName = "PureUtilsWin10FrameTestClass"
)

func testWin10FrameWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	type ncCalcSizeParams struct {
		Rgrc  [3]Rect
		Lppos uintptr
	}
	if msg == wmNCCalcSize && wParam != 0 && lParam != 0 {
		params := (*ncCalcSizeParams)(unsafe.Pointer(lParam))
		top := params.Rgrc[0].Top
		ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
		params.Rgrc[0].Top = top
		return ret
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func packPointLParam(x, y int32) uintptr {
	return (uintptr(uint16(int16(x))) & 0xFFFF) | ((uintptr(uint16(int16(y))) & 0xFFFF) << 16)
}

func TestWin10HiddenTitleBarFrameSubclassRealWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const (
		wsOverlappedWindow = 0x00CF0000
		htClient           = 1
	)
	procGetClientRect := user32.NewProc("GetClientRect")
	procSendMessageW := user32.NewProc("SendMessageW")

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className := Utf16Ptr(testWin10FrameClassName)
	testWin10FrameClassOnce.Do(func() {
		wc := WndClassEx{
			CbSize:        uint32(unsafe.Sizeof(WndClassEx{})),
			LpfnWndProc:   syscall.NewCallback(testWin10FrameWndProc),
			HInstance:     HINSTANCE(hInst),
			LpszClassName: className,
		}
		atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			testWin10FrameClassErr = err
		}
	})
	if testWin10FrameClassErr != nil {
		t.Fatalf("RegisterClassExW failed: %v", testWin10FrameClassErr)
	}

	rawHWND, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(Utf16Ptr("Win10FrameFixTest"))),
		wsOverlappedWindow,
		100, 100, 400, 300,
		0, 0, hInst, 0,
	)
	if rawHWND == 0 {
		t.Fatalf("CreateWindowExW failed: %v", err)
	}
	hwnd := HWND(rawHWND)
	defer procDestroyWindow.Call(rawHWND)

	// Force initial WM_NCCALCSIZE before installing the subclass.
	procSetWindowPos.Call(rawHWND, 0, 0, 0, 0, 0, SWP_FRAMECHANGED|SWP_NOMOVE|SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE)

	var wr, before Rect
	procGetWindowRect.Call(rawHWND, uintptr(unsafe.Pointer(&wr)))
	if r, _, _ := procGetClientRect.Call(rawHWND, uintptr(unsafe.Pointer(&before))); r == 0 {
		t.Fatal("GetClientRect (before) failed")
	}
	winW, winH := wr.Right-wr.Left, wr.Bottom-wr.Top
	if before.Right >= winW || before.Bottom >= winH {
		t.Fatalf("expected non-client borders before subclass: client=%+v win=%dx%d", before, winW, winH)
	}

	if !installWin10HiddenTitleBarFrameSubclass(hwnd) {
		t.Fatal("installWin10HiddenTitleBarFrameSubclass failed")
	}

	var after Rect
	if r, _, _ := procGetClientRect.Call(rawHWND, uintptr(unsafe.Pointer(&after))); r == 0 {
		t.Fatal("GetClientRect (after) failed")
	}
	if after.Right != winW || after.Bottom != winH {
		t.Fatalf("expected full client area %dx%d after subclass, got %+v", winW, winH, after)
	}

	// Verify 8-way WM_NCHITTEST edge resizing on the real subclassed window.
	procGetWindowRect.Call(rawHWND, uintptr(unsafe.Pointer(&wr)))
	hitTests := []struct {
		name string
		x, y int32
		want uintptr
	}{
		{"left", wr.Left + 1, (wr.Top + wr.Bottom) / 2, htLeft},
		{"right", wr.Right - 2, (wr.Top + wr.Bottom) / 2, htRight},
		{"bottom", (wr.Left + wr.Right) / 2, wr.Bottom - 2, htBottom},
		{"bottom_right", wr.Right - 2, wr.Bottom - 2, htBottomRight},
		{"interior", (wr.Left + wr.Right) / 2, (wr.Top + wr.Bottom) / 2, htClient},
	}
	for _, ht := range hitTests {
		got, _, _ := procSendMessageW.Call(rawHWND, wmNCHitTest, 0, packPointLParam(ht.x, ht.y))
		if got != ht.want {
			t.Errorf("WM_NCHITTEST %s (%d,%d) = %d, want %d", ht.name, ht.x, ht.y, got, ht.want)
		}
	}

	// Second call must be idempotent.
	if !installWin10HiddenTitleBarFrameSubclass(hwnd) {
		t.Fatal("second installWin10HiddenTitleBarFrameSubclass returned false")
	}

	procDestroyWindow.Call(rawHWND)
	win10FrameFixMu.Lock()
	_, stillTracked := win10FrameFixHWNDs[hwnd]
	win10FrameFixMu.Unlock()
	if stillTracked {
		t.Fatal("expected HWND to be removed from win10FrameFixHWNDs on WM_NCDESTROY")
	}
}
