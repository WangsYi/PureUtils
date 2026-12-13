package host

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

func TestNotificationCenterLifecycleAndActions(t *testing.T) {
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

	var openedFiles, revealedFiles, openedFolders []string
	a.notifs.openFileFn = func(p string) { openedFiles = append(openedFiles, p) }
	a.notifs.revealFileFn = func(p string) { revealedFiles = append(revealedFiles, p) }
	a.notifs.openFolderFn = func(p string) { openedFolders = append(openedFolders, p) }

	// 1. Plain host.Notify routes to in-app toast center cleanly.
	a.Notify("Plain Info", "In-app toast works cleanly")
	active := a.notifs.Active()
	if len(active) != 1 {
		t.Fatalf("expected 1 active toast, got %d", len(active))
	}
	if active[0].notif.Kind != purekit.NotifyInfo {
		t.Fatalf("expected default Kind=info, got %q", active[0].notif.Kind)
	}

	// Dismiss via UI Close button without invoking any body callback.
	tt := ui.NewTester(active[0].view, active[0].dipW, active[0].dipH)
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)
	if err := tt.Click("Dismiss"); err != nil {
		t.Fatalf("click Dismiss: %v", err)
	}
	if len(a.notifs.Active()) != 0 {
		t.Fatalf("expected toast dismissed after clicking Dismiss, got %d", len(a.notifs.Active()))
	}

	// 2. Saved screenshot notification offers Open File & Show in Folder + clickable body.
	shotPath := `D:\Shots\PureShot_test.png`
	a.NotifyRich(purekit.Notification{
		Title:    i18n.S("截图已保存", "Screenshot Saved"),
		Body:     filepath.Base(shotPath),
		Kind:     purekit.NotifySuccess,
		Icon:     pureui.IconCrop,
		FilePath: shotPath,
	})
	active = a.notifs.Active()
	if len(active) != 1 {
		t.Fatalf("expected 1 screenshot toast, got %d", len(active))
	}
	shotToast := active[0]
	if len(shotToast.resolvedActions) != 2 || shotToast.bodyClick == nil {
		t.Fatalf("expected 2 synthesized file actions + bodyClick, got actions=%d bodyClick=%v", len(shotToast.resolvedActions), shotToast.bodyClick != nil)
	}
	stt := ui.NewTester(shotToast.view, shotToast.dipW, shotToast.dipH)
	stt.Frame()
	if err := stt.Click("Open File"); err != nil {
		t.Fatalf("click Open File: %v", err)
	}
	if len(openedFiles) != 1 || openedFiles[0] != shotPath {
		t.Fatalf("openedFiles = %v, want [%q]", openedFiles, shotPath)
	}
	if len(a.notifs.Active()) != 0 {
		t.Fatalf("expected toast dismissed after clicking Open File")
	}

	// Re-emit and test "Show in Folder".
	recPath := `D:\Recordings\PureRecord_test.mp4`
	a.NotifyRich(purekit.Notification{
		Title:    "Recording Ready",
		Body:     "4.2 MB · PureRecord_test.mp4",
		Kind:     purekit.NotifySuccess,
		Icon:     pureui.IconVideoRec,
		FilePath: recPath,
	})
	recToast := a.notifs.Active()[0]
	rtt := ui.NewTester(recToast.view, recToast.dipW, recToast.dipH)
	rtt.Frame()
	if err := rtt.Click("Show in Folder"); err != nil {
		t.Fatalf("click Show in Folder: %v", err)
	}
	if len(revealedFiles) != 1 || revealedFiles[0] != recPath {
		t.Fatalf("revealedFiles = %v, want [%q]", revealedFiles, recPath)
	}

	// 3. Existing directory passed as FilePath (e.g. multi-file Zip extraction target) resolves to Open Folder.
	extractDir := t.TempDir()
	a.NotifyRich(purekit.Notification{
		Title:    "PureZip Extracted",
		Body:     "Extracted 12 files",
		Kind:     purekit.NotifySuccess,
		FilePath: extractDir,
	})
	dirToast := a.notifs.Active()[0]
	dtt := ui.NewTester(dirToast.view, dirToast.dipW, dirToast.dipH)
	dtt.Frame()
	if err := dtt.Click("Open Folder"); err != nil {
		t.Fatalf("click Open Folder: %v", err)
	}
	if len(openedFolders) != 1 || openedFolders[0] != extractDir {
		t.Fatalf("openedFolders = %v, want [%q]", openedFolders, extractDir)
	}

	// 4. SettingsTab notification opens Settings on click.
	a.NotifyRich(purekit.Notification{
		Title:       "Update Ready",
		Body:        "Install and restart from Settings -> Advanced",
		Kind:        purekit.NotifyInfo,
		SettingsTab: "advanced",
	})
	updToast := a.notifs.Active()[0]
	utt := ui.NewTester(updToast.view, updToast.dipW, updToast.dipH)
	utt.Frame()
	if err := utt.Click("Open Settings"); err != nil {
		t.Fatalf("click Open Settings: %v", err)
	}
	if a.settingsView == nil || a.settingsView.section != "advanced" {
		t.Fatalf("expected settingsView opened on section advanced, got %v", a.settingsView)
	}

	// 5. Max visible eviction caps stack at maxVisibleToasts and Shutdown clears all.
	for i := 0; i < maxVisibleToasts+2; i++ {
		a.Notify("Toast", "Item")
	}
	if got := len(a.notifs.Active()); got != maxVisibleToasts {
		t.Fatalf("active toasts = %d, want capped at %d", got, maxVisibleToasts)
	}
	a.Shutdown()
	if got := len(a.notifs.Active()); got != 0 {
		t.Fatalf("expected Shutdown to clear all toasts, got %d", got)
	}

	// 6. Stack positioning geometry and DPI clamping.
	work := core.RectI{X: 0, Y: 0, W: 1920, H: 1032}
	bounds := computeToastStackPhysicalBounds(work, 1.5, []int{90, 120})
	if len(bounds) != 2 {
		t.Fatalf("expected 2 bounds, got %d", len(bounds))
	}
	// Newer index 1 should sit lower (larger Y) than older index 0, both flush right inside work.
	if bounds[1].Y <= bounds[0].Y {
		t.Fatalf("expected newest toast below older toast: older=%+v newer=%+v", bounds[0], bounds[1])
	}
	if bounds[0].Y+bounds[0].H >= bounds[1].Y {
		t.Fatalf("expected positive gap between stacked toasts: %+v %+v", bounds[0], bounds[1])
	}
	if bounds[1].X+bounds[1].W > work.W || bounds[1].Y+bounds[1].H > work.H {
		t.Fatalf("toast exceeds work area: %+v", bounds[1])
	}
}
