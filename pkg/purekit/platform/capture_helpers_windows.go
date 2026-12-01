//go:build windows

package platform

import (
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"pureutils/pkg/purekit/core"
)

// CapturableWindow describes a visible top-level window that can be captured or recorded.
type CapturableWindow struct {
	HWND          HWND
	PID           uint32
	Title         string
	ExeName       string
	Bounds        core.RectI
	Fullscreen    bool
	D3DFullscreen bool
}

// SetWindowExcludeFromCapture configures WDA_EXCLUDEFROMCAPTURE so PureUtils overlays
// remain invisible to GDI BitBlt and Windows Graphics Capture.
func SetWindowExcludeFromCapture(h HWND, exclude bool) error {
	if h == 0 {
		return fmt.Errorf("invalid window")
	}
	affinity := uintptr(WDA_NONE)
	if exclude {
		affinity = WDA_EXCLUDEFROMCAPTURE
	}
	r, _, err := procSetWindowDisplayAffinity.Call(uintptr(h), affinity)
	if r == 0 {
		return fmt.Errorf("SetWindowDisplayAffinity: %w", err)
	}
	return nil
}

// SendMouseWheel injects a vertical mouse wheel event at the current cursor position.
func SendMouseWheel(wheelDelta int32) error {
	_ = EnsurePerMonitorV2()
	in := MouseSendInput{
		Type: INPUT_MOUSE,
		Mi: MouseInput{
			MouseData: uint32(wheelDelta),
			DwFlags:   MOUSEEVENTF_WHEEL,
		},
	}
	r, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r == 0 {
		return fmt.Errorf("SendInput mouse wheel: %w", err)
	}
	return nil
}

// SendMouseWheelAt moves the cursor to physical desktop coordinates (physX, physY)
// and sends a single vertical mouse wheel input event (negative delta scrolls down).
func SendMouseWheelAt(physX, physY int, wheelDelta int32) error {
	_ = EnsurePerMonitorV2()
	procSetCursorPos.Call(uintptr(int32(physX)), uintptr(int32(physY)))
	return SendMouseWheel(wheelDelta)
}

// IsKeyDown reports whether the physical virtual key vk is currently pressed.
func IsKeyDown(vk int) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return uint16(r)&0x8000 != 0
}

// FocusWindowAt resolves the root window beneath (physX, physY) and focuses it.
func FocusWindowAt(physX, physY int) HWND {
	_ = EnsurePerMonitorV2()
	packed := uintptr(uint32(int32(physX))) | uintptr(uint32(int32(physY)))<<32
	h, _, _ := procWindowFromPoint.Call(packed)
	if h == 0 {
		return 0
	}
	root, _, _ := procGetAncestor.Call(h, GA_ROOT)
	if root != 0 {
		h = root
	}
	_ = FocusWindow(HWND(h))
	return HWND(h)
}

// ListCapturableWindows enumerates visible non-cloaked top-level windows with titles and bounds.
func ListCapturableWindows() []CapturableWindow {
	_ = EnsurePerMonitorV2()
	var out []CapturableWindow
	windowEnumMu.Lock()
	windowEnumSink = func(hwnd uintptr) uintptr {
		cw, ok := inspectTopLevelWindow(hwnd, 0, false)
		if ok {
			out = append(out, cw)
		}
		return 1
	}
	procEnumWindows.Call(windowEnumCallback, 0)
	windowEnumSink = nil
	windowEnumMu.Unlock()
	return out
}

// ProbeForegroundWindow inspects the current foreground window and fullscreen D3D state.
func ProbeForegroundWindow() (CapturableWindow, bool) {
	_ = EnsurePerMonitorV2()
	hwnd := ForegroundWindow()
	if hwnd == 0 {
		return CapturableWindow{}, false
	}
	var state uint32
	hr, _, _ := procSHQueryUserNotificationState.Call(uintptr(unsafe.Pointer(&state)))
	d3dFS := hr == 0 && state == QUNS_RUNNING_D3D_FULL_SCREEN
	return inspectTopLevelWindow(uintptr(hwnd), 0, d3dFS)
}

// WindowBounds returns the current visible physical bounds of h if visible and non-minimized.
func WindowBounds(h HWND) (core.RectI, bool) {
	if h == 0 {
		return core.RectI{}, false
	}
	_ = EnsurePerMonitorV2()
	if v, _, _ := procIsWindowVisible.Call(uintptr(h)); v == 0 {
		return core.RectI{}, false
	}
	if v, _, _ := procIsIconic.Call(uintptr(h)); v != 0 {
		return core.RectI{}, false
	}
	return windowVisibleRect(uintptr(h))
}

func inspectTopLevelWindow(hwnd uintptr, minSize int, forceD3DFS bool) (CapturableWindow, bool) {
	if v, _, _ := procIsWindowVisible.Call(hwnd); v == 0 {
		return CapturableWindow{}, false
	}
	if v, _, _ := procIsIconic.Call(hwnd); v != 0 {
		return CapturableWindow{}, false
	}
	if isCloakedWindow(hwnd) {
		return CapturableWindow{}, false
	}
	ex, _, _ := procGetWindowLongW.Call(hwnd, GWL_EXSTYLE)
	if ex&WS_EX_TOOLWINDOW != 0 {
		return CapturableWindow{}, false
	}
	if ex&(WS_EX_LAYERED|WS_EX_TRANSPARENT) == (WS_EX_LAYERED | WS_EX_TRANSPARENT) {
		return CapturableWindow{}, false
	}
	class := make([]uint16, 128)
	procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
	if isIgnoredWindowClass(UTF16ToString(class)) {
		return CapturableWindow{}, false
	}
	title := windowTitle(hwnd)
	if title == "" {
		return CapturableWindow{}, false
	}
	bounds, ok := windowVisibleRect(hwnd)
	if !ok {
		return CapturableWindow{}, false
	}
	if minSize <= 0 {
		minSize = 64
	}
	if bounds.W < minSize || bounds.H < minSize {
		return CapturableWindow{}, false
	}
	var pid uint32
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	exe := processExeNameByPID(pid)
	fs := forceD3DFS
	if !fs {
		if mon, err := MonitorForRect(bounds); err == nil && !mon.Bounds.Empty() {
			fs = bounds.X <= mon.Bounds.X+2 &&
				bounds.Y <= mon.Bounds.Y+2 &&
				bounds.X+bounds.W >= mon.Bounds.X+mon.Bounds.W-2 &&
				bounds.Y+bounds.H >= mon.Bounds.Y+mon.Bounds.H-2
		}
	}
	return CapturableWindow{
		HWND:          HWND(hwnd),
		PID:           pid,
		Title:         title,
		ExeName:       exe,
		Bounds:        bounds,
		Fullscreen:    fs,
		D3DFullscreen: forceD3DFS,
	}, true
}

func windowTitle(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, int(n)+2)
	got, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if got == 0 {
		return ""
	}
	return strings.TrimSpace(UTF16ToString(buf[:got]))
}

func processExeNameByPID(pid uint32) string {
	if pid == 0 {
		return ""
	}
	handle, _, _ := procOpenProcess.Call(PROCESS_QUERY_LIMITED_INFORMATION, 0, uintptr(pid))
	if handle == 0 {
		return ""
	}
	defer procCloseHandle.Call(handle)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := procQueryFullProcessImageNameW.Call(handle, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 || size == 0 {
		return ""
	}
	name := filepath.Base(UTF16ToString(buf[:size]))
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}
