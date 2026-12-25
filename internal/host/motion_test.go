package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

func TestHostFluent2AnimationsAndMicaStates(t *testing.T) {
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
	a.paths.Home = `%LOCALAPPDATA%\PureUtils`

	// 1. Settings: spring nav highlight + animated Save Bar Enter/Exit + hotkey chip recording/error.
	t.Run("settings_motion_and_save_bar", func(t *testing.T) {
		sv := newSettingsView(a, "general")
		tt := ui.NewTester(sv.view, 920, 660)
		tt.SetTitleBar(ui.TitleBar{Height: 40, Right: 138})

		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Advance(500 * time.Millisecond)
				checkEnglishHostView(t, tt, 920, "")

				// Switch section -> spring nav background + accent pill + page crossfade.
				if err := tt.Click("Advanced"); err != nil {
					t.Fatalf("vibrant=%v dark=%v click Advanced: %v", vibrant, dark, err)
				}
				tt.Advance(40 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				if !tt.HasText("Advanced & Updates") {
					t.Fatalf("expected Advanced & Updates heading, got %v", tt.Texts())
				}

				if err := tt.Click("General"); err != nil {
					t.Fatalf("vibrant=%v dark=%v click General: %v", vibrant, dark, err)
				}
				tt.Advance(500 * time.Millisecond)

				// Toggle dirty state -> Save Bar enters cleanly.
				sv.hostDraft.Launcher.Enabled = !sv.hostOrig.Launcher.Enabled
				tt.Frame()
				tt.Advance(500 * time.Millisecond)
				if !tt.HasText("Unsaved changes") || !tt.HasText("Save") {
					t.Fatalf("expected floating save bar visible when dirty, got %v", tt.Texts())
				}
				checkEnglishHostView(t, tt, 920, "")

				// Discard -> Save Bar exits cleanly.
				if err := tt.Click("Discard"); err != nil {
					t.Fatalf("click Discard: %v", err)
				}
				tt.Advance(50 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				if tt.HasText("Unsaved changes") {
					t.Fatalf("expected save bar dismissed after Discard, got %v", tt.Texts())
				}

				// Simulate recording state & invalid Win+L error chip.
				if len(sv.hotkeys) > 0 {
					sv.recordingID = sv.hotkeys[0].spec.ID
					tt.Frame()
					tt.Advance(500 * time.Millisecond)
					if !tt.HasText("Press keys…") {
						t.Fatalf("expected recording chip state, got %v", tt.Texts())
					}
					sv.recordingID = ""
					orig := sv.hotkeys[0].draft
					sv.hotkeys[0].draft = "Win+L"
					tt.Frame()
					tt.Advance(500 * time.Millisecond)
					checkEnglishHostView(t, tt, 920, "")
					sv.hotkeys[0].draft = orig
					tt.Frame()
					tt.Advance(500 * time.Millisecond)
				}
			}
		}
	})

	// 2. Quick Launcher: panel enter, sliding selection bg + accent bar, Alt+Enter popover enter/exit.
	t.Run("launcher_motion_and_popover", func(t *testing.T) {
		lv := &launcherView{
			app:       a,
			playEnter: true,
			needFocus: true,
			selected:  0,
			ctx: purekit.MatchContext{
				SelectedFiles: []string{`D:\Releases\PureUtils-v2.0-x64.zip`},
				Clipboard:     &core.ClipboardContent{ImagePNG: encodeTinyPNG(t)},
			},
			items: []LauncherItem{
				{
					ID:       "purefind.hit:alpha",
					PluginID: "purefind",
					Title:    "PureUtils-v2.0-x64.zip",
					Subtitle: `D:\Releases`,
					Badge:    "Archive",
					Icon:     pureui.IconPackage,
					IsMatch:  true,
					Run:      func(context.Context) error { return nil },
					Actions: []purekit.MatchAction{
						{ID: "open", Label: "Open", Shortcut: "Enter", Icon: pureui.IconExternalLink, Execute: func(context.Context) error { return nil }},
						{Separator: true},
						{ID: "reveal", Label: "Reveal in Explorer", Shortcut: "Ctrl+Enter", Icon: pureui.IconFolder, Execute: func(context.Context) error { return nil }},
						{ID: "copy-path", Label: "Copy Full Path", Shortcut: "Ctrl+Shift+C", Icon: pureui.IconCopy, Execute: func(context.Context) error { return nil }},
					},
				},
				{
					ID:       "host.settings",
					PluginID: "host",
					Title:    "Open PureUtils Settings",
					Subtitle: "Manage appearance and hotkeys",
					Badge:    "PureUtils",
					Shortcut: "Ctrl+,",
					Icon:     pureui.IconSettings,
					Run:      func(context.Context) error { return nil },
				},
				{
					ID:       "host.onboarding",
					PluginID: "host",
					Title:    "Open Setup Guide",
					Subtitle: "Privileges and Explorer setup",
					Badge:    "PureUtils",
					Icon:     pureui.IconCompass,
					Run:      func(context.Context) error { return nil },
				},
			},
		}

		tt := ui.NewTester(lv.view, launcherWidth, launcherHeight)
		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Frame()
				tt.Advance(60 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				checkEnglishHostView(t, tt, launcherWidth, "")

				// Glide selection Down -> Up (exercises launcherSelBg + launcherSelPill Match).
				tt.Key(0, ui.KeyDown)
				tt.Advance(60 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				if lv.selected != 1 {
					t.Fatalf("expected selected=1 after KeyDown, got %d", lv.selected)
				}
				tt.Key(0, ui.KeyUp)
				tt.Advance(500 * time.Millisecond)
				if lv.selected != 0 {
					t.Fatalf("expected selected=0 after KeyUp, got %d", lv.selected)
				}

				// Open Alt+Enter action popover, glide selection, then close (exercises Enter + Exit).
				tt.Key(ui.Alt, ui.KeyEnter)
				tt.Advance(50 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				if !lv.menuOpen || !tt.HasText("Reveal in Explorer") {
					t.Fatalf("expected action menu popover open, menuOpen=%v texts=%v", lv.menuOpen, tt.Texts())
				}
				tt.Key(0, ui.KeyDown)
				tt.Advance(500 * time.Millisecond)
				checkEnglishHostView(t, tt, launcherWidth, "")

				tt.Key(0, ui.KeyEscape)
				tt.Advance(60 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				if lv.menuOpen {
					t.Fatal("expected action menu closed after Esc")
				}
			}
		}
	})

	// 3. Notification Toast: slide-in entrance + dismiss exit transition.
	t.Run("toast_enter_and_exit_motion", func(t *testing.T) {
		item := a.notifs.buildToastItem(purekit.Notification{
			Title:    "Screenshot Saved",
			Body:     "PureShot_20261225.png",
			Kind:     purekit.NotifySuccess,
			Icon:     pureui.IconCrop,
			FilePath: `D:\PureUtils\Shots\PureShot_20261225.png`,
		})
		item.playEnter = true
		tt := ui.NewTester(item.view, item.dipW, item.dipH)
		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Frame()
				tt.Advance(50 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				checkEnglishHostView(t, tt, float32(item.dipW), "")
			}
		}
		// Trigger exit transition and ensure it settles cleanly without panics.
		item.mu.Lock()
		item.dismissing = true
		item.mu.Unlock()
		tt.Frame()
		tt.Advance(80 * time.Millisecond)
		tt.Advance(300 * time.Millisecond)
	})

	// 4. Tray Menu: popup entrance + keyboard selection glide.
	t.Run("tray_menu_enter_and_selection_glide", func(t *testing.T) {
		entries := a.buildTrayEntries()
		dipW, dipH := measureTrayMenuDIPSize(entries)
		view := newTrayMenuView(a, entries, false)
		view.playEnter = true
		tt := ui.NewTester(view.view, dipW, dipH)
		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Frame()
				tt.Advance(50 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				tt.Key(0, ui.KeyDown)
				tt.Advance(60 * time.Millisecond)
				tt.Advance(500 * time.Millisecond)
				tt.Key(0, ui.KeyDown)
				tt.Advance(500 * time.Millisecond)
				checkEnglishHostView(t, tt, float32(dipW), "")
			}
		}
	})
}

