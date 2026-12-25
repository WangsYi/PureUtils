//go:build windows

package puretune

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
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/puretune/engine"
)

func compositePureTuneMica(fg *image.RGBA, dark bool) *image.RGBA {
	b := fg.Bounds()
	out := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		ty := float64(y-b.Min.Y) / float64(max(1, b.Dy()-1))
		for x := b.Min.X; x < b.Max.X; x++ {
			tx := float64(x-b.Min.X) / float64(max(1, b.Dx()-1))
			if dark {
				out.SetRGBA(x, y, color.RGBA{R: uint8(28 + 8*tx), G: uint8(28 + 8*tx + 4*ty), B: uint8(33 + 12*tx + 6*ty), A: 255})
			} else {
				out.SetRGBA(x, y, color.RGBA{R: 243, G: 244, B: 248, A: 255})
			}
		}
	}
	draw.Draw(out, b, fg, b.Min, draw.Over)
	return out
}

func savePureTuneShowcasePNG(t *testing.T, img *image.RGBA, relPath string) {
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

func TestGeneratePureTuneScreenshots(t *testing.T) {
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

	h := newTestTuneHost(t)
	p, _ := newTestTunePlugin(t, h)
	rec := p.Manager().PresetDesiredMap(engine.CategoryEdge, engine.PresetRecommended)
	if _, err := p.Manager().ApplySelection(engine.CategoryEdge, rec); err != nil {
		t.Fatal(err)
	}
	sv := p.SettingsTab().NewView(h).(*settingsTabView)
	sv.showRestartHint = true

	renderFn := func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		bg := pal.Bg
		if pal.Vibrant {
			bg = ui.Transparent
		}
		ui.Column(c).Fill().Background(bg).Children(func() {
			pureui.WindowTitleBar(
				c, pal,
				pureui.IconSliders, pal.Accent, pal.AccentEnd,
				i18n.S("PureTune · 系统优化", "PureTune · Optimizer"),
				"Edge", 40, nil,
			)
			ui.Divider(c)
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(16, 20).Gap(12).Children(func() {
					sv.Render(c, pal)
				})
			})
		})
	}

	if genDocs {
		tt := ui.NewTester(renderFn, 920, 640)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		savePureTuneShowcasePNG(t, tt.Image(), filepath.Join("..", "..", "docs", "screenshots", "tune.png"))
	}
	if winuiDir != "" {
		vt := ui.NewTester(renderFn, 920, 680)
		vt.SetVibrancy(true)
		vt.SetTitleBar(ui.TitleBar{Height: 40, Right: 138})
		vt.SetDark(true)
		vt.Frame()
		vt.Advance(500 * time.Millisecond)
		savePureTuneShowcasePNG(t, compositePureTuneMica(vt.Image(), true), filepath.Join(winuiDir, "winui_puretune_dark.png"))
	}
}
