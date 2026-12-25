package host

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

func TestOnboardingLifecycleAndProviders(t *testing.T) {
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

	if !a.ShouldShowFirstRunOnboarding() {
		t.Fatal("expected ShouldShowFirstRunOnboarding()=true on fresh host config")
	}

	// Auto-show gating: only plain interactive first launch triggers auto-show.
	autoCases := []struct {
		name string
		args []string
		want bool
	}{
		{"plain_launch", nil, true},
		{"background", []string{"--background"}, false},
		{"com_server", []string{"--com-server"}, false},
		{"settings_cmd", []string{"--settings"}, false},
		{"onboarding_cmd", []string{"--onboarding"}, false},
		{"file_path", []string{`D:\sample\archive.zip`}, false},
	}
	for _, tc := range autoCases {
		req := core.ParseArgs(tc.args)
		if got := a.shouldAutoShowOnboarding(req); got != tc.want {
			t.Fatalf("shouldAutoShowOnboarding(%s / %v) = %v, want %v", tc.name, tc.args, got, tc.want)
		}
	}

	// Command dispatch opens onboarding view in headless mode without crashing.
	a.ExecuteCommand(core.CmdShowOnboarding)
	if a.onboardingView == nil {
		t.Fatal("expected onboardingView to be created on CmdShowOnboarding")
	}

	// Verify aggregated SetupGuideProvider items across host & compiled plugins.
	mods := CompiledModules()
	items, _ := a.collectSetupGuideItems(nil)
	wantIDs := []string{"host.privileges"}
	if mods.Capture {
		wantIDs = append(wantIDs, "pureshot.save_folder", "pureshot.ocr")
	}
	if mods.Record {
		wantIDs = append(wantIDs, "purerecord.save_folder", "purerecord.engine")
	}
	if mods.Zip {
		wantIDs = append(wantIDs, "purezip.extract_folder", "purezip.shell")
	}
	if mods.Video {
		wantIDs = append(wantIDs, "purevideo.screenshot_folder", "purevideo.mpv", "purevideo.assoc")
	}
	if mods.Viewer {
		wantIDs = append(wantIDs, "pureimage.save_folder", "pureimage.assoc")
	}
	if mods.Find {
		wantIDs = append(wantIDs, "purefind.usn")
	}
	if mods.Monitor {
		wantIDs = append(wantIDs, "puremonitor.fps_perm", "puremonitor.pawnio")
	}
	gotIDs := make([]string, 0, len(items))
	for _, it := range items {
		gotIDs = append(gotIDs, it.ID)
	}
	for _, id := range wantIDs {
		if !slices.Contains(gotIDs, id) {
			t.Fatalf("missing setup guide item %q in %v", id, gotIDs)
		}
	}

	// Launcher and tray expose onboarding entry points.
	foundLauncher := false
	for _, f := range a.hostFeatures() {
		if f.ID == "host.onboarding" && f.Command == core.CmdShowOnboarding {
			foundLauncher = true
			break
		}
	}
	if !foundLauncher {
		t.Fatal("expected host.onboarding feature in hostFeatures()")
	}
	foundTray := false
	for _, entry := range a.buildTrayEntries() {
		if strings.Contains(entry.Label, "Setup Guide") || strings.Contains(entry.Label, "使用引导") {
			foundTray = true
			break
		}
	}
	if !foundTray {
		t.Fatal("expected Setup Guide entry in buildTrayEntries()")
	}

	// Interactive wizard navigation & live language switching via UI tester.
	v := a.onboardingView
	tt := ui.NewTester(v.view, 920, 650)
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)

	if !tt.HasText("Welcome to PureUtils") {
		t.Fatalf("expected English Welcome title, got %v", tt.Texts())
	}

	if err := tt.Click("简体中文"); err != nil {
		t.Fatalf("click 简体中文: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if !tt.HasText("欢迎使用 PureUtils") {
		t.Fatalf("expected Chinese heading after live switch, got %v", tt.Texts())
	}

	// Step 0 -> Step 1 (Features showcase).
	if err := tt.Click("开始体验"); err != nil {
		t.Fatalf("click 开始体验 (ZH): %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if v.step != 1 || !tt.HasText("核心工具，开箱即用") {
		t.Fatalf("expected step=1 (features) after 开始体验, step=%d texts=%v", v.step, tt.Texts())
	}

	// Step 1 -> Step 2 (Save Paths).
	if err := tt.Click("下一步"); err != nil {
		t.Fatalf("click Next to step 2 (ZH): %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if v.step != 2 {
		t.Fatalf("expected step=2 (paths) after Next, got %d", v.step)
	}

	// Direct top-stepper jump back to Welcome and switch back to English.
	if err := tt.Click("欢迎"); err != nil {
		t.Fatalf("click top stepper 欢迎: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if v.step != 0 {
		t.Fatalf("expected step=0 after clicking 欢迎 stepper, got %d", v.step)
	}
	if err := tt.Click("English"); err != nil {
		t.Fatalf("switch back to English: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	if i18n.Current() != i18n.LangEN {
		t.Fatalf("expected i18n.Current()==LangEN, got %q", i18n.Current())
	}

	// Verify PathConfig persistence for compiled modules.
	if mods.Capture {
		customShotDir := `D:\CustomPureShots`
		for _, it := range items {
			if it.ID == "pureshot.save_folder" && it.PathConfig != nil {
				if err := v.applyPathValue(it, customShotDir); err != nil {
					t.Fatalf("applyPathValue(pureshot.save_folder): %v", err)
				}
			}
		}
		var shotCfg config.PureShotConfig
		if err := a.Config("pureshot").Load(&shotCfg); err != nil {
			t.Fatalf("load pureshot config: %v", err)
		}
		if shotCfg.Capture.SaveFolder != customShotDir {
			t.Fatalf("persisted pureshot SaveFolder = %q, want %q", shotCfg.Capture.SaveFolder, customShotDir)
		}
	}
	if mods.Zip {
		customExtractDir := `D:\CustomExtract`
		for _, it := range items {
			if it.ID == "purezip.extract_folder" && it.PathConfig != nil {
				if err := v.applyPathValue(it, customExtractDir); err != nil {
					t.Fatalf("applyPathValue(purezip.extract_folder): %v", err)
				}
			}
		}
		var zipCfg config.PureZipConfig
		if err := a.Config("purezip").Load(&zipCfg); err != nil {
			t.Fatalf("load purezip config: %v", err)
		}
		if zipCfg.DefaultExtractFolder != customExtractDir {
			t.Fatalf("persisted purezip DefaultExtractFolder = %q, want %q", zipCfg.DefaultExtractFolder, customExtractDir)
		}
	}

	// Walk to final step and finish onboarding -> persists OnboardingVersion.
	if err := tt.Click("Get Started"); err != nil {
		t.Fatalf("click Get Started at step 0: %v", err)
	}
	tt.Advance(500 * time.Millisecond)
	for v.step < len(v.steps)-1 {
		if err := tt.Click("Next"); err != nil {
			t.Fatalf("click Next at step %d: %v", v.step, err)
		}
		tt.Advance(500 * time.Millisecond)
	}
	if err := tt.Click("Start Using PureUtils"); err != nil {
		t.Fatalf("click Start Using PureUtils: %v", err)
	}
	tt.Advance(500 * time.Millisecond)

	if a.ShouldShowFirstRunOnboarding() {
		t.Fatal("expected ShouldShowFirstRunOnboarding()=false after Finish")
	}
	if got := a.HostConfig().Advanced.OnboardingVersion; got != config.CurrentOnboardingVersion {
		t.Fatalf("OnboardingVersion = %d, want %d", got, config.CurrentOnboardingVersion)
	}
	if a.shouldAutoShowOnboarding(core.ParseArgs(nil)) {
		t.Fatal("expected auto-show disabled once onboarding completed")
	}

	// Saving Settings preserves OnboardingVersion cleanly.
	sv := newSettingsView(a, "advanced")
	st := ui.NewTester(sv.view, 860, 640)
	st.Frame()
	sv.hostDraft.Advanced.VerboseLogging = !sv.hostOrig.Advanced.VerboseLogging
	st.Frame()
	if err := st.Click("Save"); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	st.Frame()
	if got := a.HostConfig().Advanced.OnboardingVersion; got != config.CurrentOnboardingVersion {
		t.Fatalf("OnboardingVersion after settings save = %d, want %d", got, config.CurrentOnboardingVersion)
	}

	// Disabling a module removes its setup guide items dynamically.
	hc := a.HostConfig()
	hc.DisabledModules = []core.ModuleID{core.ModuleFind}
	if err := a.SaveHostConfig(hc); err != nil {
		t.Fatalf("disable purefind: %v", err)
	}
	filtered, _ := a.collectSetupGuideItems(nil)
	for _, it := range filtered {
		if it.ID == "purefind.usn" {
			t.Fatal("expected purefind.usn item removed when ModuleFind is disabled")
		}
	}
}

func TestOnboardingElevatedRestartResumesStepWithoutPrematureCompletion(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.Start([]string{"--onboarding=integration"})

	if a.onboardingView == nil {
		t.Fatal("expected onboardingView to be opened on --onboarding=integration")
	}
	if got := a.onboardingView.currentStepID(); got != "integration" {
		t.Fatalf("initial onboarding step = %q, want %q", got, "integration")
	}
	if !a.ShouldShowFirstRunOnboarding() {
		t.Fatal("expected ShouldShowFirstRunOnboarding()=true before finishing")
	}

	a.HandleArgs([]string{"--onboarding=components"})
	if got := a.onboardingView.currentStepID(); got != "components" {
		t.Fatalf("after HandleArgs step = %q, want %q", got, "components")
	}

	if got := buildElevatedRelaunchArgs(4321, "--onboarding=integration"); got != "--wait-pid 4321 --onboarding=integration" {
		t.Fatalf("buildElevatedRelaunchArgs = %q, want %q", got, "--wait-pid 4321 --onboarding=integration")
	}

	// Simulate canceled UAC elevation: localized error returned, quit not called, skipCompleteOnClose restored.
	a.onboardingView.setSkipCompleteOnClose(true)
	quitCalled := false
	err := a.relaunchAsAdmin("--onboarding=integration", func(string) error {
		return platform.ErrElevationCanceled
	}, func() {
		quitCalled = true
	})
	if err == nil || (!strings.Contains(err.Error(), "取消") && !strings.Contains(strings.ToLower(err.Error()), "canceled")) {
		t.Fatalf("expected localized elevation canceled error, got %v", err)
	}
	a.onboardingView.setSkipCompleteOnClose(false)
	if quitCalled {
		t.Fatal("expected quit not to be called when UAC canceled")
	}
	a.onboardingView.mu.Lock()
	skipFlag := a.onboardingView.skipCompleteOnClose
	a.onboardingView.mu.Unlock()
	if skipFlag {
		t.Fatal("expected skipCompleteOnClose restored to false after failure")
	}

	// Simulate approved UAC elevation: relaunches with --wait-pid <pid> --onboarding=integration and exits without marking complete.
	var capturedArgs string
	a.onboardingView.setSkipCompleteOnClose(true)
	err = a.relaunchAsAdmin("--onboarding=integration", func(args string) error {
		capturedArgs = args
		return nil
	}, func() {
		quitCalled = true
		a.Shutdown()
	})
	if err != nil {
		t.Fatalf("relaunchAsAdmin unexpected error: %v", err)
	}
	wantArgs := fmt.Sprintf("--wait-pid %d --onboarding=integration", os.Getpid())
	if capturedArgs != wantArgs {
		t.Fatalf("relaunchAsAdmin launched with %q, want %q", capturedArgs, wantArgs)
	}
	if !quitCalled {
		t.Fatal("expected quit callback to run after successful relaunch")
	}
	if !a.ShouldShowFirstRunOnboarding() {
		t.Fatal("expected ShouldShowFirstRunOnboarding()=true after elevated restart (must not mark complete prematurely)")
	}
}
