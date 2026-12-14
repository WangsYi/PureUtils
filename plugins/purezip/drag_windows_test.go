//go:build windows

package purezip

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestEnsureStubPathsMultiItemAndCap(t *testing.T) {
	p, _ := newTestPlugin(t)
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })
	v.path = filepath.Join(t.TempDir(), "sample.zip")

	drag := &zipDragData{
		view: v,
		plan: zipDragPlan{
			archivePath: v.path,
			outRels:     []string{"docs", "alpha/README.md", "beta/README.md", "note:bad?.txt"},
			dirFlags:    []bool{true, false, false, false},
		},
	}
	paths, err := drag.ensureStubPaths()
	if err != nil {
		t.Fatalf("ensureStubPaths: %v", err)
	}
	if len(paths) != 4 {
		t.Fatalf("stub path count = %d (%v), want 4", len(paths), paths)
	}
	if fi, err := os.Stat(paths[0]); err != nil || !fi.IsDir() || filepath.Base(paths[0]) != "docs" {
		t.Fatalf("expected stub[0] directory named docs: fi=%+v err=%v", fi, err)
	}
	for idx, wantSuffix := range []string{
		filepath.Join("alpha", "README.md"),
		filepath.Join("beta", "README.md"),
		"note_bad_.txt",
	} {
		p := paths[idx+1]
		if !strings.HasSuffix(p, wantSuffix) {
			t.Fatalf("stub[%d] = %q, want suffix %q", idx+1, p, wantSuffix)
		}
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			t.Fatalf("expected stub file at %q: err=%v", p, err)
		}
	}

	h := makeDropFilesHGlobal(paths)
	if h == 0 {
		t.Fatal("makeDropFilesHGlobal returned 0 for multi-item stubs")
	}
	roundTrip := parseDropFilesHGlobal(h)
	dragGlobalFree.Call(h)
	if len(roundTrip) != 4 {
		t.Fatalf("CF_HDROP round-trip len = %d (%v), want 4", len(roundTrip), roundTrip)
	}
	for i := range paths {
		if roundTrip[i] != paths[i] {
			t.Fatalf("CF_HDROP path[%d] = %q, want %q", i, roundTrip[i], paths[i])
		}
	}

	stubDir := drag.stubDir
	drag.cleanupStub()
	if _, err := os.Stat(stubDir); !os.IsNotExist(err) {
		t.Fatalf("expected stubDir %q cleaned up, err=%v", stubDir, err)
	}

	// Verify maxDragStubFiles cap prevents runaway temp stub creation.
	manyRels := make([]string, 70)
	manyDirs := make([]bool, 70)
	for i := range manyRels {
		manyRels[i] = fmt.Sprintf("item-%03d.dat", i)
	}
	capped := &zipDragData{
		view: v,
		plan: zipDragPlan{
			archivePath: v.path,
			outRels:     manyRels,
			dirFlags:    manyDirs,
		},
	}
	cappedPaths, err := capped.ensureStubPaths()
	if err != nil {
		t.Fatalf("ensureStubPaths capped: %v", err)
	}
	if len(cappedPaths) != maxDragStubFiles {
		t.Fatalf("capped stub paths len = %d, want %d", len(cappedPaths), maxDragStubFiles)
	}
	capped.cleanupStub()
}
