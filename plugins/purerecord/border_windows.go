//go:build windows

package purerecord

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/platform"
)

type borderState int

const (
	borderHidden borderState = iota
	borderReady
	borderRecording
	borderPaused
)

const borderStripThicknessPx = 3

var (
	bUser32   = windows.NewLazySystemDLL("user32.dll")
	bGdi32    = windows.NewLazySystemDLL("gdi32.dll")
	bKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	bRegisterClassExW        = bUser32.NewProc("RegisterClassExW")
	bCreateWindowExW         = bUser32.NewProc("CreateWindowExW")
	bDestroyWindow           = bUser32.NewProc("DestroyWindow")
	bDefWindowProcW          = bUser32.NewProc("DefWindowProcW")
	bShowWindow              = bUser32.NewProc("ShowWindow")
	bSetWindowPos            = bUser32.NewProc("SetWindowPos")
	bSetLayeredWindowAttr    = bUser32.NewProc("SetLayeredWindowAttributes")
	bBeginPaint              = bUser32.NewProc("BeginPaint")
	bEndPaint                = bUser32.NewProc("EndPaint")
	bFillRect                = bUser32.NewProc("FillRect")
	bInvalidateRect          = bUser32.NewProc("InvalidateRect")
	bGetMessageW             = bUser32.NewProc("GetMessageW")
	bTranslateMessage        = bUser32.NewProc("TranslateMessage")
	bDispatchMessageW        = bUser32.NewProc("DispatchMessageW")
	bPostMessageW            = bUser32.NewProc("PostMessageW")
	bPostThreadMessageW      = bUser32.NewProc("PostThreadMessageW")
	bCreateSolidBrush        = bGdi32.NewProc("CreateSolidBrush")
	bDeleteObject            = bGdi32.NewProc("DeleteObject")
	bGetModuleHandleW        = bKernel32.NewProc("GetModuleHandleW")
	bGetCurrentThreadID      = bKernel32.NewProc("GetCurrentThreadId")
)

const (
	bWMPaint      = 0x000F
	bWMEraseBkgnd = 0x0014
	bWMDestroy    = 0x0002
	bWMQuit       = 0x0012
	bWMAppUpdate  = 0x8000 + 11
	bWMAppHide    = 0x8000 + 12
	bWMAppClose   = 0x8000 + 13

	bWSPopup          = 0x80000000
	bWSExTopmost      = 0x00000008
	bWSExTransparent  = 0x00000020
	bWSExToolWindow   = 0x00000080
	bWSExLayered      = 0x00080000
	bWSExNoActivate   = 0x08000000
	bLWAAlpha         = 0x00000002
	bSWHid            = 0
	bSWShowNA         = 8
	bSWPNoActivate    = 0x0010
	bHWNDTopmost      = ^uintptr(0)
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
	hdc         uintptr
	fErase      int32
	rcPaint     struct{ left, top, right, bottom int32 }
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type bMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
}

var (
	borderClassOnce sync.Once
	borderClassErr  error
	borderWndProcCB = syscall.NewCallback(borderWindowProc)
	borderMap       sync.Map // hwnd -> *recordingBorder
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

func borderColorRef(st borderState) uint32 {
	switch st {
	case borderRecording:
		// Bright recording crimson (#EF4444 -> COLORREF 0x004444EF)
		return 0x004444EF
	case borderPaused:
		// Amber (#F59E0B -> COLORREF 0x000B9EF5)
		return 0x000B9EF5
	default:
		// Sky cyan ready outline (#38BDF8 -> COLORREF 0x00F8BD38)
		return 0x00F8BD38
	}
}

type recordingBorder struct {
	headless bool

	mu         sync.Mutex
	rect       core.RectI
	state      borderState
	positioned bool
	hwnds      [4]uintptr
	threadID   uint32
	closed     bool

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

func (b *recordingBorder) Update(rect core.RectI, st borderState) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed || (b.positioned && b.rect == rect && b.state == st) {
		b.mu.Unlock()
		return
	}
	b.rect = rect
	b.state = st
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
	b.Update(rect, borderHidden)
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
	exStyle := uintptr(bWSExTopmost | bWSExToolWindow | bWSExLayered | bWSExNoActivate | bWSExTransparent)

	for i := 0; i < 4; i++ {
		hwnd, _, _ := bCreateWindowExW.Call(
			exStyle,
			uintptr(unsafe.Pointer(clsName)),
			uintptr(unsafe.Pointer(title)),
			bWSPopup,
			0, 0, 10, 10,
			0, 0, hInst, 0,
		)
		if hwnd != 0 {
			bSetLayeredWindowAttr.Call(hwnd, 0, 255, bLWAAlpha)
			_ = platform.SetWindowExcludeFromCapture(platform.HWND(hwnd), true)
			b.hwnds[i] = hwnd
			borderMap.Store(hwnd, b)
		}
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

	for i := 0; i < 4; i++ {
		if b.hwnds[i] != 0 {
			borderMap.Delete(b.hwnds[i])
			b.hwnds[i] = 0
		}
	}
}

func (b *recordingBorder) applyLayoutOnThread() {
	b.mu.Lock()
	rect := b.rect
	st := b.state
	hwnds := b.hwnds
	b.mu.Unlock()

	if st == borderHidden || rect.W <= 0 || rect.H <= 0 {
		for _, h := range hwnds {
			if h != 0 {
				bShowWindow.Call(h, bSWHid)
			}
		}
		return
	}

	strips := computeBorderStrips(rect, borderStripThicknessPx)
	for i, s := range strips {
		h := hwnds[i]
		if h == 0 {
			continue
		}
		bSetWindowPos.Call(
			h, bHWNDTopmost,
			uintptr(int32(s.X)), uintptr(int32(s.Y)),
			uintptr(int32(max(1, s.W))), uintptr(int32(max(1, s.H))),
			bSWPNoActivate,
		)
		bShowWindow.Call(h, bSWShowNA)
		bInvalidateRect.Call(h, 0, 1)
	}
}

func borderWindowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	raw, ok := borderMap.Load(hwnd)
	if !ok {
		r, _, _ := bDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}
	b := raw.(*recordingBorder)

	switch msg {
	case bWMAppUpdate:
		b.applyLayoutOnThread()
		return 0
	case bWMAppHide:
		for _, h := range b.hwnds {
			if h != 0 {
				bShowWindow.Call(h, bSWHid)
			}
		}
		return 0
	case bWMAppClose:
		for _, h := range b.hwnds {
			if h != 0 {
				borderMap.Delete(h)
				bDestroyWindow.Call(h)
			}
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
			b.mu.Lock()
			colRef := borderColorRef(b.state)
			b.mu.Unlock()
			brush, _, _ := bCreateSolidBrush.Call(uintptr(colRef))
			if brush != 0 {
				bFillRect.Call(hdc, uintptr(unsafe.Pointer(&ps.rcPaint)), brush)
				bDeleteObject.Call(brush)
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
