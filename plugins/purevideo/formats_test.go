//go:build windows

package purevideo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVideoPath(t *testing.T) {
	valid := []string{"demo.mp4", "CLIP.MKV", "movie.MOV", "stream.flv", "legacy.rmvb", `D:\a\b\clip.webm`}
	for _, p := range valid {
		if !IsVideoPath(p) {
			t.Errorf("IsVideoPath(%q) = false, want true", p)
		}
	}
	invalid := []string{"photo.png", "archive.zip", "notes.txt", "", ".mp4dir"}
	for _, p := range invalid {
		if IsVideoPath(p) && p != ".mp4dir" {
			t.Errorf("IsVideoPath(%q) = true, want false", p)
		}
	}
	if IsVideoPath(".mp4dir") {
		t.Error("expected .mp4dir not treated as video")
	}
}

func TestScanVideoDirSorting(t *testing.T) {
	dir := t.TempDir()
	files := []string{"ep10.mp4", "ep2.mkv", "ep1.mov", "readme.txt"}
	for i, name := range files {
		p := filepath.Join(dir, name)
		data := make([]byte, (i+1)*10)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		ts := time.Date(2026, 1, 1, 0, i, 0, 0, time.UTC)
		_ = os.Chtimes(p, ts, ts)
	}

	byName := ScanVideoDir(dir, "name", false)
	if len(byName) != 3 {
		t.Fatalf("ScanVideoDir len = %d, want 3: %v", len(byName), byName)
	}
	if filepath.Base(byName[0]) != "ep1.mov" || filepath.Base(byName[1]) != "ep2.mkv" || filepath.Base(byName[2]) != "ep10.mp4" {
		t.Fatalf("unexpected natural sort order: %v", byName)
	}

	bySizeDesc := ScanVideoDir(dir, "size", true)
	if filepath.Base(bySizeDesc[0]) != "ep1.mov" {
		t.Fatalf("expected largest video first on size desc: %v", bySizeDesc)
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, "00:00"},
		{65 * time.Second, "01:05"},
		{3661 * time.Second, "1:01:01"},
	}
	for _, tc := range cases {
		if got := FormatDuration(tc.d); got != tc.want {
			t.Errorf("FormatDuration(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestMPVOptionsForGPU(t *testing.T) {
	hw := map[string]string{}
	for _, kv := range mpvOptionsForGPU(1234, true) {
		hw[kv[0]] = kv[1]
	}
	if hw["hwdec"] != "d3d11va,dxva2,auto-safe" || hw["wid"] != "1234" ||
		hw["vo"] != "gpu,direct3d" || hw["profile"] != "fast" ||
		hw["scale"] != "bilinear" || hw["dscale"] != "bilinear" || hw["cscale"] != "bilinear" ||
		hw["dither-depth"] != "no" || hw["deband"] != "no" ||
		hw["correct-downscaling"] != "no" || hw["fbo-format"] != "rgba8" ||
		hw["demuxer-max-bytes"] != "32MiB" || hw["demuxer-max-back-bytes"] != "16MiB" || hw["demuxer-donate-buffer"] != "no" {
		t.Fatalf("hwGPU=true options unexpected: %+v", hw)
	}

	sw := map[string]string{}
	for _, kv := range mpvOptionsForGPU(5678, false) {
		sw[kv[0]] = kv[1]
	}
	if sw["hwdec"] != "no" || sw["vo"] != "gpu,direct3d" || sw["profile"] != "fast" ||
		sw["scale"] != "bilinear" || sw["dither-depth"] != "no" || sw["deband"] != "no" ||
		sw["correct-downscaling"] != "no" || sw["fbo-format"] != "rgba8" ||
		sw["demuxer-max-bytes"] != "32MiB" || sw["demuxer-max-back-bytes"] != "16MiB" || sw["demuxer-donate-buffer"] != "no" {
		t.Fatalf("hwGPU=false options unexpected: %+v", sw)
	}
}

func TestShouldRepaintPlaybackTick(t *testing.T) {
	repaint, sec, barPx := shouldRepaintPlaybackTick(1100*time.Millisecond, 100*time.Second, 200, 1920, false, -1, -1, 0, 0, false)
	if !repaint || sec != 1 {
		t.Fatalf("initial tick should repaint: repaint=%v sec=%d", repaint, sec)
	}
	// Same second and <2px change on 200px bar for 100s duration (1s=2px -> 0.5px stays in same 2px bucket)
	repaint2, _, _ := shouldRepaintPlaybackTick(1300*time.Millisecond, 100*time.Second, 200, 1920, false, sec, barPx, 100*time.Second, 1920, false)
	if repaint2 {
		t.Fatal("sub-second sub-2px tick should skip repaint")
	}
	// Crossing second boundary triggers repaint.
	repaint3, sec3, barPx3 := shouldRepaintPlaybackTick(2000*time.Millisecond, 100*time.Second, 200, 1920, false, sec, barPx, 100*time.Second, 1920, false)
	if !repaint3 || sec3 != 2 {
		t.Fatalf("second boundary should repaint: repaint=%v sec=%d barPx=%d", repaint3, sec3, barPx3)
	}
	// Long duration where seconds didn't change? Actually let's test barPx advance and toast expiration.
	repaintToast, _, _ := shouldRepaintPlaybackTick(2000*time.Millisecond, 100*time.Second, 200, 1920, true, sec3, barPx3, 100*time.Second, 1920, false)
	if !repaintToast {
		t.Fatal("toast appearance/expiration should trigger repaint")
	}
	// Short video (2s total over 800px bar): within same second, +500ms moves 200px -> triggers barPx repaint.
	_, s4, b4 := shouldRepaintPlaybackTick(100*time.Millisecond, 2*time.Second, 800, 1920, false, -1, -1, 0, 0, false)
	repaintBar, _, _ := shouldRepaintPlaybackTick(600*time.Millisecond, 2*time.Second, 800, 1920, false, s4, b4, 2*time.Second, 1920, false)
	if !repaintBar {
		t.Fatal("2px+ progress bar advance within same second should trigger repaint")
	}
}
