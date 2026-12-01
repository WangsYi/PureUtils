//go:build windows

package purerecord

import (
	"math"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

type borderState int

const (
	borderHidden borderState = iota
	borderReady
	borderRecording
	borderPaused
)

type borderDragHandle int

const (
	borderHandleNone borderDragHandle = iota
	borderHandleMove
	borderHandleNW
	borderHandleN
	borderHandleNE
	borderHandleE
	borderHandleSE
	borderHandleS
	borderHandleSW
	borderHandleW
)

const (
	borderStripThicknessPx     = 3
	borderInteractiveHitBandPx = 10
	borderCornerHitZonePx      = 18
	borderMidHitZonePx         = 14
	borderMinRegionSidePx      = 64
)

var (
	bUser32   = windows.NewLazySystemDLL("user32.dll")
	bGdi32    = windows.NewLazySystemDLL("gdi32.dll")
	bKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	bRegisterClassExW     = bUser32.NewProc("RegisterClassExW")
	bCreateWindowExW      = bUser32.NewProc("CreateWindowExW")
	bDestroyWindow        = bUser32.NewProc("DestroyWindow")
	bDefWindowProcW       = bUser32.NewProc("DefWindowProcW")
	bShowWindow           = bUser32.NewProc("ShowWindow")
	bSetWindowPos         = bUser32.NewProc("SetWindowPos")
	bSetLayeredWindowAttr = bUser32.NewProc("SetLayeredWindowAttributes")
	bUpdateLayeredWindow  = bUser32.NewProc("UpdateLayeredWindow")
	bGetWindowLongPtrW    = bUser32.NewProc("GetWindowLongPtrW")
	bSetWindowLongPtrW    = bUser32.NewProc("SetWindowLongPtrW")
	bSetWindowRgn         = bUser32.NewProc("SetWindowRgn")
	bGetDC                = bUser32.NewProc("GetDC")
	bReleaseDC            = bUser32.NewProc("ReleaseDC")
	bBeginPaint           = bUser32.NewProc("BeginPaint")
	bEndPaint             = bUser32.NewProc("EndPaint")
	bFillRect             = bUser32.NewProc("FillRect")
	bDrawTextW            = bUser32.NewProc("DrawTextW")
	bInvalidateRect       = bUser32.NewProc("InvalidateRect")
	bSetCapture           = bUser32.NewProc("SetCapture")
	bReleaseCapture       = bUser32.NewProc("ReleaseCapture")
	bGetCursorPos         = bUser32.NewProc("GetCursorPos")
	bSetCursor            = bUser32.NewProc("SetCursor")
	bLoadCursorW          = bUser32.NewProc("LoadCursorW")
	bTrackMouseEvent      = bUser32.NewProc("TrackMouseEvent")
	bGetMessageW          = bUser32.NewProc("GetMessageW")
	bTranslateMessage     = bUser32.NewProc("TranslateMessage")
	bDispatchMessageW     = bUser32.NewProc("DispatchMessageW")
	bPostMessageW         = bUser32.NewProc("PostMessageW")
	bPostThreadMessageW   = bUser32.NewProc("PostThreadMessageW")

	bCreateCompatibleDC    = bGdi32.NewProc("CreateCompatibleDC")
	bDeleteDC              = bGdi32.NewProc("DeleteDC")
	bCreateDIBSection      = bGdi32.NewProc("CreateDIBSection")
	bSelectObject          = bGdi32.NewProc("SelectObject")
	bCreateSolidBrush      = bGdi32.NewProc("CreateSolidBrush")
	bCreatePen             = bGdi32.NewProc("CreatePen")
	bRoundRect             = bGdi32.NewProc("RoundRect")
	bCreateRoundRectRgn    = bGdi32.NewProc("CreateRoundRectRgn")
	bCreateFontW           = bGdi32.NewProc("CreateFontW")
	bGetTextExtentPoint32W = bGdi32.NewProc("GetTextExtentPoint32W")
	bSetBkMode             = bGdi32.NewProc("SetBkMode")
	bSetTextColor          = bGdi32.NewProc("SetTextColor")
	bDeleteObject          = bGdi32.NewProc("DeleteObject")

	bGetModuleHandleW   = bKernel32.NewProc("GetModuleHandleW")
	bGetCurrentThreadID = bKernel32.NewProc("GetCurrentThreadId")
)

const (
	bWMDestroy        = 0x0002
	bWMPaint          = 0x000F
	bWMQuit           = 0x0012
	bWMEraseBkgnd     = 0x0014
	bWMSetCursor      = 0x0020
	bWMMouseActivate  = 0x0021
	bWMMouseMove      = 0x0200
	bWMLButtonDown    = 0x0201
	bWMLButtonUp      = 0x0202
	bWMCaptureChanged = 0x0215
	bWMMouseLeave     = 0x02A3
	bWMAppUpdate      = 0x8000 + 11
	bWMAppHide        = 0x8000 + 12
	bWMAppClose       = 0x8000 + 13

	bMANoActivate    = 3
	bGWLExStyle      = ^uintptr(19)
	bWSPopup         = 0x80000000
	bWSExTopmost     = 0x00000008
	bWSExTransparent = 0x00000020
	bWSExToolWindow  = 0x00000080
	bWSExLayered     = 0x00080000
	bWSExNoActivate  = 0x08000000
	bLWAAlpha        = 0x00000002
	bULWAlpha        = 0x00000002
	bSWHid           = 0
	bSWPNoSize       = 0x0001
	bSWPNoMove       = 0x0002
	bSWPNoActivate   = 0x0010
	bSWPFrameChanged = 0x0020
	bSWPShowWindow   = 0x0040
	bHWNDTopmost     = ^uintptr(0)
	bTMELeave        = 0x00000002

	bIDCArrow    = 32512
	bIDCSizeNWSE = 32642
	bIDCSizeNESW = 32643
	bIDCSizeWE   = 32644
	bIDCSizeNS   = 32645
	bIDCSizeAll  = 32646

	bDTLeft       = 0x00000000
	bDTVCenter    = 0x00000004
	bDTSingleLine = 0x00000020
	bDTNoPrefix   = 0x00000800
	bTransparent  = 1
	bPSSolid      = 0
)

type bWndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type bPaintStruct struct {
	hdc        uintptr
	fErase     int32
	rcPaint    bRect
	fRestore   int32
	fIncUpdate int32
	_          [32]byte
}

type bPoint struct {
	x, y int32
}

type bSize struct {
	cx, cy int32
}

type bRect struct {
	left, top, right, bottom int32
}

type bMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      bPoint
}

