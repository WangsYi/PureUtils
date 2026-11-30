//go:build windows

package purezip

import (
	"path/filepath"
	"testing"
	"unsafe"
)

func TestMakeDropFilesHGlobalRoundTrip(t *testing.T) {
	want := []string{
		`C:\tmp\hello world.txt`,
		`D:\测试目录\YUH Studio.exe`,
	}
	h := makeDropFilesHGlobal(want)
	if h == 0 {
		t.Fatal("makeDropFilesHGlobal returned 0")
	}
	defer dragGlobalFree.Call(h)

	got := parseDropFilesHGlobal(h)
	if len(got) != len(want) {
		t.Fatalf("got %d paths %v, want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("path[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestDesktopAndUIAResolveSafety(t *testing.T) {
	desk := desktopFolderPath()
	if desk == "" || !filepath.IsAbs(desk) {
		t.Fatalf("unexpected desktopFolderPath: %q", desk)
	}
	pt, ok := currentCursorPoint()
	if !ok {
		pt = winPoint{X: 100, Y: 100}
	}
	// Must safely query UIAutomation and Explorer without panicking or crashing.
	_ = resolveExplorerDropTarget(pt)
	dir, _ := refineDropFolderWithUIA(t.TempDir(), true, pt)
	if dir != "" {
		if _, err := filepath.Abs(dir); err != nil {
			t.Fatalf("invalid refined path: %v", err)
		}
	}
	_ = unsafe.Sizeof(oleFormatEtc{})
}
