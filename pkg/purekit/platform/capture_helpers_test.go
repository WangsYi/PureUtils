//go:build windows

package platform

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"pureutils/pkg/purekit/core"
)

func TestSendInputStructSizesWin64(t *testing.T) {
	if unsafe.Sizeof(Input{}) != 40 {
		t.Fatalf("unsafe.Sizeof(Input) = %d, want 40", unsafe.Sizeof(Input{}))
	}
	if unsafe.Sizeof(MouseSendInput{}) != 40 {
		t.Fatalf("unsafe.Sizeof(MouseSendInput) = %d, want 40", unsafe.Sizeof(MouseSendInput{}))
	}
}

func TestWindowProbesSafe(t *testing.T) {
	wins := ListCapturableWindows()
	for _, w := range wins {
		if w.HWND == 0 || w.Bounds.W <= 0 || w.Bounds.H <= 0 {
			t.Fatalf("invalid capturable window entry: %+v", w)
		}
	}
	_, _ = ProbeForegroundWindow()
	if b, ok := WindowBounds(0); ok || !b.Empty() {
		t.Fatalf("WindowBounds(0) = (%+v, %v), want empty/false", b, ok)
	}
}

func TestBGRAToRGBABytes(t *testing.T) {
	src := []byte{
		10, 20, 30, 0, // pixel 0: B=10, G=20, R=30, A=0
		255, 128, 1, 42, // pixel 1: B=255, G=128, R=1, A=42
	}
	dst := make([]byte, len(src))
	bgraToRGBABytes(src, dst)
	want := []byte{
		30, 20, 10, 255,
		1, 128, 255, 255,
	}
	if !bytes.Equal(dst, want) {
		t.Fatalf("bgraToRGBABytes = %v, want %v", dst, want)
	}
}

func TestCaptureDIBSectionAndDDB(t *testing.T) {
	const w, h = 16, 16
	srcDC, _, _ := procCreateCompatibleDC.Call(0)
	if srcDC == 0 {
		t.Fatal("CreateCompatibleDC(src) failed")
	}
	defer procDeleteDC.Call(srcDC)

	memDC, _, _ := procCreateCompatibleDC.Call(0)
	if memDC == 0 {
		t.Fatal("CreateCompatibleDC(mem) failed")
	}
	defer procDeleteDC.Call(memDC)

	var bmi BitmapInfo
	bmi.Header.BiSize = uint32(unsafe.Sizeof(bmi.Header))
	bmi.Header.BiWidth = w
	bmi.Header.BiHeight = -h
	bmi.Header.BiPlanes = 1
	bmi.Header.BiBitCount = 32
	bmi.Header.BiCompression = BI_RGB
	bmi.Header.BiSizeImage = uint32(w * h * 4)

	var bitsPtr uintptr
	srcBmp, _, err := procCreateDIBSection.Call(srcDC, ptr(unsafe.Pointer(&bmi)), DIB_RGB_COLORS, ptr(unsafe.Pointer(&bitsPtr)), 0, 0)
	if srcBmp == 0 || bitsPtr == 0 {
		t.Fatalf("CreateDIBSection(src) failed: %v", err)
	}
	defer procDeleteObject.Call(srcBmp)

	oldSrc, _, _ := procSelectObject.Call(srcDC, srcBmp)
	if oldSrc == 0 {
		t.Fatal("SelectObject(src) failed")
	}
	defer procSelectObject.Call(srcDC, oldSrc)

	srcPixels := unsafe.Slice((*byte)(unsafe.Pointer(bitsPtr)), w*h*4)
	for i := 0; i < w*h; i++ {
		srcPixels[i*4+0] = byte(i & 0xFF) // B
		srcPixels[i*4+1] = 0x55           // G
		srcPixels[i*4+2] = 0xAA           // R
		srcPixels[i*4+3] = 0x00
	}
	_, _, _ = procGdiFlush.Call()

	bounds := core.RectI{X: 0, Y: 0, W: w, H: h}
	dibImg, err := captureWithDIBSection(HDC(srcDC), HDC(memDC), &bmi, bounds, false)
	if err != nil {
		t.Fatalf("captureWithDIBSection error: %v", err)
	}
	ddbImg, err := captureWithDDB(HDC(srcDC), HDC(memDC), &bmi, bounds, false)
	if err != nil {
		t.Fatalf("captureWithDDB error: %v", err)
	}
	for name, img := range map[string]struct {
		pix []byte
		w   int
		h   int
	}{
		"DIBSection": {pix: dibImg.Pix, w: dibImg.Bounds().Dx(), h: dibImg.Bounds().Dy()},
		"DDB":        {pix: ddbImg.Pix, w: ddbImg.Bounds().Dx(), h: ddbImg.Bounds().Dy()},
	} {
		if img.w != w || img.h != h {
			t.Fatalf("%s bounds = %dx%d, want %dx%d", name, img.w, img.h, w, h)
		}
		for i := 0; i < w*h; i++ {
			if img.pix[i*4+0] != 0xAA || img.pix[i*4+1] != 0x55 || img.pix[i*4+2] != byte(i&0xFF) || img.pix[i*4+3] != 255 {
				t.Fatalf("%s pixel %d = [%d %d %d %d], want [170 85 %d 255]",
					name, i, img.pix[i*4+0], img.pix[i*4+1], img.pix[i*4+2], img.pix[i*4+3], byte(i&0xFF))
			}
		}
	}
}