type bTrackMouseEventData struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

type bBitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type bLayeredDIB struct {
	dc, bmp, old uintptr
	px           []uint32
	w, h         int32
}

func newBorderLayeredDIB(screenDC uintptr, w, h int32) *bLayeredDIB {
	if w <= 0 || h <= 0 {
		return nil
	}
	hdr := bBitmapInfoHeader{
		biWidth:    w,
		biHeight:   -h,
		biPlanes:   1,
		biBitCount: 32,
	}
	hdr.biSize = uint32(unsafe.Sizeof(hdr))
	var bits unsafe.Pointer
	bmp, _, _ := bCreateDIBSection.Call(screenDC, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil
	}
	dc, _, _ := bCreateCompatibleDC.Call(screenDC)
	if dc == 0 {
		bDeleteObject.Call(bmp)
		return nil
	}
	old, _, _ := bSelectObject.Call(dc, bmp)
	return &bLayeredDIB{
		dc:  dc,
		bmp: bmp,
		old: old,
		px:  unsafe.Slice((*uint32)(bits), int(w)*int(h)),
		w:   w,
		h:   h,
	}
}

func (d *bLayeredDIB) free() {
	if d == nil {
		return
	}
	bSelectObject.Call(d.dc, d.old)
	bDeleteDC.Call(d.dc)
	bDeleteObject.Call(d.bmp)
}

func (d *bLayeredDIB) fill(col uint32) {
	for i := range d.px {
		d.px[i] = col
	}
}

func (d *bLayeredDIB) fillRect(x0, y0, x1, y1 int, col uint32) {
	w, h := int(d.w), int(d.h)
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}
	for y := y0; y < y1; y++ {
		row := y * w
		for x := x0; x < x1; x++ {
			d.px[row+x] = col
		}
	}
}

func (d *bLayeredDIB) drawKnob(cx, cy int, fillCol, borderCol uint32) {
	const half = 4 // 8x8 px knob strictly inside the 10px exterior band
	x0, y0 := cx-half, cy-half
	x1, y1 := cx+half, cy+half
	if x0 < 0 {
		x1 -= x0
		x0 = 0
	}
	if y0 < 0 {
		y1 -= y0
		y0 = 0
	}
	if x1 > int(d.w) {
		shift := x1 - int(d.w)
		x0 = max(0, x0-shift)
		x1 = int(d.w)
	}
	if y1 > int(d.h) {
		shift := y1 - int(d.h)
		y0 = max(0, y0-shift)
		y1 = int(d.h)
	}
	d.fillRect(x0, y0, x1, y1, borderCol)
	if x1-x0 > 2 && y1-y0 > 2 {
		d.fillRect(x0+1, y0+1, x1-1, y1-1, fillCol)
	}
}

func premulARGB(r, g, b, a uint8) uint32 {
	pr := uint32(r) * uint32(a) / 255
	pg := uint32(g) * uint32(a) / 255
	pb := uint32(b) * uint32(a) / 255
	return uint32(a)<<24 | pr<<16 | pg<<8 | pb
}

func rgbColorRef(r, g, b uint8) uint32 {
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

type borderWindowInfo struct {
	b        *recordingBorder
	stripIdx int // 0..3 = perimeter strips, 4 = top drag pill
}

var (
	borderClassOnce sync.Once
	borderClassErr  error
	borderWndProcCB = syscall.NewCallback(borderWindowProc)
	borderMap       sync.Map // hwnd -> borderWindowInfo
)

func ensureBorderClass() error {
	borderClassOnce.Do(func() {
		hInst, _, _ := bGetModuleHandleW.Call(0)
		clsName, _ := windows.UTF16PtrFromString("PureRecordBorderStrip")
		wc := bWndClassEx{
			cbSize:        uint32(unsafe.Sizeof(bWndClassEx{})),
			lpfnWndProc:   borderWndProcCB,
			hInstance:     hInst,
			lpszClassName: clsName,
		}
		atom, _, err := bRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			borderClassErr = err
		}
	})
	return borderClassErr
}