func TestRenderHostBrainScreenshots(t *testing.T) {
	outDir := os.Getenv("PUREUTILS_HOST_BRAIN_SHOT_DIR")
	if outDir == "" {
		t.Skip("set PUREUTILS_HOST_BRAIN_SHOT_DIR to render visual QA screenshots")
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

	// Settings (Dark & Light, showing luminous cards, sliding nav pill, and floating Save Bar).
	sv := newSettingsView(a, "general")
	sv.hostDraft.Launcher.Enabled = !sv.hostOrig.Launcher.Enabled // showcase animated floating Save Bar
	st := ui.NewTester(sv.view, 920, 660)
	st.SetTitleBar(ui.TitleBar{Height: 40, Right: 138})
	st.SetVibrancy(false)
	st.SetDark(true)
	st.Frame()
	st.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, st.Image(), filepath.Join(outDir, "host_settings_dark.png"))

	st.SetDark(false)
	st.Frame()
	st.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, st.Image(), filepath.Join(outDir, "host_settings_light.png"))

	// Quick Launcher (Dark & Light, showing context ribbon + sliding selection pill + Alt+Enter popover).
	lv := newLauncherView(a, purekit.MatchContext{
		SelectedFiles: []string{`D:\Releases\PureUtils-v2.0-bundle.zip`},
		Clipboard:     &core.ClipboardContent{ImagePNG: encodeTinyPNG(t)},
	})
	lt := ui.NewTester(lv.view, launcherWidth, launcherHeight)
	lt.SetVibrancy(false)
	lt.SetDark(true)
	lt.Frame()
	lt.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, lt.Image(), filepath.Join(outDir, "host_launcher_dark.png"))

	lt.SetDark(false)
	lt.Frame()
	lt.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, lt.Image(), filepath.Join(outDir, "host_launcher_light.png"))

	// Onboarding Welcome (Dark).
	ov := newOnboardingView(a)
	defer ov.clearPluginListeners()
	ot := ui.NewTester(ov.view, 920, 650)
	ot.SetTitleBar(ui.TitleBar{Height: 40, Right: 138})
	ot.SetVibrancy(false)
	ot.SetDark(true)
	ot.Frame()
	ot.Advance(500 * time.Millisecond)
	saveHostShowcasePNG(t, ot.Image(), filepath.Join(outDir, "host_onboarding_dark.png"))
}