func TestCaptureRectSmall(t *testing.T) {
	vb := VirtualBounds()
	if vb.Empty() {
		t.Skip("no virtual desktop bounds in current session")
	}
	rect := core.RectI{X: vb.X, Y: vb.Y, W: min(16, vb.W), H: min(16, vb.H)}
	img, err := CaptureRect(rect, false)
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "The handle is invalid") || strings.Contains(msg, "Access is denied") {
			t.Skipf("interactive desktop BitBlt unavailable in this session: %v", err)
		}
		t.Fatalf("CaptureRect(%+v) error: %v", rect, err)
	}
	if img == nil || img.Bounds().Dx() != rect.W || img.Bounds().Dy() != rect.H {
		t.Fatalf("CaptureRect(%+v) got %+v", rect, img)
	}
}

func TestWindowEnumerationNoDeadlockOnBlockedOwnerThread(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	_ = EnsurePerMonitorV2()

	const className = "PureUtilsMsg_DeadlockReproWin"
	if err := registerClass(className); err != nil {
		t.Fatalf("registerClass(%q) failed: %v", className, err)
	}

	vb := VirtualBounds()
	enumBounds := vb
	winX, winY := 20, 20
	if !vb.Empty() {
		winX = vb.X + 20
		winY = vb.Y + 20
	} else {
		enumBounds = core.RectI{X: 0, Y: 0, W: 1920, H: 1080}
	}

	const (
		wsPopup   uint32 = 0x80000000
		wsVisible uint32 = 0x10000000
		wantTitle        = "PureUtils Deadlock Repro"
	)
	hInst, _, _ := procGetModuleHandleW.Call(0)
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(Utf16Ptr(className))),
		uintptr(unsafe.Pointer(Utf16Ptr(wantTitle))),
		uintptr(wsPopup|wsVisible),
		uintptr(int32(winX)),
		uintptr(int32(winY)),
		160,
		120,
		0,
		0,
		hInst,
		0,
	)
	if hwnd == 0 {
		t.Skipf("CreateWindowExW unavailable in current session: %v", err)
	}
	// Deferred after UnlockOSThread so LIFO runs DestroyWindow on the owning OS thread.
	defer procDestroyWindow.Call(hwnd)

	type probeResult struct {
		title   string
		rects   []core.RectI
		windows []CapturableWindow
	}
	done := make(chan probeResult, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done <- probeResult{
			title:   windowTitle(hwnd),
			rects:   VisibleWindowRects(enumBounds),
			windows: ListCapturableWindows(),
		}
	}()

	var res probeResult
	select {
	case res = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("window enumeration deadlocked against unpumped same-process owning thread")
	}

	if res.title != wantTitle {
		t.Fatalf("windowTitle(hwnd) = %q, want %q", res.title, wantTitle)
	}

	foundCapturable := false
	for _, w := range res.windows {
		if w.HWND == HWND(hwnd) {
			foundCapturable = true
			if w.Title != wantTitle {
				t.Fatalf("ListCapturableWindows entry title = %q, want %q", w.Title, wantTitle)
			}
			break
		}
	}
	if !foundCapturable && !isCloakedWindow(hwnd) {
		t.Fatalf("ListCapturableWindows did not include visible test window HWND %#x", hwnd)
	}

	wantRect := core.RectI{X: winX, Y: winY, W: 160, H: 120}.Intersect(enumBounds)
	if actualRect, hasRect := windowVisibleRect(hwnd); hasRect {
		wantRect = actualRect.Intersect(enumBounds)
	}
	if !wantRect.Empty() && !isCloakedWindow(hwnd) {
		foundRect := false
		for _, r := range res.rects {
			if r == wantRect {
				foundRect = true
				break
			}
		}
		if !foundRect {
			t.Fatalf("VisibleWindowRects did not include test window rect %+v (got %d rects)", wantRect, len(res.rects))
		}
	}
}