// computeBorderStrips returns 4 physical rectangles (top, bottom, left, right)
// outlining rect on its outer perimeter so border lines never intrude into captured content.
func computeBorderStrips(rect core.RectI, thickness int) [4]core.RectI {
	if rect.W <= 0 || rect.H <= 0 {
		return [4]core.RectI{}
	}
	if thickness < 1 {
		thickness = borderStripThicknessPx
	}
	t := thickness
	top := core.RectI{X: rect.X - t, Y: rect.Y - t, W: rect.W + 2*t, H: t}
	bottom := core.RectI{X: rect.X - t, Y: rect.Y + rect.H, W: rect.W + 2*t, H: t}
	left := core.RectI{X: rect.X - t, Y: rect.Y, W: t, H: rect.H}
	right := core.RectI{X: rect.X + rect.W, Y: rect.Y, W: t, H: rect.H}
	return [4]core.RectI{top, bottom, left, right}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func hitTestBorderHandle(rect core.RectI, stripIdx int, px, py int) borderDragHandle {
	switch stripIdx {
	case 4:
		return borderHandleMove
	case 0: // top
		if px <= rect.X+borderCornerHitZonePx {
			return borderHandleNW
		}
		if px >= rect.X+rect.W-borderCornerHitZonePx {
			return borderHandleNE
		}
		if rect.W >= 120 && absInt(px-(rect.X+rect.W/2)) <= borderMidHitZonePx {
			return borderHandleN
		}
		return borderHandleMove
	case 1: // bottom
		if px <= rect.X+borderCornerHitZonePx {
			return borderHandleSW
		}
		if px >= rect.X+rect.W-borderCornerHitZonePx {
			return borderHandleSE
		}
		if rect.W >= 120 && absInt(px-(rect.X+rect.W/2)) <= borderMidHitZonePx {
			return borderHandleS
		}
		return borderHandleMove
	case 2: // left
		if py <= rect.Y+borderCornerHitZonePx {
			return borderHandleNW
		}
		if py >= rect.Y+rect.H-borderCornerHitZonePx {
			return borderHandleSW
		}
		if rect.H >= 120 && absInt(py-(rect.Y+rect.H/2)) <= borderMidHitZonePx {
			return borderHandleW
		}
		return borderHandleMove
	case 3: // right
		if py <= rect.Y+borderCornerHitZonePx {
			return borderHandleNE
		}
		if py >= rect.Y+rect.H-borderCornerHitZonePx {
			return borderHandleSE
		}
		if rect.H >= 120 && absInt(py-(rect.Y+rect.H/2)) <= borderMidHitZonePx {
			return borderHandleE
		}
		return borderHandleMove
	default:
		return borderHandleNone
	}
}

func applyBorderDrag(orig core.RectI, handle borderDragHandle, dx, dy int, bounds core.RectI) core.RectI {
	if handle == borderHandleMove {
		nx := orig.X + dx
		ny := orig.Y + dy
		if !bounds.Empty() {
			if orig.W <= bounds.W {
				nx = clampInt(nx, bounds.X, bounds.X+bounds.W-orig.W)
			}
			if orig.H <= bounds.H {
				ny = clampInt(ny, bounds.Y, bounds.Y+bounds.H-orig.H)
			}
		}
		return core.RectI{X: nx, Y: ny, W: orig.W, H: orig.H}
	}

	left, top := orig.X, orig.Y
	right, bottom := orig.X+orig.W, orig.Y+orig.H
	movesLeft := handle == borderHandleNW || handle == borderHandleW || handle == borderHandleSW
	movesRight := handle == borderHandleNE || handle == borderHandleE || handle == borderHandleSE
	movesTop := handle == borderHandleNW || handle == borderHandleN || handle == borderHandleNE
	movesBottom := handle == borderHandleSW || handle == borderHandleS || handle == borderHandleSE
	if !movesLeft && !movesRight && !movesTop && !movesBottom {
		return orig
	}

	if movesLeft {
		left += dx
		if !bounds.Empty() {
			left = max(bounds.X, left)
		}
		left = min(left, right-borderMinRegionSidePx)
	}
	if movesRight {
		right += dx
		if !bounds.Empty() {
			right = min(bounds.X+bounds.W, right)
		}
		right = max(right, left+borderMinRegionSidePx)
	}
	if movesTop {
		top += dy
		if !bounds.Empty() {
			top = max(bounds.Y, top)
		}
		top = min(top, bottom-borderMinRegionSidePx)
	}
	if movesBottom {
		bottom += dy
		if !bounds.Empty() {
			bottom = min(bounds.Y+bounds.H, bottom)
		}
		bottom = max(bottom, top+borderMinRegionSidePx)
	}

	w := max(borderMinRegionSidePx, (right-left)&^1)
	h := max(borderMinRegionSidePx, (bottom-top)&^1)
	if movesLeft && !movesRight {
		left = right - w
	} else {
		right = left + w
	}
	if movesTop && !movesBottom {
		top = bottom - h
	} else {
		bottom = top + h
	}
	return core.RectI{X: left, Y: top, W: w, H: h}
}

func computeDragPillRect(rect, bounds core.RectI, pillW, pillH int) core.RectI {
	if pillW <= 0 {
		pillW = 160
	}
	if pillH <= 0 {
		pillH = 26
	}
	const gap = 4
	const pad = 4
	x := rect.X + (rect.W-pillW)/2
	y := rect.Y - pillH - gap
	if !bounds.Empty() {
		if y < bounds.Y {
			y = rect.Y + rect.H + gap
		}
		if y+pillH > bounds.Y+bounds.H {
			maxY := max(bounds.Y+pad, bounds.Y+bounds.H-pillH-pad)
			y = clampInt(y, bounds.Y+pad, maxY)
		}
		if pillW+2*pad <= bounds.W {
			x = clampInt(x, bounds.X+pad, bounds.X+bounds.W-pillW-pad)
		}
	}
	return core.RectI{X: x, Y: y, W: pillW, H: pillH}
}

func borderColorRef(st borderState) uint32 {
	switch st {
	case borderRecording:
		return rgbColorRef(0xEF, 0x44, 0x44)
	case borderPaused:
		return rgbColorRef(0xF5, 0x9E, 0x0B)
	default:
		return rgbColorRef(0x38, 0xBD, 0xF8)
	}
}

func borderColorPremul(st borderState) uint32 {
	switch st {
	case borderRecording:
		return premulARGB(0xEF, 0x44, 0x44, 0xFF)
	case borderPaused:
		return premulARGB(0xF5, 0x9E, 0x0B, 0xFF)
	default:
		return premulARGB(0x38, 0xBD, 0xF8, 0xFF)
	}
}

type recordingBorder struct {
	headless bool

	mu           sync.Mutex
	rect         core.RectI
	state        borderState
	interactive  bool
	positioned   bool
	hwnds        [4]uintptr
	pillHwnd     uintptr
	onRectChange func(rect core.RectI, dragging bool)
	threadID     uint32
	closed       bool

	// Fields exclusively owned by runThread().
	appliedTransparentKnown bool
	appliedInteractive      bool
	stripsVisible           bool
	pillVisible             bool
	pillHovered             bool
	pillFont                uintptr
	pillFontDPI             uint32
	pillRgnSize             bSize
	pillRect                core.RectI
	pillDPI                 uint32

	dragActive   bool
	dragHandle   borderDragHandle
	dragStartPt  bPoint
	dragOrigRect core.RectI
	dragBounds   core.RectI

	readyCh   chan struct{}
	closeOnce sync.Once
}

func newRecordingBorder(headless bool) *recordingBorder {
	b := &recordingBorder{
		headless: headless,
		readyCh:  make(chan struct{}),
	}
	if headless {
		close(b.readyCh)
		return b
	}
	go b.runThread()
	<-b.readyCh
	return b
}

func (b *recordingBorder) SetOnRectChange(fn func(rect core.RectI, dragging bool)) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.onRectChange = fn
	b.mu.Unlock()
}

