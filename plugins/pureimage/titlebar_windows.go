//go:build windows

package pureimage

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"

	"pureutils/pkg/purekit/platform"
)

const (
	dwmwaCloak                = 13
	dwmwaUseImmersiveDarkMode = 20
	dwmwaBorderColor          = 34
	dwmwaCaptionColor         = 35
	dwmwaTextColor            = 36
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	gdi32                   = syscall.NewLazyDLL("gdi32.dll")
	shell32                 = syscall.NewLazyDLL("shell32.dll")
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	dwmapi                  = syscall.NewLazyDLL("dwmapi.dll")
	procDwmSetWindowAttr    = dwmapi.NewProc("DwmSetWindowAttribute")
	procGdiFlush            = gdi32.NewProc("GdiFlush")
)

func setWindowCloak(hwnd uintptr, cloak bool) bool {
	if hwnd == 0 {
		return false
	}
	var val int32
	if cloak {
		val = 1
	}
	hr, _, _ := procDwmSetWindowAttr.Call(hwnd, dwmwaCloak, uintptr(unsafe.Pointer(&val)), 4)
	return hr == 0
}

func flushWindowGDI() {
	_, _, _ = procGdiFlush.Call()
}

func focusViewerWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_ = platform.FocusWindow(platform.HWND(hwnd))
}

func applyDarkTitleBar(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	one := int32(1)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&one)), 4)
	black := uint32(0x00111216)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaCaptionColor, uintptr(unsafe.Pointer(&black)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&black)), 4)
	white := uint32(0x00F3F4F6)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaTextColor, uintptr(unsafe.Pointer(&white)), 4)
}

var (
	viewerICOOnce sync.Once
	viewerICOPath string
)

func resolvedViewerICO(iconPNG []byte) string {
	viewerICOOnce.Do(func() {
		viewerICOPath = platform.EnsureICOFromPNG(iconPNG, "image.ico", filepath.Join(os.TempDir(), "pureutils-icons", "image.ico"))
	})
	return viewerICOPath
}

func applyViewerTaskbarIdentity(hwnd uintptr, iconPNG []byte) {
	if hwnd == 0 {
		return
	}
	iconRes := resolvedViewerICO(iconPNG)
	if iconRes != "" {
		iconRes += ",0"
	}
	relaunch := ""
	if exe, err := os.Executable(); err == nil {
		if abs, err := filepath.Abs(exe); err == nil {
			exe = abs
		}
		relaunch = `"` + exe + `" --view`
	}
	_ = platform.SetWindowTaskbarIdentity(platform.HWND(hwnd), "PureUtils.PureImage", "PureImage", relaunch, iconRes)
}
