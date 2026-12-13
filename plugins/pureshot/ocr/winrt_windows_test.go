//go:build windows

package ocr

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

func loadTestSystemFont() (*sfnt.Font, bool) {
	winDir := os.Getenv("WINDIR")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	for _, p := range []string{
		filepath.Join(winDir, "Fonts", "msyh.ttc"),
		filepath.Join(winDir, "Fonts", "segoeui.ttf"),
		filepath.Join(winDir, "Fonts", "arial.ttf"),
	} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if coll, err := sfnt.ParseCollection(data); err == nil && coll.NumFonts() > 0 {
			if fo, err := coll.Font(0); err == nil {
				return fo, true
			}
		}
		if fo, err := sfnt.Parse(data); err == nil {
			return fo, true
		}
	}
	return nil, false
}

func renderTextTestImage(t *testing.T, lines []string) *image.RGBA {
	t.Helper()
	sf, ok := loadTestSystemFont()
	if !ok {
		t.Skip("no Windows system font available for WinRT OCR smoke image")
	}
	face, err := opentype.NewFace(sf, &opentype.FaceOptions{
		Size:    34,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		t.Fatalf("opentype.NewFace: %v", err)
	}
	defer face.Close()

	img := image.NewRGBA(image.Rect(0, 0, 680, 180))
	fillRGBA(img, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	d := font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(color.RGBA{R: 18, G: 18, B: 24, A: 255}),
		Face: face,
	}
	for i, line := range lines {
		d.Dot = fixed.Point26_6{
			X: fixed.I(36),
			Y: fixed.I(62 + i*54),
		}
		d.DrawString(line)
	}
	return img
}

func TestWinRTListLanguagesAndLiveRecognize(t *testing.T) {
	langs, err := ListWindowsLanguages()
	if err != nil {
		t.Fatalf("ListWindowsLanguages: %v", err)
	}
	if len(langs) == 0 {
		t.Skip("no Windows.Media.Ocr language packs installed on host")
	}

	hasZH := false
	for _, l := range langs {
		if strings.HasPrefix(strings.ToLower(l.Tag), "zh") {
			hasZH = true
			break
		}
	}

	linesToDraw := []string{"PUREUTILS 2026", "OCR TEST"}
	if hasZH {
		linesToDraw = append(linesToDraw, "截图文字识别")
	}
	img := renderTextTestImage(t, linesToDraw)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := (WinRTBackend{}).Recognize(ctx, img, Options{EngineMode: EngineWindows})
	if err != nil {
		t.Fatalf("WinRTBackend.Recognize: %v", err)
	}
	t.Logf("WinRT result lang=%q elapsed=%dms lines=%d text=%q", res.Language, res.ElapsedMs, len(res.Lines), res.Text)
	if len(res.Lines) == 0 {
		t.Fatalf("expected non-empty OCR lines, got empty result")
	}
	lower := strings.ToLower(res.Text)
	compact := strings.NewReplacer("-", "", " ", "", "_", "").Replace(lower)
	if !strings.Contains(compact, "pureutils") || !strings.Contains(lower, "2026") || !strings.Contains(lower, "ocr") {
		t.Fatalf("expected English text recognized, got %q", res.Text)
	}
	if hasZH && !strings.Contains(res.Text, "截图文字识别") {
		t.Fatalf("expected Chinese text without extra spaces, got %q", res.Text)
	}
	for _, ln := range res.Lines {
		if ln.Box.W <= 0 || ln.Box.H <= 0 {
			t.Fatalf("expected positive mapped line bounds, got %+v", ln)
		}
	}

	// Verify back-to-back calls succeed repeatedly without triggering CO_E_SERVER_STOPPING.
	for i := 0; i < 3; i++ {
		if _, err := ListWindowsLanguages(); err != nil {
			t.Fatalf("repeat ListWindowsLanguages[%d]: %v", i, err)
		}
		if r2, err := (WinRTBackend{}).Recognize(ctx, img, Options{EngineMode: EngineWindows}); err != nil || len(r2.Lines) == 0 {
			t.Fatalf("repeat Recognize[%d]: res=%+v err=%v", i, r2, err)
		}
	}
}

func TestRetryableWinRTActivationHR(t *testing.T) {
	if !retryableWinRTActivationHR(coEServerStopping) {
		t.Fatalf("expected 0x%08X (CO_E_SERVER_STOPPING) to be retryable", coEServerStopping)
	}
	for _, hr := range []uint32{0, 0x80004005, 0x80070057} {
		if retryableWinRTActivationHR(hr) {
			t.Fatalf("expected 0x%08X not to be retryable", hr)
		}
	}
}