func (b *recordingBorder) Update(rect core.RectI, st borderState) {
	b.UpdateInteractive(rect, st, false)
}

func (b *recordingBorder) UpdateInteractive(rect core.RectI, st borderState, interactive bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed || (b.positioned && b.rect == rect && b.state == st && b.interactive == interactive) {
		b.mu.Unlock()
		return
	}
	b.rect = rect
	b.state = st
	b.interactive = interactive
	b.positioned = true
	h0 := b.hwnds[0]
	b.mu.Unlock()
	if b.headless || h0 == 0 {
		return
	}
	if st == borderHidden || rect.W <= 0 || rect.H <= 0 {
		bPostMessageW.Call(h0, bWMAppHide, 0, 0)
		return
	}
	bPostMessageW.Call(h0, bWMAppUpdate, 0, 0)
}

func (b *recordingBorder) Hide() {
	if b == nil {
		return
	}
	b.mu.Lock()
	rect := b.rect
	b.mu.Unlock()
	b.UpdateInteractive(rect, borderHidden, false)
}

func (b *recordingBorder) Close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		h0 := b.hwnds[0]
		tid := b.threadID
		b.mu.Unlock()
		if b.headless {
			return
		}
		if h0 != 0 {
			bPostMessageW.Call(h0, bWMAppClose, 0, 0)
		} else if tid != 0 {
			bPostThreadMessageW.Call(uintptr(tid), bWMQuit, 0, 0)
		}
	})
}

func (b *recordingBorder) runThread() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	tid, _, _ := bGetCurrentThreadID.Call()
	b.mu.Lock()
	b.threadID = uint32(tid)
	b.mu.Unlock()

	if err := ensureBorderClass(); err != nil {
		close(b.readyCh)
		return
	}
	hInst, _, _ := bGetModuleHandleW.Call(0)
	clsName, _ := windows.UTF16PtrFromString("PureRecordBorderStrip")
	title, _ := windows.UTF16PtrFromString("PureRecord Border")
	stripExStyle := uintptr(bWSExTopmost | bWSExToolWindow | bWSExLayered | bWSExNoActivate | bWSExTransparent)

	for i := 0; i < 4; i++ {
		hwnd, _, _ := bCreateWindowExW.Call(
			stripExStyle,
			uintptr(unsafe.Pointer(clsName)),
			uintptr(unsafe.Pointer(title)),
			bWSPopup,
			0, 0, 10, 10,
			0, 0, hInst, 0,
		)
		if hwnd != 0 {
			// NOTE: Never call SetLayeredWindowAttributes on hwnds[0..3]; they render exclusively via UpdateLayeredWindow.
			b.hwnds[i] = hwnd
			borderMap.Store(hwnd, borderWindowInfo{b: b, stripIdx: i})
		}
	}

	pillExStyle := uintptr(bWSExTopmost | bWSExToolWindow | bWSExLayered | bWSExNoActivate)
	pillTitle, _ := windows.UTF16PtrFromString("PureRecord Drag Handle")
	pillHwnd, _, _ := bCreateWindowExW.Call(
		pillExStyle,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(pillTitle)),
		bWSPopup,
		0, 0, 160, 26,
		0, 0, hInst, 0,
	)
	if pillHwnd != 0 {
		// pillHwnd renders via SetLayeredWindowAttributes + SetWindowRgn + GDI WM_PAINT (never UpdateLayeredWindow).
		bSetLayeredWindowAttr.Call(pillHwnd, 0, 242, bLWAAlpha)
		b.pillHwnd = pillHwnd
		borderMap.Store(pillHwnd, borderWindowInfo{b: b, stripIdx: 4})
	}
	close(b.readyCh)

	var msg bMsg
	for {
		r, _, _ := bGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		bTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		bDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	if b.pillFont != 0 {
		bDeleteObject.Call(b.pillFont)
		b.pillFont = 0
	}
	b.mu.Lock()
	for i := 0; i < 4; i++ {
		if b.hwnds[i] != 0 {
			borderMap.Delete(b.hwnds[i])
			b.hwnds[i] = 0
		}
	}
	if b.pillHwnd != 0 {
		borderMap.Delete(b.pillHwnd)
		b.pillHwnd = 0
	}
	b.mu.Unlock()
}

