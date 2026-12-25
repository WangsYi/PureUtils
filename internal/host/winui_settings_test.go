package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
)

func TestWinUI3SettingsTopSearchBar(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.Start([]string{"--background"})

	// 1. Chinese search across host and plugin sections + click navigation.
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	sv := newSettingsView(a, "general")
	sv.updateSettingsExpanded = false
	sv.hotkeysExpanded = false
	sv.modulesExpanded = false

	tt := ui.NewTester(sv.view, 920, 660)
	tt.SetTitleBar(ui.TitleBar{Height: 44, Right: 138})
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			if _, ok := tt.Find("查找设置"); !ok {
				t.Fatalf("vibrant=%v dark=%v: expected centered search bar '查找设置', texts=%v", vibrant, dark, tt.Texts())
			}
		}
	}

	// Verify boxed bottom-left clipboard status card was removed.
	if tt.HasText("剪贴板监听中") || tt.HasText("Clipboard Active") {
		t.Fatalf("sidebar should no longer show boxed clipboard status card, texts=%v", tt.Texts())
	}

	// Search for "更新" -> navigate to Advanced and auto-expand Software Updates.
	sv.searchQuery = "更新"
	sv.searchDismissed = false
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)
	if !tt.HasText("软件更新") {
		t.Fatalf("expected '软件更新' in search dropdown, texts=%v", tt.Texts())
	}
	if err := tt.Click("软件更新"); err != nil {
		t.Fatalf("click search result 软件更新: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if sv.section != "advanced" {
		t.Fatalf("section = %q, want advanced", sv.section)
	}
	if !sv.updateSettingsExpanded {
		t.Fatal("expected updateSettingsExpanded=true after navigating from search")
	}
	if sv.searchQuery != "" {
		t.Fatalf("expected searchQuery cleared after navigation, got %q", sv.searchQuery)
	}

	// Search for a plugin tab ("剪贴板" / PureClip if compiled) and navigate via Enter.
	if a.compiled.History {
		sv.searchQuery = "PureClip"
		sv.searchDismissed = false
		tt.Advance(500 * time.Millisecond)
		results := sv.filteredSearchEntries()
		if len(results) == 0 {
			t.Fatal("expected search results for PureClip")
		}
		sv.applySearchResult(results[0])
		tt.Advance(500 * time.Millisecond)
		if sv.section != "pureclip" {
			t.Fatalf("section = %q, want pureclip", sv.section)
		}
	}

	// Search for hotkeys -> navigates back to general and auto-expands Global Hotkeys.
	sv.searchQuery = "热键"
	sv.searchDismissed = false
	tt.Advance(500 * time.Millisecond)
	results := sv.filteredSearchEntries()
	if len(results) == 0 {
		t.Fatal("expected search results for 热键")
	}
	sv.applySearchResult(results[0])
	tt.Advance(500 * time.Millisecond)
	if sv.section != "general" || !sv.hotkeysExpanded {
		t.Fatalf("expected general with hotkeysExpanded=true, got section=%q expanded=%v", sv.section, sv.hotkeysExpanded)
	}

	// Escape dismisses and clears active query.
	sv.searchQuery = "模块"
	sv.searchDismissed = false
	tt.Advance(500 * time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Advance(500 * time.Millisecond)
	if sv.searchQuery != "" {
		t.Fatalf("expected Escape to clear searchQuery, got %q", sv.searchQuery)
	}

	// 2. English search: zero Han characters in search dropdown.
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)
	svEN := newSettingsView(a, "general")
	svEN.searchQuery = "update"
	et := ui.NewTester(svEN.view, 920, 660)
	et.SetTitleBar(ui.TitleBar{Height: 44, Right: 138})
	for _, vibrant := range []bool{true, false} {
		et.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			et.SetDark(dark)
			et.Advance(500 * time.Millisecond)
			if !et.HasText("Software Updates") {
				t.Fatalf("vibrant=%v dark=%v: expected 'Software Updates' in EN search dropdown, texts=%v", vibrant, dark, et.Texts())
			}
			checkEnglishHostView(t, et, 920, "")
		}
	}
}

