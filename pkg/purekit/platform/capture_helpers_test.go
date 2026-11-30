//go:build windows

package platform

import (
	"testing"
	"unsafe"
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
