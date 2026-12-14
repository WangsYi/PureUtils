//go:build windows

package puretune

import (
	"bytes"
	"image"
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
	if os.Getenv("PUREUTILS_GEN_SHOTS") != "1" {
		t.Skip("set PUREUTILS_GEN_SHOTS=1 to regenerate documentation screenshots")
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

	tt := ui.NewTester(func(c *ui.Context) {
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
	}, 920, 640)
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	savePureTuneShowcasePNG(t, tt.Image(), filepath.Join("..", "..", "docs", "screenshots", "tune.png"))
}
