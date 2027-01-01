//go:build windows

package platform

import (
	"sync"
	"syscall"
	"unsafe"
)

const (
	wmNCCalcSize = 0x0083
	wmNCHitTest  = 0x0084
	wmNCDestroy  = 0x0082

	gwlStyle     = ^uintptr(15) // GWL_STYLE (-16)
	wsThickFrame = 0x00040000

	htTransparent = ^uintptr(0) // HTTRANSPARENT (-1)
	htLeft        = 10
	htRight       = 11
	htTop         = 12
	htTopLeft     = 13
	htTopRight    = 14
	htBottom      = 15
	htBottomLeft  = 16
	htBottomRight = 17

	win10HiddenTitleBarSubclassID = uintptr(0x50555731) // "PUW1"
	win10SurfaceHitTestSubclassID = uintptr(0x50555732) // "PUW2"
)

var (
	ntdll    = syscall.NewLazyDLL("ntdll.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")

	procRtlGetVersion        = ntdll.NewProc("RtlGetVersion")
	procSetWindowSubclass    = comctl32.NewProc("SetWindowSubclass")
	procDefSubclassProc      = comctl32.NewProc("DefSubclassProc")
	procRemoveWindowSubclass = comctl32.NewProc("RemoveWindowSubclass")
	procFindWindowExW        = user32.NewProc("FindWindowExW")
	procGetDpiForWindow      = user32.NewProc("GetDpiForWindow")

	win10FrameFixMu           sync.Mutex
	win10FrameFixHWNDs        = map[HWND]struct{}{}
	win10FrameFixCBOnce       sync.Once
	win10FrameFixCallback     uintptr
	win10SurfaceHitCBOnce     sync.Once
	win10SurfaceHitCallback   uintptr
)

type rtlOSVersionInfoW struct {
	Size       uint32
	Major      uint32
	Minor      uint32
	Build      uint32
	PlatformID uint32
	CSDVersion [128]uint16
}

var windowsBuildOnce = sync.OnceValue(func() uint32 {
	if err := procRtlGetVersion.Find(); err != nil {
		return ^uint32(0)
	}
	var v rtlOSVersionInfoW
	v.Size = uint32(unsafe.Sizeof(v))
	if r, _, _ := procRtlGetVersion.Call(uintptr(unsafe.Pointer(&v))); r != 0 {
		return ^uint32(0)
	}
	switch {
	case v.Major > 10:
		return ^uint32(0)
	case v.Major < 10:
		return 0
	default:
		return v.Build
	}
})

func isWindows10OrEarlierVersion(major, build uint32) bool {
	return major < 10 || (major == 10 && build < 22000)
}

// WindowsBuildNumber returns the OS build number via RtlGetVersion (0 below
// Windows 10, max uint32 above Windows 10).
func WindowsBuildNumber() uint32 {
	return windowsBuildOnce()
}

// IsWindows10OrEarlier reports whether the host runs Windows 10 or earlier
// (build < 22000).
func IsWindows10OrEarlier() bool {
	return WindowsBuildNumber() < 22000
}

// shouldExpandWin10HiddenTitleBarToFullRect reports whether a Windows 10
// TitleBarHidden window should use its entire window rect as its client area
// (zero non-client border) to prevent DWM from drawing a 1px accent/white
// focus border on the left, right, and bottom edges.
func shouldExpandWin10HiddenTitleBarToFullRect(zoomed bool, style uint32) bool {
	return !zoomed && (style&wsThickFrame != 0)
}

func win10ResizeBorderPx(dpi int32) (border, corner int32) {
	if dpi <= 0 {
		dpi = 96
	}
	border = max(6, (6*dpi+48)/96)
	corner = max(border, (12*dpi+48)/96)
	return border, corner
}

func decodeScreenPointLParam(lp uintptr) Point {
	return Point{
		X: int32(int16(lp & 0xFFFF)),
		Y: int32(int16((lp >> 16) & 0xFFFF)),
	}
}

// win10ResizeHitTest maps screen point pt inside window rect wr to a Win32
// HT* edge/corner resize code, or 0 if pt lies inside the client interior or
// outside wr. When includeTop is false, top edge and top corners return 0 so
// MyGoCaption's topEdge window and caption buttons remain untouched.
func win10ResizeHitTest(pt Point, wr Rect, border, corner int32, includeTop bool) uintptr {
	if border <= 0 || wr.Right <= wr.Left || wr.Bottom <= wr.Top {
		return 0
	}
	if pt.X < wr.Left || pt.X >= wr.Right || pt.Y < wr.Top || pt.Y >= wr.Bottom {
		return 0
	}
	onLeft := pt.X < wr.Left+border
	onRight := pt.X >= wr.Right-border
	onBottom := pt.Y >= wr.Bottom-border
	onTop := includeTop && pt.Y < wr.Top+border

	if !includeTop && pt.Y < wr.Top+border {
		return 0
	}

	if (onBottom && pt.X < wr.Left+corner) || (onLeft && pt.Y >= wr.Bottom-corner) {
		return htBottomLeft
	}
	if (onBottom && pt.X >= wr.Right-corner) || (onRight && pt.Y >= wr.Bottom-corner) {
		return htBottomRight
	}
	if includeTop {
		if (onTop && pt.X < wr.Left+corner) || (onLeft && pt.Y < wr.Top+corner) {
			return htTopLeft
		}
		if (onTop && pt.X >= wr.Right-corner) || (onRight && pt.Y < wr.Top+corner) {
			return htTopRight
		}
	}
	switch {
	case onLeft:
		return htLeft
	case onRight:
		return htRight
	case onBottom:
		return htBottom
	case onTop:
		return htTop
	default:
		return 0
	}
}