func TestWinUI3SettingsExpanderCollapseAndExpand(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.Start([]string{"--background"})

	sv := newSettingsView(a, "general")
	tt := ui.NewTester(sv.view, 920, 660)
	tt.SetTitleBar(ui.TitleBar{Height: 44, Right: 138})

	// Global Hotkeys expander starts expanded.
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			if !sv.hotkeysExpanded {
				t.Fatal("expected Global Hotkeys expander expanded by default")
			}
			if !tt.HasText("Take Over System Win Hotkeys") {
				t.Fatalf("vibrant=%v dark=%v: expected Global Hotkeys body visible when expanded, texts=%v", vibrant, dark, tt.Texts())
			}
			checkEnglishHostView(t, tt, 920, "")
		}
	}

	// Collapse Global Hotkeys expander by clicking its header.
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)
	if err := tt.Click("Global Hotkeys"); err != nil {
		t.Fatalf("click Global Hotkeys expander header to collapse: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if sv.hotkeysExpanded {
		t.Fatal("expected hotkeysExpanded=false after clicking header")
	}
	if tt.HasText("Take Over System Win Hotkeys") {
		t.Fatal("expected Global Hotkeys body hidden after collapse")
	}

	// Re-expand Global Hotkeys expander.
	if err := tt.Click("Global Hotkeys"); err != nil {
		t.Fatalf("click Global Hotkeys expander header to re-expand: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if !sv.hotkeysExpanded {
		t.Fatal("expected hotkeysExpanded=true after clicking header again")
	}
	if !tt.HasText("Take Over System Win Hotkeys") {
		t.Fatal("expected Global Hotkeys body visible again after re-expand")
	}

	// Switch to Advanced and test Software Updates & Installed Modules expanders.
	if err := tt.Click("Advanced"); err != nil {
		t.Fatalf("click Advanced nav item: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if !sv.updateSettingsExpanded || !tt.HasText("Auto-Check Updates") {
		t.Fatalf("expected Software Updates expander expanded by default, texts=%v", tt.Texts())
	}
	if err := tt.Click("Software Updates"); err != nil {
		t.Fatalf("collapse Software Updates expander: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if sv.updateSettingsExpanded || tt.HasText("Auto-Check Updates") {
		t.Fatal("expected Software Updates body hidden after collapse")
	}
	if err := tt.Click("Software Updates"); err != nil {
		t.Fatalf("re-expand Software Updates expander: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if !sv.updateSettingsExpanded || !tt.HasText("Auto-Check Updates") {
		t.Fatal("expected Software Updates body visible after re-expand")
	}

	// Scroll down to Installed Modules expander and toggle it.
	tt.Scroll(500, 300, 0, 900)
	tt.Advance(500 * time.Millisecond)
	if !sv.modulesExpanded {
		t.Fatal("expected modulesExpanded=true by default")
	}
	if err := tt.Click("Installed Modules"); err != nil {
		t.Fatalf("collapse Installed Modules expander: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if sv.modulesExpanded {
		t.Fatal("expected modulesExpanded=false after clicking header")
	}
	if err := tt.Click("Installed Modules"); err != nil {
		t.Fatalf("re-expand Installed Modules expander: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if !sv.modulesExpanded {
		t.Fatal("expected modulesExpanded=true after clicking header again")
	}
}

func TestWinUI3RenderHostScreenshots(t *testing.T) {
	outDir := t.TempDir()
	// Allow writing directly to a caller-specified directory for QA visual inspection.
	if envDir := strings.TrimSpace(os.Getenv("PUREUTILS_WINUI_SHOT_DIR")); envDir != "" {
		outDir = filepath.Clean(envDir)
	} else {
		t.Skip("set PUREUTILS_WINUI_SHOT_DIR to render WinUI 3 QA screenshots")
	}

	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.Start([]string{"--background"})
	a.paths.Home = `%LOCALAPPDATA%\PureUtils`

	// Seed a realistic available update snapshot so the Advanced tab mirrors Windows 11 Update hero + highlights.
	if a.updater != nil {
		a.updater.mu.Lock()
		a.updater.snap = UpdateSnapshot{
			Status:         UpdateAvailable,
			CurrentVersion: core.AppVersion,
			LastCheck:      time.Date(2026, 12, 25, 18, 3, 0, 0, time.Local),
			Release: &ReleaseInfo{
				TagName:   "v1.17.0",
				AssetName: "PureUtils-1.17.0-setup.exe",
				AssetSize: 18 * 1024 * 1024,
				HTMLURL:   "https://github.com/example/pureutils/releases/tag/v1.17.0",
				Body: "<!-- zh:start -->\n" +
					"- **WinUI 3 原生设置重制**：新增顶部居中设置搜索栏、无边框侧边栏与可折叠设置卡片。\n" +
					"- **无白边质感升级**：统一深浅色 Mica 卡片发丝边框与无边框选中项。\n" +
					"- **看图与贴图缩放优化**：改为居中平滑阻尼缩放。\n" +
					"<!-- zh:end -->",
			},
		}
		a.updater.mu.Unlock()
	}

	// 1. Settings General Dark
	svGen := newSettingsView(a, "general")
	stGen := ui.NewTester(svGen.view, 920, 660)
	stGen.SetTitleBar(ui.TitleBar{Height: 44, Right: 138})
	stGen.SetDark(true)
	stGen.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, stGen.Image(), filepath.Join(outDir, "winui_settings_general_dark.png"))

	// 2. Settings Advanced Dark (mirrors Windows 11 Update hero + expander + More options)
	svAdv := newSettingsView(a, "advanced")
	stAdv := ui.NewTester(svAdv.view, 920, 660)
	stAdv.SetTitleBar(ui.TitleBar{Height: 44, Right: 138})
	stAdv.SetDark(true)
	stAdv.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, stAdv.Image(), filepath.Join(outDir, "winui_settings_advanced_dark.png"))

	// 3. Settings Light
	stLight := ui.NewTester(svGen.view, 920, 660)
	stLight.SetTitleBar(ui.TitleBar{Height: 44, Right: 138})
	stLight.SetDark(false)
	stLight.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, stLight.Image(), filepath.Join(outDir, "winui_settings_light.png"))

	// 4. Launcher Dark
	lv := newLauncherView(a, purekit.MatchContext{
		SelectedFiles: []string{`D:\Releases\PureUtils-v1.17-bundle.zip`},
		Clipboard:     &core.ClipboardContent{ImagePNG: encodeTinyPNG(t)},
	})
	lt := ui.NewTester(lv.view, launcherWidth, launcherHeight)
	lt.SetDark(true)
	lt.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, lt.Image(), filepath.Join(outDir, "winui_launcher_dark.png"))
}