func (b *recordingBorder) ensurePillFontLockedOnThread(dpi uint32) uintptr {
	if dpi < 96 {
		dpi = 96
	}
	if b.pillFont != 0 && b.pillFontDPI == dpi {
		return b.pillFont
	}
	if b.pillFont != 0 {
		bDeleteObject.Call(b.pillFont)
		b.pillFont = 0
	}
	height := -int32(math.Round(12.0 * float64(dpi) / 96.0))
	if height == 0 {
		height = -12
	}
	faceName := "Segoe UI"
	if i18n.IsZH() {
		faceName = "Microsoft YaHei UI"
	}
	facePtr, _ := windows.UTF16PtrFromString(faceName)
	const fwMedium = 500
	const defaultCharset = 1
	const clearTypeQuality = 5
	font, _, _ := bCreateFontW.Call(
		uintptr(height), 0, 0, 0, fwMedium, 0, 0, 0,
		defaultCharset, 0, 0, clearTypeQuality, 0,
		uintptr(unsafe.Pointer(facePtr)),
	)
	b.pillFont = font
	b.pillFontDPI = dpi
	return font
}

func (b *recordingBorder) applyStripInteractiveStyle(hwnds [4]uintptr, interactive bool) {
	if b.appliedTransparentKnown && b.appliedInteractive == interactive {
		return
	}
	for _, h := range hwnds {
		if h == 0 {
			continue
		}
		ex, _, _ := bGetWindowLongPtrW.Call(h, bGWLExStyle)
		if interactive {
			ex &^= bWSExTransparent
		} else {
			ex |= bWSExTransparent
		}
		bSetWindowLongPtrW.Call(h, bGWLExStyle, ex)
		bSetWindowPos.Call(h, 0, 0, 0, 0, 0, bSWPNoMove|bSWPNoSize|bSWPNoActivate|bSWPFrameChanged)
	}
	b.appliedTransparentKnown = true
	b.appliedInteractive = interactive
}

func (b *recordingBorder) renderStripLayered(hwnd uintptr, stripIdx int, stripRect, rect core.RectI, st borderState, interactive bool) {
	screenDC, _, _ := bGetDC.Call(0)
	if screenDC == 0 {
		return
	}
	defer bReleaseDC.Call(0, screenDC)

	w, h := int32(max(1, stripRect.W)), int32(max(1, stripRect.H))
	dib := newBorderLayeredDIB(screenDC, w, h)
	if dib == nil {
		return
	}
	defer dib.free()

	if !interactive {
		dib.fill(borderColorPremul(st))
	} else {
		const t = borderInteractiveHitBandPx
		halo := premulARGB(0x0F, 0x17, 0x2A, 217)
		line := premulARGB(0x38, 0xBD, 0xF8, 0xFF)
		knobFill := premulARGB(0xFF, 0xFF, 0xFF, 0xFF)
		knobBorder := premulARGB(0x02, 0x84, 0xC7, 0xFF)
		// Alpha=1 cushion makes the entire 10px strip hit-testable without darkening the desktop.
		dib.fill(premulARGB(0, 0, 0, 1))

		switch stripIdx {
		case 0: // top
			dib.fillRect(t-3, t-3, t+rect.W+3, t-2, halo)
			dib.fillRect(t-2, t-2, t+rect.W+2, t, line)
			dib.drawKnob(t-2, t-4, knobFill, knobBorder)
			dib.drawKnob(t+rect.W+2, t-4, knobFill, knobBorder)
			if rect.W >= 120 {
				dib.drawKnob(t+rect.W/2, t-4, knobFill, knobBorder)
			}
		case 1: // bottom
			dib.fillRect(t-3, 2, t+rect.W+3, 3, halo)
			dib.fillRect(t-2, 0, t+rect.W+2, 2, line)
			dib.drawKnob(t-2, 4, knobFill, knobBorder)
			dib.drawKnob(t+rect.W+2, 4, knobFill, knobBorder)
			if rect.W >= 120 {
				dib.drawKnob(t+rect.W/2, 4, knobFill, knobBorder)
			}
		case 2: // left
			dib.fillRect(t-3, 0, t-2, rect.H, halo)
			dib.fillRect(t-2, 0, t, rect.H, line)
			if rect.H >= 120 {
				dib.drawKnob(t-4, rect.H/2, knobFill, knobBorder)
			}
		case 3: // right
			dib.fillRect(2, 0, 3, rect.H, halo)
			dib.fillRect(0, 0, 2, rect.H, line)
			if rect.H >= 120 {
				dib.drawKnob(4, rect.H/2, knobFill, knobBorder)
			}
		}
	}

	dstPt := bPoint{x: int32(stripRect.X), y: int32(stripRect.Y)}
	sz := bSize{cx: w, cy: h}
	var srcPt bPoint
	blend := uint32(255<<16 | 1<<24) // AC_SRC_OVER, SourceConstantAlpha=255, AC_SRC_ALPHA
	bUpdateLayeredWindow.Call(
		hwnd, screenDC,
		uintptr(unsafe.Pointer(&dstPt)), uintptr(unsafe.Pointer(&sz)),
		dib.dc, uintptr(unsafe.Pointer(&srcPt)),
		0, uintptr(unsafe.Pointer(&blend)), bULWAlpha,
	)
}

