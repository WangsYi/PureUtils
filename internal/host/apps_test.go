package host

import (
	"context"
	"image"
	"image/color"
	"path/filepath"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
)

func TestAppIndexPrepareDedupeAndFilter(t *testing.T) {
	entries := prepareAppEntries([]AppEntry{
		{Name: "Uninstall Foo.lnk", Path: `C:\Apps\uninstall.lnk`, Source: "startmenu"},
		{Name: "卸载微信.lnk", Path: `C:\Apps\uninst_wx.lnk`, Source: "startmenu"},
		{Name: "ReadMe.url", Path: `C:\Apps\readme.url`, Source: "startmenu"},
		{Name: "Google Chrome.lnk", Path: `C:\Users\Public\Desktop\Google Chrome.lnk`, Source: "desktop"},
		{Name: "Google Chrome.lnk", Path: `C:\ProgramData\Microsoft\Windows\Start Menu\Programs\Google Chrome.lnk`, Source: "startmenu"},
		{Name: "Google Chrome", AUMID: "Google.Chrome!App", IsUWP: true, Source: "uwp"},
		{Name: "微信.lnk", Path: `C:\ProgramData\Microsoft\Windows\Start Menu\Programs\WeChat\微信.lnk`, Source: "startmenu"},
		{Name: "Visual Studio Code.lnk", Path: `C:\Users\Test\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Visual Studio Code\Visual Studio Code.lnk`, Source: "startmenu"},
		{Name: "终端", AUMID: "Microsoft.WindowsTerminal_8wekyb3d8bbwe!App", IsUWP: true, Source: "uwp"},
		{Name: "msedge.exe", Path: `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, Source: "apppaths"},
	})

	if len(entries) != 5 {
		t.Fatalf("prepared %d entries, want 5: %+v", len(entries), entries)
	}
	for _, e := range entries {
		if e.Name == "Google Chrome" && e.Source != "startmenu" {
			t.Fatalf("expected startmenu priority for Google Chrome, got %+v", e)
		}
	}
}

func TestAppIndexSearchPinyinPrefixAndFrecency(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	home := t.TempDir()
	var launched []string
	idx := newAppIndex(home, true, nil, nil, nil)
	idx.launchFn = func(e AppEntry, elevated bool) error {
		mode := "open"
		if elevated {
			mode = "admin"
		}
		launched = append(launched, mode+":"+e.Name)
		return nil
	}
	idx.SetAppsForTest([]AppEntry{
		{Name: "微信.lnk", Path: `C:\Start\微信.lnk`, Source: "startmenu"},
		{Name: "Visual Studio Code.lnk", Path: `C:\Start\Visual Studio Code.lnk`, Source: "startmenu"},
		{Name: "终端", AUMID: "Microsoft.WindowsTerminal_8wekyb3d8bbwe!App", IsUWP: true, Source: "uwp"},
		{Name: "计算器", AUMID: "Microsoft.WindowsCalculator_8wekyb3d8bbwe!App", IsUWP: true, Source: "uwp"},
		{Name: "Alpha Note.lnk", Path: `C:\Start\Alpha Note.lnk`, Source: "startmenu"},
		{Name: "Alpha Pad.lnk", Path: `C:\Start\Alpha Pad.lnk`, Source: "startmenu"},
	})

	// Pinyin initials & full Pinyin.
	if hits := idx.Search("wx", 6); len(hits) == 0 || hits[0].Title != "微信" {
		t.Fatalf("wx search = %+v, want 微信 first", hits)
	}
	if hits := idx.Search("weixin", 6); len(hits) == 0 || hits[0].Title != "微信" {
		t.Fatalf("weixin search = %+v, want 微信 first", hits)
	}
	if hits := idx.Search("zd", 6); len(hits) == 0 || hits[0].Title != "终端" {
		t.Fatalf("zd search = %+v, want 终端 first", hits)
	}

	// ASCII initials & compact match.
	if hits := idx.Search("vsc", 6); len(hits) == 0 || hits[0].Title != "Visual Studio Code" {
		t.Fatalf("vsc search = %+v, want Visual Studio Code first", hits)
	}
	if hits := idx.Search("vscode", 6); len(hits) == 0 || hits[0].Title != "Visual Studio Code" {
		t.Fatalf("vscode search = %+v, want Visual Studio Code first", hits)
	}

	// Bare "app " and "a " list apps with boosted scores.
	appList := idx.Search("app ", 6)
	if len(appList) != 6 || appList[0].Score < 1700 {
		t.Fatalf("bare 'app ' list got %d items score=%+v, want 6 items >=1700", len(appList), appList)
	}
	if aList := idx.Search("a zd", 6); len(aList) == 0 || aList[0].Title != "终端" || aList[0].Score < 1700 {
		t.Fatalf("'a zd' = %+v, want boosted 终端", aList)
	}

	// Frecency promotes Alpha Pad above Alpha Note and persists across reload.
	padHits := idx.Search("alpha pad", 6)
	if len(padHits) == 0 {
		t.Fatal("missing Alpha Pad")
	}
	if err := padHits[0].Run(context.Background()); err != nil {
		t.Fatalf("launch Alpha Pad: %v", err)
	}
	if len(launched) != 1 || launched[0] != "open:Alpha Pad" {
		t.Fatalf("launched = %v, want [open:Alpha Pad]", launched)
	}
	idx2 := newAppIndex(home, true, nil, nil, nil)
	idx2.SetAppsForTest([]AppEntry{
		{Name: "Alpha Note.lnk", Path: `C:\Start\Alpha Note.lnk`, Source: "startmenu"},
		{Name: "Alpha Pad.lnk", Path: `C:\Start\Alpha Pad.lnk`, Source: "startmenu"},
	})
	ranked := idx2.Search("alpha", 6)
	if len(ranked) < 2 || ranked[0].Title != "Alpha Pad" {
		t.Fatalf("expected frecency to persist and rank Alpha Pad first, got %+v", ranked)
	}

	// Desktop app actions include admin + reveal + copy-path; UWP skips admin/reveal.
	var desktopActIDs, uwpActIDs []string
	for _, act := range padHits[0].Actions {
		if !act.Separator {
			desktopActIDs = append(desktopActIDs, act.ID)
		}
		if act.ID == "admin" {
			if err := act.Execute(context.Background()); err != nil {
				t.Fatalf("admin launch failed: %v", err)
			}
		}
	}
	if len(launched) != 2 || launched[1] != "admin:Alpha Pad" {
		t.Fatalf("admin launched = %v, want [open:Alpha Pad, admin:Alpha Pad]", launched)
	}
	for _, want := range []string{"open", "admin", "reveal", "copy-path"} {
		found := false
		for _, id := range desktopActIDs {
			if id == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("desktop app missing action %q: %v", want, desktopActIDs)
		}
	}

	uwpHits := idx.Search("终端", 6)
	for _, act := range uwpHits[0].Actions {
		if !act.Separator {
			uwpActIDs = append(uwpActIDs, act.ID)
		}
	}
	for _, id := range uwpActIDs {
		if id == "admin" || id == "reveal" {
			t.Fatalf("UWP app should not offer %q action: %v", id, uwpActIDs)
		}
	}
	if len(uwpActIDs) != 2 {
		t.Fatalf("unexpected UWP actions: %v", uwpActIDs)
	}
}

func TestLauncherAppsIntegrationAndBitmapIconRendering(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	paths := core.Paths{Home: t.TempDir()}
	app, err := NewApp(Options{
		Paths:    paths,
		Config:   config.Load(filepath.Join(paths.Home, "settings.json")),
		Headless: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Shutdown()

	var launched string
	app.apps.launchFn = func(e AppEntry, elevated bool) error {
		if elevated {
			launched = "admin:" + e.Name
		} else {
			launched = "open:" + e.Name
		}
		return nil
	}
	app.apps.SetAppsForTest([]AppEntry{
		{Name: "微信.lnk", Path: `C:\Start\微信.lnk`, Source: "startmenu"},
		{Name: "终端", AUMID: "Microsoft.WindowsTerminal_8wekyb3d8bbwe!App", IsUWP: true, Source: "uwp"},
	})

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	items := app.QueryLauncher(purekit.MatchContext{Query: "wx"})
	if len(items) == 0 || items[0].PluginID != "apps" || items[0].Title != "微信" {
		t.Fatalf("QueryLauncher(wx) = %+v, want apps/微信 first", items)
	}
	if err := items[0].Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if launched != "open:微信" {
		t.Fatalf("launched = %q, want open:微信", launched)
	}

	// Render a launcher row carrying a real ui.Bitmap icon across Dark/Light Mica & fallback.
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 59, G: 130, B: 246, A: 255})
		}
	}
	bmp := ui.NewBitmap(img)

	for _, lang := range []struct {
		pref      string
		lang      i18n.Lang
		forbidHan bool
	}{
		{i18n.PrefZH, i18n.LangZH, false},
		{i18n.PrefEN, i18n.LangEN, true},
	} {
		i18n.SetPreference(lang.pref)
		i18n.Set(lang.lang)
		lv := &launcherView{
			needFocus: true,
			query:     "app ",
			selected:  0,
			items:     app.apps.Search("app ", 6),
		}
		lv.items[0].IconBitmap = bmp
		tt := ui.NewTester(lv.view, launcherWidth, launcherHeight)
		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Advance(500 * time.Millisecond)
				tt.Frame()
				if !tt.HasText("微信") || !tt.HasText("终端") {
					t.Fatalf("lang=%v vibrant=%v dark=%v missing app entries: %v", lang.lang, vibrant, dark, tt.Texts())
				}
				if lang.forbidHan {
					for _, txt := range tt.Texts() {
						if txt == "微信" || txt == "终端" {
							continue
						}
						for _, r := range txt {
							if unicode.Is(unicode.Han, r) {
								t.Fatalf("EN launcher UI leaked Han text %q (vibrant=%v dark=%v)", txt, vibrant, dark)
							}
						}
					}
				}
			}
		}
	}
}
