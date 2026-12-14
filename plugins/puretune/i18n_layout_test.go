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
	"unicode"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/puretune/engine"
)

func assertNonBlankFrame(t *testing.T, img *image.RGBA, shotName string) {
	t.Helper()
	if img == nil {
		t.Fatalf("%s: rendered frame image is nil", shotName)
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		t.Fatalf("%s: invalid frame bounds %v", shotName, b)
	}
	first := img.RGBAAt(b.Min.X, b.Min.Y)
	for y := b.Min.Y; y < b.Max.Y; y += 4 {
		for x := b.Min.X; x < b.Max.X; x += 4 {
			if img.RGBAAt(x, y) != first {
				return
			}
		}
	}
	t.Errorf("%s: rendered frame appears completely blank/uniform (%+v)", shotName, first)
}

func checkLayoutBounds(t *testing.T, tt *ui.Tester, winW float32, shotName string, forbidHan bool) {
	t.Helper()
	texts := tt.Texts()
	if len(texts) == 0 {
		t.Errorf("%s: rendered view has no text elements", shotName)
	}
	img := tt.Image()
	assertNonBlankFrame(t, img, shotName)

	for _, txt := range texts {
		if forbidHan {
			for _, r := range txt {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s: unexpected Han text %q in English UI", shotName, txt)
					break
				}
			}
		}
		if rect, ok := tt.Find(txt); ok && rect.W > 0 && rect.H > 0 {
			if rect.X < -2 || rect.X+rect.W > winW+2 {
				t.Errorf("%s: text %q horizontally out of bounds: rect=%+v winW=%.0f", shotName, txt, rect, winW)
			}
			if txt != "Divider" && rect.W > 4 && rect.W < 45 && rect.H > 55 {
				t.Errorf("%s: text %q crushed narrow column: rect=%+v", shotName, txt, rect)
			}
		}
	}

	envVar := "PUREUTILS_ZH_SHOT_DIR"
	if forbidHan {
		envVar = "PUREUTILS_EN_SHOT_DIR"
	}
	if dir := os.Getenv(envVar); dir != "" && shotName != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, shotName+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEnglishPureTuneLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestTuneHost(t)
	p, _ := newTestTunePlugin(t, h)
	// Seed applied state with restart banner visible so main window screenshot exercises full banner + badges.
	rec := p.Manager().PresetDesiredMap(engine.CategoryEdge, engine.PresetRecommended)
	if _, err := p.Manager().ApplySelection(engine.CategoryEdge, rec); err != nil {
		t.Fatal(err)
	}
	p.OpenWindow()
	v := p.view
	v.showRestartHint = true

	for _, sz := range []struct {
		w, h int
		shot string
	}{
		{920, 640, "puretune_main"},
		{860, 620, ""},
		{720, 540, ""},
	} {
		tt := ui.NewTester(v.view, sz.w, sz.h)
		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Advance(500 * time.Millisecond)
				shot := ""
				if !vibrant && dark && sz.shot != "" {
					shot = sz.shot
				}
				checkLayoutBounds(t, tt, float32(sz.w), shot, true)
			}
		}
	}

	sv := p.SettingsTab().NewView(h)
	for _, sz := range []struct {
		w, h int
		shot string
	}{
		{860, 620, "puretune_settings"},
		{720, 540, ""},
	} {
		st := ui.NewTester(func(c *ui.Context) {
			pal := pureui.ApplyTheme(c)
			bg := pal.Bg
			if pal.Vibrant {
				bg = ui.Transparent
			}
			ui.Scroll(c).Fill().Background(bg).Children(func() {
				ui.Column(c).FillWidth().Padding(16).Gap(12).Children(func() {
					sv.Render(c, pal)
				})
			})
		}, sz.w, sz.h)
		for _, vibrant := range []bool{true, false} {
			st.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				st.SetDark(dark)
				st.Advance(500 * time.Millisecond)
				shot := ""
				if !vibrant && dark && sz.shot != "" {
					shot = sz.shot
				}
				checkLayoutBounds(t, st, float32(sz.w), shot, true)
			}
		}
	}
}

func TestChinesePureTuneLayout(t *testing.T) {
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

	tt := ui.NewTester(v.view, 920, 640)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			shot := ""
			if !vibrant && dark {
				shot = "puretune_main_zh"
			}
			checkLayoutBounds(t, tt, 920, shot, false)
		}
	}

	sv := p.SettingsTab().NewView(h)
	st := ui.NewTester(func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		bg := pal.Bg
		if pal.Vibrant {
			bg = ui.Transparent
		}
		ui.Scroll(c).Fill().Background(bg).Children(func() {
			ui.Column(c).FillWidth().Padding(16).Gap(12).Children(func() {
				sv.Render(c, pal)
			})
		})
	}, 860, 620)
	for _, vibrant := range []bool{true, false} {
		st.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			st.SetDark(dark)
			st.Advance(500 * time.Millisecond)
			shot := ""
			if !vibrant && dark {
				shot = "puretune_settings_zh"
			}
			checkLayoutBounds(t, st, 860, shot, false)
		}
	}
}

func TestPureTuneWindowAndSettingsUI(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestTuneHost(t)
	p, _ := newTestTunePlugin(t, h)

	sv := p.SettingsTab().NewView(h)
	renderSettings := func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		ui.Scroll(c).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(16).Gap(12).Children(func() {
				sv.Render(c, pal)
			})
		})
	}
	st := ui.NewTester(renderSettings, 860, 620)
	st.Frame()

	// Toggle apply notification switch and verify Dirty / Save / ResetDefaults.
	if err := st.Click("Toggle: Apply Notification"); err != nil {
		t.Fatalf("toggle notification: %v", err)
	}
	st.Frame()
	if !sv.Dirty() {
		t.Fatal("expected Dirty() == true after toggling ShowApplyNotification")
	}
	if err := sv.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := sv.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if sv.Dirty() || config.LoadPureTune(h.Config(PluginID)).ShowApplyNotification {
		t.Fatal("expected ShowApplyNotification saved as false and Dirty reset")
	}

	// Copy edge://policy button inside settings card.
	if err := st.Click("Copy edge://policy"); err != nil {
		t.Fatalf("click Copy edge://policy: %v", err)
	}
	st.Frame()
	if len(h.clip.texts) == 0 || h.clip.texts[len(h.clip.texts)-1] != "edge://policy" {
		t.Fatalf("expected edge://policy copied, got %v", h.clip.texts)
	}

	// ResetDefaults dirties config and live ZH switch renders cleanly without stale labels.
	sv.ResetDefaults()
	if !sv.Dirty() {
		t.Fatal("expected Dirty() == true after ResetDefaults")
	}

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)
	st.Advance(500 * time.Millisecond)
	if !st.HasText("轻度精简（推荐）") {
		t.Fatalf("expected live ZH preset label rendered, texts=%v", st.Texts())
	}
}