func (b *recordingBorder) updatePillOnThread(rect core.RectI) {
	if b.pillHwnd == 0 {
		return
	}
	dpi := uint32(96)
	var pillClampBounds core.RectI
	if mon, err := platform.MonitorForRect(rect); err == nil {
		if mon.DPI >= 96 {
			dpi = mon.DPI
		}
		pillClampBounds = mon.Bounds
	} else {
		pillClampBounds = platform.VirtualBounds()
	}

	font := b.ensurePillFontLockedOnThread(dpi)
	scale := float64(dpi) / 96.0
	label := i18n.F("拖动区域 · %d×%d", "Drag Region · %d×%d", rect.W, rect.H)
	u16, _ := windows.UTF16FromString(label)
	var textSz bSize
	if dc, _, _ := bCreateCompatibleDC.Call(0); dc != 0 {
		old := uintptr(0)
		if font != 0 {
			old, _, _ = bSelectObject.Call(dc, font)
		}
		if len(u16) > 1 {
			bGetTextExtentPoint32W.Call(dc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&textSz)))
		}
		if old != 0 {
			bSelectObject.Call(dc, old)
		}
		bDeleteDC.Call(dc)
	}

	padX := int(math.Round(10 * scale))
	gripW := int(math.Round(10 * scale))
	gap := int(math.Round(6 * scale))
	pillW := max(int(math.Round(124*scale)), padX+gripW+gap+int(textSz.cx)+padX)
	pillH := max(int(math.Round(24*scale)), int(textSz.cy)+int(math.Round(8*scale)))
	pillRect := computeDragPillRect(rect, pillClampBounds, pillW, pillH)

	b.pillRect = pillRect
	b.pillDPI = dpi

	if b.pillRgnSize.cx != int32(pillRect.W) || b.pillRgnSize.cy != int32(pillRect.H) {
		rgn, _, _ := bCreateRoundRectRgn.Call(0, 0, uintptr(pillRect.W+1), uintptr(pillRect.H+1), uintptr(pillRect.H), uintptr(pillRect.H))
		if rgn != 0 {
			ok, _, _ := bSetWindowRgn.Call(b.pillHwnd, rgn, 1)
			if ok == 0 {
				bDeleteObject.Call(rgn)
			} else {
				b.pillRgnSize = bSize{cx: int32(pillRect.W), cy: int32(pillRect.H)}
			}
		}
	}

	bSetWindowPos.Call(
		b.pillHwnd, bHWNDTopmost,
		uintptr(int32(pillRect.X)), uintptr(int32(pillRect.Y)),
		uintptr(int32(pillRect.W)), uintptr(int32(pillRect.H)),
		bSWPNoActivate|bSWPShowWindow,
	)
	b.pillVisible = true
	bInvalidateRect.Call(b.pillHwnd, 0, 0)
}

func (b *recordingBorder) hideAllOnThread(hwnds [4]uintptr) {
	if b.dragActive {
		b.dragActive = false
		b.dragHandle = borderHandleNone
		bReleaseCapture.Call()
	}
	b.pillHovered = false
	for _, h := range hwnds {
		if h != 0 {
			bShowWindow.Call(h, bSWHid)
		}
	}
	b.stripsVisible = false
	if b.pillHwnd != 0 && b.pillVisible {
		bShowWindow.Call(b.pillHwnd, bSWHid)
		b.pillVisible = false
	}
}

func (b *recordingBorder) applyLayoutOnThread() {
	b.mu.Lock()
	rect := b.rect
	st := b.state
	interactive := b.interactive && st == borderReady
	hwnds := b.hwnds
	b.mu.Unlock()

	if st == borderHidden || rect.W <= 0 || rect.H <= 0 {
		b.hideAllOnThread(hwnds)
		return
	}
	if !interactive && b.dragActive {
		b.dragActive = false
		b.dragHandle = borderHandleNone
		b.pillHovered = false
		bReleaseCapture.Call()
	}

	b.applyStripInteractiveStyle(hwnds, interactive)
	thickness := borderStripThicknessPx
	if interactive {
		thickness = borderInteractiveHitBandPx
	}
	strips := computeBorderStrips(rect, thickness)
	needShow := !b.stripsVisible
	for i, s := range strips {
		h := hwnds[i]
		if h == 0 {
			continue
		}
		b.renderStripLayered(h, i, s, rect, st, interactive)
		if needShow {
			bSetWindowPos.Call(h, bHWNDTopmost, 0, 0, 0, 0, bSWPNoMove|bSWPNoSize|bSWPNoActivate|bSWPShowWindow)
		}
	}
	b.stripsVisible = true

	if interactive {
		b.updatePillOnThread(rect)
	} else if b.pillHwnd != 0 && b.pillVisible {
		bShowWindow.Call(b.pillHwnd, bSWHid)
		b.pillVisible = false
	}
}

