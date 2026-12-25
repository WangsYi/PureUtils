//go:build windows

package purefind

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/i18n"
)

func compositePureFindMica(fg *image.RGBA) *image.RGBA {
	b := fg.Bounds()
	out := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		ty := float64(y-b.Min.Y) / float64(max(1, b.Dy()-1))
		for x := b.Min.X; x < b.Max.X; x++ {
			tx := float64(x-b.Min.X) / float64(max(1, b.Dx()-1))
			out.SetRGBA(x, y, color.RGBA{R: uint8(28 + 8*tx), G: uint8(28 + 8*tx + 4*ty), B: uint8(33 + 12*tx + 6*ty), A: 255})
		}
	}
	draw.Draw(out, b, fg, b.Min, draw.Over)
	return out
}

func savePureFindShowcasePNG(t *testing.T, img *image.RGBA, relPath string) {
	t.Helper()
	out := filepath.Clean(relPath)
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGeneratePureFindScreenshots(t *testing.T) {
	genDocs := os.Getenv("PUREUTILS_GEN_SHOTS") == "1"
	winuiDir := os.Getenv("PUREUTILS_WINUI_SHOT_DIR")
	if !genDocs && winuiDir == "" {
		t.Skip("set PUREUTILS_GEN_SHOTS=1 or PUREUTILS_WINUI_SHOT_DIR to generate screenshots")
	}

	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	h := newTestFindHost(t)
	p := newSeededTestPlugin(t, h)
	p.OpenSearch("")
	v := p.view

	if genDocs {
		tt := ui.NewTester(v.view, defaultSearchWinW, defaultSearchWinH)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		savePureFindShowcasePNG(t, tt.Image(), filepath.Join("..", "..", "docs", "screenshots", "find.png"))
	}
	if winuiDir != "" {
		vt := ui.NewTester(v.view, defaultSearchWinW, defaultSearchWinH)
		vt.SetVibrancy(true)
		vt.SetTitleBar(ui.TitleBar{Height: 40, Right: 138})
		vt.SetDark(true)
		vt.Frame()
		vt.Advance(500 * time.Millisecond)
		savePureFindShowcasePNG(t, compositePureFindMica(vt.Image()), filepath.Join(winuiDir, "winui_purefind_dark.png"))
	}
}
