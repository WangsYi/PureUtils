//go:build windows

package pureimage

import (
	"sync"
	"unsafe"
)

const (
	vkControl              = 0x11
	spiGetWheelScrollLines = 0x0068
)

var (
	procGetKeyState          = user32.NewProc("GetKeyState")
	procGetCursorPos         = user32.NewProc("GetCursorPos")
	procScreenToClient       = user32.NewProc("ScreenToClient")
	procGetDpiForWindow      = user32.NewProc("GetDpiForWindow")
	procGetWindowRect        = user32.NewProc("GetWindowRect")
	procSystemParametersInfo = user32.NewProc("SystemParametersInfoW")
	procSetWindowsHookEx     = user32.NewProc("SetWindowsHookExW")
	procCallNextHookEx       = user32.NewProc("CallNextHookEx")
	procUnhookWindowsEx      = user32.NewProc("UnhookWindowsHookEx")

	wheelLinesOnce   sync.Once
	wheelLinesCached = 3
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

// wheelNotchDIPs returns the DIP delta MyGo produces for one physical mouse wheel notch.
func wheelNotchDIPs() float32 {
	wheelLinesOnce.Do(func() {
		var n uint32
		if r, _, _ := procSystemParametersInfo.Call(spiGetWheelScrollLines, 0, uintptr(unsafe.Pointer(&n)), 0); r != 0 && n > 0 && n < 100 {
			wheelLinesCached = int(n)
		}
	})
	return float32(wheelLinesCached) * 33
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
