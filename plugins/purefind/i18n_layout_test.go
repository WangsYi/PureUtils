//go:build windows

package purefind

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

func TestEnglishPureFindLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestFindHost(t)
	p := newSeededTestPlugin(t, h)
	p.OpenSearch("shot")
	v := p.view

	for _, sz := range []struct {
		w, h int
		shot string
	}{
		{860, 560, "purefind_search"},
		{720, 500, ""},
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
		{860, 640, "purefind_settings"},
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

func TestChinesePureFindLayout(t *testing.T) {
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

	tt := ui.NewTester(v.view, 860, 560)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			shot := ""
			if !vibrant && dark {
				shot = "purefind_search_zh"
			}
			checkLayoutBounds(t, tt, 860, shot, false)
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
	}, 860, 640)
	for _, vibrant := range []bool{true, false} {
		st.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			st.SetDark(dark)
			st.Advance(500 * time.Millisecond)
			shot := ""
			if !vibrant && dark {
				shot = "purefind_settings_zh"
			}
			checkLayoutBounds(t, st, 860, shot, false)
		}
	}
}

func TestPureFindWindowAndSettingsUI(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestFindHost(t)
	p := newSeededTestPlugin(t, h)
	p.OpenSearch("")
	v := p.view

	tt := ui.NewTester(v.view, 860, 560)
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)

	// Filter by Videos category pill.
	if err := tt.Click("Videos"); err != nil {
		t.Fatalf("click Videos pill: %v", err)
	}
	tt.Frame()
	if len(v.items) != 1 || !tt.HasText("demo_video.mp4") {
		t.Fatalf("expected only demo_video.mp4 under Videos filter, got %+v texts=%v", v.items, tt.Texts())
	}

	// Switch back to All.
	if err := tt.Click("All"); err != nil {
		t.Fatalf("click All pill: %v", err)
	}
	tt.Frame()
	if len(v.items) < 9 {
		t.Fatalf("expected >= 9 items under All, got %d", len(v.items))
	}

	// Settings tab persistence & ResetDefaults.
	sv := p.SettingsTab().NewView(h)
	st := ui.NewTester(func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		ui.Scroll(c).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(16).Gap(12).Children(func() {
				sv.Render(c, pal)
			})
		})
	}, 820, 900)
	st.Frame()

	if err := st.Click("Toggle: Show Hidden Files"); err != nil {
		t.Fatalf("toggle ShowHidden: %v", err)
	}
	st.Frame()
	if !sv.Dirty() {
		t.Fatal("expected Dirty() == true after toggling ShowHidden")
	}
	if err := sv.Save(); err != nil {
		t.Fatalf("sv.Save: %v", err)
	}
	if sv.Dirty() || !config.LoadPureFind(h.Config(PluginID)).ShowHidden {
		t.Fatal("expected ShowHidden saved and Dirty reset")
	}

	sv.ResetDefaults()
	if !sv.Dirty() {
		t.Fatal("expected Dirty() == true after ResetDefaults from modified config")
	}
}
