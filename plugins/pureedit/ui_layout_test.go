package pureedit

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

func checkEditLayout(t *testing.T, tt *ui.Tester, winW float32, shotName string, forbidHan bool) {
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

func sampleMarkdownDoc() string {
	return "# PureEdit Guide\n\nWrite **fast**, clean *Markdown* with `zero WebView` overhead.\n\n- [x] 32+ language syntax highlighting\n- [x] Split & Typora-style Focus mode\n- [ ] Replace Notepad++\n\n```go\npackage main\n\nfunc main() {\n    println(\"Hello PureEdit\")\n}\n```\n"
}

func TestEnglishPureEditLayout(t *testing.T) {
	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newStubHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	ew := p.ensureWindow()
	mdTab := ew.openTextTab("README.md", sampleMarkdownDoc(), "Markdown")
	mdTab.mdMode = MDModeSplit

	const winW, winH = 1120, 740
	tt := ui.NewTester(ew.render, winW, winH)

	// Dark Mica (split)
	tt.SetDark(true)
	tt.SetVibrancy(true)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_en_split_dark_mica", true)

	// Light Mica (split)
	tt.SetDark(false)
	tt.SetVibrancy(true)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_en_split_light_mica", true)

	// Fallback non-vibrant Dark
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_en_split_dark_solid", true)

	// Typora-style Focus mode (Light Mica)
	ew.setMarkdownMode(mdTab, MDModeFocus)
	tt.SetDark(false)
	tt.SetVibrancy(true)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_en_focus_light_mica", true)

	// Source mode + Find in Files drawer (Dark Mica)
	ew.setMarkdownMode(mdTab, MDModeSource)
	ew.searchOpen = true
	ew.searchQuery = "PureEdit"
	ew.runSearch()
	tt.SetDark(true)
	tt.SetVibrancy(true)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_en_search_dark_mica", true)

	// Diff view
	ew.searchOpen = false
	ew.openDiff("clipboard")
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_en_diff_dark_mica", true)
}

func TestChinesePureEditLayout(t *testing.T) {
	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	h := newStubHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	ew := p.ensureWindow()
	mdTab := ew.openTextTab("README.md", "# PureEdit 说明\n\n支持 **源码高亮**、*分栏预览* 和 **类 Typora 专注写作**。\n\n- [x] 会话自动恢复\n- [x] 文本对比\n", "Markdown")
	mdTab.mdMode = MDModeSplit

	const winW, winH = 1120, 740
	tt := ui.NewTester(ew.render, winW, winH)

	tt.SetDark(true)
	tt.SetVibrancy(true)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_zh_split_dark_mica", false)

	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_zh_split_light_solid", false)

	ew.setMarkdownMode(mdTab, MDModeFocus)
	tt.SetDark(true)
	tt.SetVibrancy(true)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, winW, "pureedit_zh_focus_dark_mica", false)
}

func TestPureEditWindowAndSettingsUI(t *testing.T) {
	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newStubHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	tab := p.SettingsTab()
	if tab == nil || tab.ID != PluginID {
		t.Fatalf("unexpected SettingsTab: %+v", tab)
	}
	sv := tab.NewView(h).(*settingsTabView)
	if sv.Dirty() {
		t.Fatal("expected clean settings tab initially")
	}
	sv.draft.TabSize = 2
	sv.draft.DefaultMarkdownMode = "focus"
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after modifying draft")
	}
	if err := sv.Save(); err != nil {
		t.Fatal(err)
	}
	if sv.Dirty() || p.Config().TabSize != 2 || p.Config().DefaultMarkdownMode != "focus" {
		t.Fatalf("Save did not persist: dirty=%v cfg=%+v", sv.Dirty(), p.Config())
	}

	renderSettings := func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		ui.Scroll(c).Fill().Padding(16, 20).Children(func() {
			sv.Render(c, pal)
		})
	}
	tt := ui.NewTester(renderSettings, 760, 680)

	tt.SetDark(true)
	tt.SetVibrancy(true)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, 760, "pureedit_en_settings_dark_mica", true)

	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Advance(500 * time.Millisecond)
	checkEditLayout(t, tt, 760, "pureedit_en_settings_light_solid", true)

	sv.ResetDefaults()
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after ResetDefaults when saved differed")
	}
}