func win10WindowDPI(hwnd uintptr) int32 {
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d > 0 {
			return int32(d)
		}
	}
	return 96
}

// ApplyWin10HiddenTitleBarFrameFix eliminates Windows 10's 1px active
// left/right/bottom focus border on TitleBarHidden windows by expanding the
// client area to the full window rect while preserving native 8-way edge
// resizing via WM_NCHITTEST (parent + MyGoSurface pass-through).
// It is a complete no-op on Windows 11 (build >= 22000).
func ApplyWin10HiddenTitleBarFrameFix(hwnd HWND) bool {
	if hwnd == 0 || !IsWindows10OrEarlier() {
		return false
	}
	return installWin10HiddenTitleBarFrameSubclass(hwnd)
}

func getWin10FrameFixCallback() uintptr {
	win10FrameFixCBOnce.Do(func() {
		win10FrameFixCallback = syscall.NewCallback(win10HiddenTitleBarSubclassProc)
	})
	return win10FrameFixCallback
}

func getWin10SurfaceHitCallback() uintptr {
	win10SurfaceHitCBOnce.Do(func() {
		win10SurfaceHitCallback = syscall.NewCallback(win10SurfaceHitTestSubclassProc)
	})
	return win10SurfaceHitCallback
}

func installWin10SurfaceHitTestSubclass(parentHWND HWND) {
	if procFindWindowExW.Find() != nil {
		return
	}
	cls := Utf16Ptr("MyGoSurface")
	if cls == nil {
		return
	}
	child, _, _ := procFindWindowExW.Call(uintptr(parentHWND), 0, uintptr(unsafe.Pointer(cls)), 0)
	if child == 0 {
		return
	}
	procSetWindowSubclass.Call(child, getWin10SurfaceHitCallback(), win10SurfaceHitTestSubclassID, uintptr(parentHWND))
}

func installWin10HiddenTitleBarFrameSubclass(hwnd HWND) bool {
	if hwnd == 0 {
		return false
	}
	if procSetWindowSubclass.Find() != nil || procDefSubclassProc.Find() != nil || procRemoveWindowSubclass.Find() != nil {
		return false
	}
	win10FrameFixMu.Lock()
	if _, exists := win10FrameFixHWNDs[hwnd]; exists {
		win10FrameFixMu.Unlock()
		return true
	}
	win10FrameFixMu.Unlock()

	r, _, _ := procSetWindowSubclass.Call(uintptr(hwnd), getWin10FrameFixCallback(), win10HiddenTitleBarSubclassID, 0)
	if r == 0 {
		return false
	}

	win10FrameFixMu.Lock()
	win10FrameFixHWNDs[hwnd] = struct{}{}
	win10FrameFixMu.Unlock()

	installWin10SurfaceHitTestSubclass(hwnd)

	procSetWindowPos.Call(
		uintptr(hwnd), 0, 0, 0, 0, 0,
		SWP_FRAMECHANGED|SWP_NOMOVE|SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE,
	)
	return true
}

func win10HiddenTitleBarSubclassProc(hwnd, msg, wParam, lParam, idSubclass, _ uintptr) uintptr {
	switch msg {
	case wmNCCalcSize:
		if wParam != 0 && lParam != 0 {
			zoomed, _, _ := procIsZoomed.Call(hwnd)
			style, _, _ := procGetWindowLongW.Call(hwnd, gwlStyle)
			if shouldExpandWin10HiddenTitleBarToFullRect(zoomed != 0, uint32(style)) {
				return 0
			}
		}
	case wmNCHitTest:
		zoomed, _, _ := procIsZoomed.Call(hwnd)
		style, _, _ := procGetWindowLongW.Call(hwnd, gwlStyle)
		if shouldExpandWin10HiddenTitleBarToFullRect(zoomed != 0, uint32(style)) {
			var wr Rect
			if r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); r != 0 {
				border, corner := win10ResizeBorderPx(win10WindowDPI(hwnd))
				if ht := win10ResizeHitTest(decodeScreenPointLParam(lParam), wr, border, corner, true); ht != 0 {
					return ht
				}
			}
		}
	case wmNCDestroy:
		win10FrameFixMu.Lock()
		delete(win10FrameFixHWNDs, HWND(hwnd))
		win10FrameFixMu.Unlock()
		procRemoveWindowSubclass.Call(hwnd, getWin10FrameFixCallback(), idSubclass)
	}
	ret, _, _ := procDefSubclassProc.Call(hwnd, msg, wParam, lParam)
	return ret
}

func win10SurfaceHitTestSubclassProc(hwnd, msg, wParam, lParam, idSubclass, refData uintptr) uintptr {
	switch msg {
	case wmNCHitTest:
		parent := refData
		if parent != 0 {
			zoomed, _, _ := procIsZoomed.Call(parent)
			style, _, _ := procGetWindowLongW.Call(parent, gwlStyle)
			if shouldExpandWin10HiddenTitleBarToFullRect(zoomed != 0, uint32(style)) {
				var wr Rect
				if r, _, _ := procGetWindowRect.Call(parent, uintptr(unsafe.Pointer(&wr))); r != 0 {
					border, corner := win10ResizeBorderPx(win10WindowDPI(parent))
					if ht := win10ResizeHitTest(decodeScreenPointLParam(lParam), wr, border, corner, false); ht != 0 {
						return htTransparent
					}
				}
			}
		}
	case wmNCDestroy:
		procRemoveWindowSubclass.Call(hwnd, getWin10SurfaceHitCallback(), idSubclass)
	}
	ret, _, _ := procDefSubclassProc.Call(hwnd, msg, wParam, lParam)
	return ret
}
