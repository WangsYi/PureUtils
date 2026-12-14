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
	p.OpenWindow()
	v := p.view
	v.showRestartHint = true

	tt := ui.NewTester(v.view, defaultTuneWinW, defaultTuneWinH)
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	savePureTuneShowcasePNG(t, tt.Image(), filepath.Join("..", "..", "docs", "screenshots", "tune.png"))
}
