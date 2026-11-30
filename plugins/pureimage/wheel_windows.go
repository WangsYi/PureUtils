//go:build windows

package pureimage

import (
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
)

const (
	wmMouseWheel   = 0x020A
	wmPointerWheel = 0x024E
	vkControl      = 0x11
)

var gwlWndProc = ^uintptr(3)

var (
	procSetWindowLongPtr = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProc   = user32.NewProc("CallWindowProcW")
	procGetKeyState      = user32.NewProc("GetKeyState")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procScreenToClient   = user32.NewProc("ScreenToClient")
	procGetDpiForWindow  = user32.NewProc("GetDpiForWindow")
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procSetWindowsHookEx = user32.NewProc("SetWindowsHookExW")
	procCallNextHookEx   = user32.NewProc("CallNextHookEx")
	procUnhookWindowsEx  = user32.NewProc("UnhookWindowsHookEx")
)

var (
	activeWheel       atomic.Pointer[wheelHook]
	wheelCallbackOnce sync.Once
	wheelWndProcCB    uintptr
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type winPoint struct {
	X int32
	Y int32
}

func initWheelCallbacks() {
	wheelCallbackOnce.Do(func() {
		wheelWndProcCB = syscall.NewCallback(func(hwnd, msg, wparam, lparam uintptr) uintptr {
			h := activeWheel.Load()
			if h == nil {
				return 0
			}
			oldProc := h.oldProc.Load()
			if (msg == wmMouseWheel || msg == wmPointerWheel) && !h.closed.Load() {
				delta := int16(uint16(wparam >> 16))
				if delta != 0 && h.onWheel != nil {
					state, _, _ := procGetKeyState.Call(vkControl)
					ctrl := uint16(state)&0x8000 != 0
					onWheel := h.onWheel
					mygo.RunOnMain(func() { onWheel(int(delta), ctrl) })
				}
				return 0
			}
			if oldProc == 0 {
				return 0
			}
			ret, _, _ := procCallWindowProc.Call(oldProc, hwnd, msg, wparam, lparam)
			return ret
		})
	})
}

type wheelHook struct {
	mu      sync.Mutex
	hwnd    atomic.Uintptr
	oldProc atomic.Uintptr
	onWheel func(delta int, ctrl bool)
	logf    func(string, ...any)
	closed  atomic.Bool
}

func (h *wheelHook) Install(hwnd uintptr, onWheel func(delta int, ctrl bool), logf func(string, ...any)) {
	if hwnd == 0 {
		return
	}
	initWheelCallbacks()
	h.Uninstall()

	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed.Store(false)
	h.onWheel = onWheel
	h.logf = logf
	h.hwnd.Store(hwnd)
	activeWheel.Store(h)

	old, _, err := procSetWindowLongPtr.Call(hwnd, gwlWndProc, wheelWndProcCB)
	if old == 0 && err != nil {
		if logf != nil {
			logf("viewer wheel wndproc hook: %v", err)
		}
	} else {
		h.oldProc.Store(old)
	}
}

func (h *wheelHook) Uninstall() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed.Store(true)
	hwnd := h.hwnd.Swap(0)
	oldProc := h.oldProc.Swap(0)
	if hwnd != 0 && oldProc != 0 {
		_, _, _ = procSetWindowLongPtr.Call(hwnd, gwlWndProc, oldProc)
	}
	if activeWheel.Load() == h {
		activeWheel.Store(nil)
	}
}

func cursorClient(hwnd uintptr) (float32, float32, bool) {
	if hwnd == 0 {
		return 0, 0, false
	}
	var p winPoint
	ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	if ok == 0 {
		return 0, 0, false
	}
	ok, _, _ = procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	if ok == 0 {
		return 0, 0, false
	}
	dpi, _, _ := procGetDpiForWindow.Call(hwnd)
	scale := float32(1)
	if dpi > 0 {
		scale = float32(dpi) / 96
	}
	return float32(p.X) / scale, float32(p.Y) / scale, true
}

func mouseDown() bool {
	state, _, _ := procGetKeyState.Call(0x01)
	return uint16(state)&0x8000 != 0
}