func (b *recordingBorder) paintPillOnThread(hdc uintptr) {
	w := int32(b.pillRect.W)
	h := int32(b.pillRect.H)
	if w <= 0 || h <= 0 {
		return
	}
	dpi := b.pillDPI
	if dpi < 96 {
		dpi = 96
	}
	scale := float64(dpi) / 96.0
	font := b.ensurePillFontLockedOnThread(dpi)

	bgCol := rgbColorRef(0x0F, 0x17, 0x2A)
	borderCol := rgbColorRef(0x38, 0xBD, 0xF8)
	gripCol := rgbColorRef(0x94, 0xA3, 0xB8)
	if b.dragActive || b.pillHovered {
		bgCol = rgbColorRef(0x16, 0x22, 0x3B)
		borderCol = rgbColorRef(0x7D, 0xD3, 0xFC)
		gripCol = rgbColorRef(0xE2, 0xE8, 0xF0)
	}

	bgBrush, _, _ := bCreateSolidBrush.Call(uintptr(bgCol))
	pen, _, _ := bCreatePen.Call(bPSSolid, 1, uintptr(borderCol))
	oldBrush := uintptr(0)
	oldPen := uintptr(0)
	if bgBrush != 0 {
		oldBrush, _, _ = bSelectObject.Call(hdc, bgBrush)
	}
	if pen != 0 {
		oldPen, _, _ = bSelectObject.Call(hdc, pen)
	}
	bRoundRect.Call(hdc, 0, 0, uintptr(w), uintptr(h), uintptr(h), uintptr(h))
	if oldPen != 0 {
		bSelectObject.Call(hdc, oldPen)
	}
	if oldBrush != 0 {
		bSelectObject.Call(hdc, oldBrush)
	}
	if pen != 0 {
		bDeleteObject.Call(pen)
	}
	if bgBrush != 0 {
		bDeleteObject.Call(bgBrush)
	}

	// Draw subtle 2x3 dot grip on the left.
	padX := int32(math.Round(10 * scale))
	gripW := int32(math.Round(10 * scale))
	gap := int32(math.Round(6 * scale))
	dotSz := max(int32(2), int32(math.Round(2*scale)))
	stepX := max(dotSz+1, int32(math.Round(4*scale)))
	stepY := max(dotSz+1, int32(math.Round(4*scale)))
	gripH := 2*stepY + dotSz
	gx0 := padX + max(int32(0), (gripW-(stepX+dotSz))/2)
	gy0 := (h - gripH) / 2
	if gripBrush, _, _ := bCreateSolidBrush.Call(uintptr(gripCol)); gripBrush != 0 {
		for r := int32(0); r < 3; r++ {
			for colIdx := int32(0); colIdx < 2; colIdx++ {
				dx := gx0 + colIdx*stepX
				dy := gy0 + r*stepY
				dotRect := bRect{left: dx, top: dy, right: dx + dotSz, bottom: dy + dotSz}
				bFillRect.Call(hdc, uintptr(unsafe.Pointer(&dotRect)), gripBrush)
			}
		}
		bDeleteObject.Call(gripBrush)
	}

	b.mu.Lock()
	rect := b.rect
	b.mu.Unlock()
	label := i18n.F("拖动区域 · %d×%d", "Drag Region · %d×%d", rect.W, rect.H)
	u16, _ := windows.UTF16FromString(label)
	if len(u16) > 1 {
		oldFont := uintptr(0)
		if font != 0 {
			oldFont, _, _ = bSelectObject.Call(hdc, font)
		}
		bSetBkMode.Call(hdc, bTransparent)
		bSetTextColor.Call(hdc, uintptr(rgbColorRef(0xF8, 0xFA, 0xFC)))
		tr := bRect{
			left:   padX + gripW + gap,
			top:    0,
			right:  max(padX+gripW+gap+1, w-padX),
			bottom: h,
		}
		bDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&tr)), bDTLeft|bDTVCenter|bDTSingleLine|bDTNoPrefix)
		if oldFont != 0 {
			bSelectObject.Call(hdc, oldFont)
		}
	}
}

func cursorResourceForHandle(handle borderDragHandle) uintptr {
	switch handle {
	case borderHandleMove:
		return bIDCSizeAll
	case borderHandleNW, borderHandleSE:
		return bIDCSizeNWSE
	case borderHandleNE, borderHandleSW:
		return bIDCSizeNESW
	case borderHandleN, borderHandleS:
		return bIDCSizeNS
	case borderHandleE, borderHandleW:
		return bIDCSizeWE
	default:
		return bIDCArrow
	}
}

func (b *recordingBorder) applyHandleCursor(handle borderDragHandle) {
	cur, _, _ := bLoadCursorW.Call(0, cursorResourceForHandle(handle))
	if cur != 0 {
		bSetCursor.Call(cur)
	}
}

func borderWindowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	raw, ok := borderMap.Load(hwnd)
	if !ok {
		r, _, _ := bDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}
	info := raw.(borderWindowInfo)
	b := info.b

	switch msg {
	case bWMMouseActivate:
		return bMANoActivate

	case bWMSetCursor:
		if uint16(lParam&0xFFFF) == 1 {
			if b.dragActive {
				b.applyHandleCursor(b.dragHandle)
				return 1
			}
			b.mu.Lock()
			interactive := b.interactive && b.state == borderReady && !b.closed
			rect := b.rect
			b.mu.Unlock()
			if interactive {
				var pt bPoint
				bGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
				b.applyHandleCursor(hitTestBorderHandle(rect, info.stripIdx, int(pt.x), int(pt.y)))
				return 1
			}
		}

	case bWMLButtonDown:
		b.mu.Lock()
		interactive := b.interactive && b.state == borderReady && !b.closed
		rect := b.rect
		b.mu.Unlock()
		if !interactive {
			return 0
		}
		var pt bPoint
		bGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		handle := hitTestBorderHandle(rect, info.stripIdx, int(pt.x), int(pt.y))
		if handle == borderHandleNone {
			return 0
		}
		b.dragActive = true
		b.dragHandle = handle
		b.dragStartPt = pt
		b.dragOrigRect = rect
		b.dragBounds = platform.VirtualBounds()
		bSetCapture.Call(hwnd)
		b.applyHandleCursor(handle)
		if info.stripIdx == 4 && b.pillHwnd != 0 {
			bInvalidateRect.Call(b.pillHwnd, 0, 0)
		}
		return 0

	case bWMMouseMove:
		if info.stripIdx == 4 && !b.dragActive && !b.pillHovered {
			b.pillHovered = true
			var tme bTrackMouseEventData
			tme.cbSize = uint32(unsafe.Sizeof(tme))
			tme.dwFlags = bTMELeave
			tme.hwndTrack = hwnd
			bTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			bInvalidateRect.Call(hwnd, 0, 0)
		}
		if !b.dragActive {
			return 0
		}
		var pt bPoint
		bGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		dx := int(pt.x - b.dragStartPt.x)
		dy := int(pt.y - b.dragStartPt.y)
		next := applyBorderDrag(b.dragOrigRect, b.dragHandle, dx, dy, b.dragBounds)
		b.applyHandleCursor(b.dragHandle)

		b.mu.Lock()
		changed := next != b.rect
		if changed {
			b.rect = next
		}
		cb := b.onRectChange
		b.mu.Unlock()
		if changed {
			b.applyLayoutOnThread()
			if cb != nil {
				cb(next, true)
			}
		}
		return 0

	case bWMMouseLeave:
		if info.stripIdx == 4 && b.pillHovered {
			b.pillHovered = false
			bInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case bWMLButtonUp:
		if !b.dragActive {
			return 0
		}
		var pt bPoint
		bGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		dx := int(pt.x - b.dragStartPt.x)
		dy := int(pt.y - b.dragStartPt.y)
		next := applyBorderDrag(b.dragOrigRect, b.dragHandle, dx, dy, b.dragBounds)
		b.dragActive = false
		b.dragHandle = borderHandleNone
		bReleaseCapture.Call()

		b.mu.Lock()
		changed := next != b.rect
		if changed {
			b.rect = next
		}
		cb := b.onRectChange
		b.mu.Unlock()
		if changed {
			b.applyLayoutOnThread()
		} else if b.pillHwnd != 0 {
			bInvalidateRect.Call(b.pillHwnd, 0, 0)
		}
		if cb != nil {
			cb(next, false)
		}
		return 0

	case bWMCaptureChanged:
		if b.dragActive && lParam != hwnd {
			b.dragActive = false
			b.dragHandle = borderHandleNone
			b.mu.Lock()
			rect := b.rect
			cb := b.onRectChange
			b.mu.Unlock()
			if b.pillHwnd != 0 {
				bInvalidateRect.Call(b.pillHwnd, 0, 0)
			}
			if cb != nil {
				cb(rect, false)
			}
		}
		return 0

	case bWMAppUpdate:
		b.applyLayoutOnThread()
		return 0

	case bWMAppHide:
		b.mu.Lock()
		hwnds := b.hwnds
		b.mu.Unlock()
		b.hideAllOnThread(hwnds)
		return 0

	case bWMAppClose:
		if b.dragActive {
			b.dragActive = false
			bReleaseCapture.Call()
		}
		b.mu.Lock()
		hwnds := b.hwnds
		pillHwnd := b.pillHwnd
		b.mu.Unlock()
		for _, h := range hwnds {
			if h != 0 {
				borderMap.Delete(h)
				bDestroyWindow.Call(h)
			}
		}
		if pillHwnd != 0 {
			borderMap.Delete(pillHwnd)
			bDestroyWindow.Call(pillHwnd)
		}
		bPostMessageW.Call(0, bWMQuit, 0, 0)
		bPostThreadMessageW.Call(uintptr(b.threadID), bWMQuit, 0, 0)
		return 0

	case bWMEraseBkgnd:
		return 1

	case bWMPaint:
		var ps bPaintStruct
		hdc, _, _ := bBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			if info.stripIdx == 4 {
				b.paintPillOnThread(hdc)
			} else {
				b.mu.Lock()
				colRef := borderColorRef(b.state)
				b.mu.Unlock()
				brush, _, _ := bCreateSolidBrush.Call(uintptr(colRef))
				if brush != 0 {
					bFillRect.Call(hdc, uintptr(unsafe.Pointer(&ps.rcPaint)), brush)
					bDeleteObject.Call(brush)
				}
			}
			bEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0

	case bWMDestroy:
		borderMap.Delete(hwnd)
		return 0
	}
	r, _, _ := bDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}
