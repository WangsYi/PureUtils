package host

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

func testHostPaths(t *testing.T) core.Paths {
	t.Helper()
	dir := t.TempDir()
	paths := core.Paths{
		Home:     dir,
		DB:       filepath.Join(dir, "pureutils.db"),
		Settings: filepath.Join(dir, "settings.json"),
		Images:   filepath.Join(dir, "images"),
		Logs:     filepath.Join(dir, "logs"),
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	return paths
}

func testHostWithModules(t *testing.T, mods core.ModuleConfig, clip clipboard.Service, quitFn func()) *App {
	t.Helper()
	paths := testHostPaths(t)
	logger, err := core.OpenLogger(paths.Logs, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logger.Close() })

	cfgMgr := config.Load(paths.Settings)
	app, err := NewApp(Options{
		Paths:     paths,
		Config:    cfgMgr,
		Modules:   mods,
		Logger:    logger,
		Headless:  true,
		Clipboard: clip,
		QuitFunc:  quitFn,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(func() { app.Shutdown() })
	return app
}

func findMenuItem(items []*mygo.MenuItem, prefix string) *mygo.MenuItem {
	for _, it := range items {
		if strings.HasPrefix(it.Label, prefix) {
			return it
		}
	}
	return nil
}

func TestTrayMenuToggleCheckboxes(t *testing.T) {
	compiled := CompiledModules()
	a := testHostWithModules(t, compiled, nil, nil)
	a.Start([]string{"--background"})

	items := a.buildTrayMenu().Items()
	for _, it := range items {
		if strings.Contains(it.Label, "隐藏/显示") || strings.Contains(it.Label, "暂停/恢复") {
			t.Fatalf("unexpected ambiguous tray label %q", it.Label)
		}
	}

	if compiled.Capture {
		pinItem := findMenuItem(items, "显示贴图")
		if pinItem == nil || pinItem.Label != "显示贴图" {
			t.Fatalf("expected 显示贴图 item, got %+v", pinItem)
		}
		if pinItem.Type != mygo.MenuItemCheckbox || pinItem.Checked || !pinItem.Disabled {
			t.Fatalf("zero pins 显示贴图 = %+v, want checkbox Checked=false Disabled=true", pinItem)
		}

		ptItem := findMenuItem(items, "贴图鼠标穿透")
		if ptItem == nil || ptItem.Label != "贴图鼠标穿透" {
			t.Fatalf("expected 贴图鼠标穿透 item, got %+v", ptItem)
		}
		if ptItem.Type != mygo.MenuItemCheckbox || ptItem.Checked || !ptItem.Disabled {
			t.Fatalf("zero pins 贴图鼠标穿透 = %+v, want checkbox Checked=false Disabled=true", ptItem)
		}

		// Create 2 pins via Capability Bus without importing plugins/pureshot.
		if err := purekit.CallImagePinText(context.Background(), a.Bus(), "pin-one", 0); err != nil {
			t.Fatalf("pin 1: %v", err)
		}
		if err := purekit.CallImagePinText(context.Background(), a.Bus(), "pin-two", 1); err != nil {
			t.Fatalf("pin 2: %v", err)
		}
		items = a.buildTrayMenu().Items()
		pinItem = findMenuItem(items, "显示贴图")
		if pinItem == nil || pinItem.Label != "显示贴图 (2)" || !pinItem.Checked || pinItem.Disabled {
			t.Fatalf("2 visible pins 显示贴图 = %+v, want '显示贴图 (2)' Checked=true Disabled=false", pinItem)
		}
		ptItem = findMenuItem(items, "贴图鼠标穿透")
		if ptItem == nil || ptItem.Label != "贴图鼠标穿透" || ptItem.Checked || ptItem.Disabled {
			t.Fatalf("0 passthrough pins 贴图鼠标穿透 = %+v", ptItem)
		}

		a.ExecuteCommand(core.CmdTogglePins)
		items = a.buildTrayMenu().Items()
		pinItem = findMenuItem(items, "显示贴图")
		if pinItem == nil || pinItem.Label != "显示贴图 (2)" || pinItem.Checked || pinItem.Disabled {
			t.Fatalf("hidden pins 显示贴图 = %+v, want Checked=false", pinItem)
		}

		a.ExecuteCommand(core.CmdTogglePinsPassthrough)
		items = a.buildTrayMenu().Items()
		ptItem = findMenuItem(items, "贴图鼠标穿透")
		if ptItem == nil || !ptItem.Checked || ptItem.Disabled {
			t.Fatalf("enabled passthrough 贴图鼠标穿透 = %+v, want Checked=true", ptItem)
		}

		a.ExecuteCommand(core.CmdTogglePinsPassthrough)
		items = a.buildTrayMenu().Items()
		ptItem = findMenuItem(items, "贴图鼠标穿透")
		if ptItem == nil || ptItem.Checked || ptItem.Disabled {
			t.Fatalf("cleared passthrough 贴图鼠标穿透 = %+v, want Checked=false", ptItem)
		}
	}

	if compiled.History {
		monItem := findMenuItem(items, "剪贴板监控")
		if monItem == nil || monItem.Type != mygo.MenuItemCheckbox || !monItem.Checked {
			t.Fatalf("expected 剪贴板监控 checked after Start, got %+v", monItem)
		}
		a.ExecuteCommand(core.CmdToggleMonitoring)
		monItem = findMenuItem(a.buildTrayMenu().Items(), "剪贴板监控")
		if monItem == nil || monItem.Checked {
			t.Fatalf("expected 剪贴板监控 unchecked after toggle, got %+v", monItem)
		}
	}

	if compiled.Viewer {
		spItem := findMenuItem(items, "资源管理器空格预览")
		if spItem == nil || spItem.Type != mygo.MenuItemCheckbox || spItem.Checked {
			t.Fatalf("expected 资源管理器空格预览 unchecked initially, got %+v", spItem)
		}
		a.ExecuteCommand(core.CmdToggleSpacePreview)
		spItem = findMenuItem(a.buildTrayMenu().Items(), "资源管理器空格预览")
		if spItem == nil || !spItem.Checked {
			t.Fatalf("expected 资源管理器空格预览 checked after toggle, got %+v", spItem)
		}
	}
}

func TestShouldStayInTrayByModuleConfig(t *testing.T) {
	compiled := CompiledModules()

	if compiled.Capture {
		aCap := testHostWithModules(t, core.ModuleConfig{Capture: true}, nil, nil)
		if !aCap.ShouldStayInTray() {
			t.Error("PureShot alone should stay in tray")
		}
	}

	if compiled.History {
		aHist := testHostWithModules(t, core.ModuleConfig{History: true}, nil, nil)
		if !aHist.ShouldStayInTray() {
			t.Error("PureClip alone should stay in tray")
		}
	}

	if compiled.Viewer {
		quitCalled := 0
		aView := testHostWithModules(t, core.ModuleConfig{Viewer: true}, nil, func() { quitCalled++ })
		if aView.ShouldStayInTray() {
			t.Error("PureImage-only without SpacePreview should not stay in tray")
		}
		aView.NotifyWindowClosed()
		if quitCalled != 1 {
			t.Fatalf("expected QuitFunc on window close with no tray need, got %d", quitCalled)
		}
		aView.ExecuteCommand(core.CmdToggleSpacePreview)
		if !aView.ShouldStayInTray() {
			t.Error("PureImage-only with SpacePreview=true should stay in tray")
		}
	}

	if compiled.Zip {
		aZip := testHostWithModules(t, core.ModuleConfig{Zip: true}, nil, nil)
		if aZip.ShouldStayInTray() {
			t.Error("PureZip-only should not stay in tray")
		}
	}

	emptyQuit := 0
	aNone := testHostWithModules(t, core.ModuleConfig{}, nil, func() { emptyQuit++ })
	if aNone.ShouldStayInTray() {
		t.Error("0-plugin host should not stay in tray")
	}
	aNone.NotifyWindowClosed()
	if emptyQuit != 1 {
		t.Fatalf("expected QuitFunc on 0-plugin host, got %d", emptyQuit)
	}
}

func TestSettingsWindowUnifiedTabsAndPersistence(t *testing.T) {
	compiled := CompiledModules()
	a := testHostWithModules(t, compiled, nil, nil)
	v := newSettingsView(a, "")
	tt := ui.NewTester(v.view, 860, 640)
	tt.Frame()

	if !tt.HasText("常规与外观") || !tt.HasText("全局热键") {
		t.Fatalf("general tab did not render: %v", tt.Texts())
	}

	// Theme switch dirty & discard
	if v.isDirty() {
		t.Fatal("expected clean state initially")
	}
	if err := tt.Click("浅色"); err != nil {
		t.Fatalf("click 浅色: %v", err)
	}
	tt.Frame()
	if !v.isDirty() || v.hostDraft.Appearance.Theme != "light" {
		t.Fatalf("expected dirty theme=light, got %q dirty=%v", v.hostDraft.Appearance.Theme, v.isDirty())
	}
	if err := tt.Click("放弃更改"); err != nil {
		t.Fatalf("click 放弃更改: %v", err)
	}
	tt.Frame()
	if v.isDirty() || v.hostDraft.Appearance.Theme != "system" {
		t.Fatalf("expected discard to restore system, got %q dirty=%v", v.hostDraft.Appearance.Theme, v.isDirty())
	}

	// Dynamic sidebar tabs & hotkey validation if PureShot compiled
	if compiled.Capture {
		if err := tt.Click("PureShot · 截图贴图"); err != nil {
			t.Fatalf("click PureShot tab: %v", err)
		}
		tt.Frame()
		if !tt.HasText("保存目录") {
			t.Fatalf("PureShot tab missing 保存目录: %v", tt.Texts())
		}
		if err := tt.Click("常规"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		shotIdx := -1
		for i, hk := range v.hotkeys {
			if hk.spec.ID == "pureshot.region" {
				shotIdx = i
				break
			}
		}
		if shotIdx < 0 {
			t.Fatal("missing pureshot.region hotkey entry")
		}
		orig := a.HostConfig().Hotkeys.CaptureRegion
		v.hotkeys[shotIdx].draft = "Bad+Key+++"
		tt.Frame()
		if v.hotkeyError(shotIdx) == "" {
			t.Fatal("expected hotkey validation error")
		}
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.HostConfig().Hotkeys.CaptureRegion != orig {
			t.Fatalf("invalid hotkey overwrote saved value: %q", a.HostConfig().Hotkeys.CaptureRegion)
		}
		if err := tt.Click("恢复默认区域截图"); err != nil {
			t.Fatalf("restore default hotkey: %v", err)
		}
		tt.Frame()
		if v.hotkeys[shotIdx].draft != "F1" {
			t.Fatalf("restored hotkey = %q, want F1", v.hotkeys[shotIdx].draft)
		}
	}

	// Persistence through plugin SettingsTabView
	if compiled.Viewer {
		if err := tt.Click("PureImage · 看图"); err != nil {
			t.Fatalf("click PureImage tab: %v", err)
		}
		tt.Frame()
		tt.Scroll(450, 300, 0, 300)
		tt.Frame()
		if err := tt.Click("开关：资源管理器空格预览"); err != nil {
			t.Fatalf("toggle SpacePreview: %v", err)
		}
		tt.Frame()
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		reloaded := config.LoadPureImage(config.Load(a.Paths().Settings).Section(config.PluginPureImage))
		if !reloaded.SpacePreview {
			t.Fatal("expected PureImage SpacePreview=true persisted")
		}
	} else if compiled.History {
		if err := tt.Click("PureClip · 剪贴板"); err != nil {
			t.Fatalf("click PureClip tab: %v", err)
		}
		tt.Frame()
		if err := tt.Click("开关：记录图片"); err != nil {
			t.Fatalf("toggle CaptureImages: %v", err)
		}
		tt.Frame()
		if err := tt.Click("保存"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		reloaded := config.LoadPureClip(config.Load(a.Paths().Settings).Section(config.PluginPureClip))
		if reloaded.History.CaptureImages {
			t.Fatal("expected PureClip CaptureImages=false persisted")
		}
	}

	if compiled.Video {
		if !tt.HasText("PureVideo · 视频") {
			t.Fatalf("expected PureVideo tab in sidebar, texts=%v", tt.Texts())
		}
	}

	// Advanced tab renders update & module matrix
	if err := tt.Click("高级"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("软件更新") {
		t.Fatalf("advanced tab missing update card: %v", tt.Texts())
	}
	tt.Scroll(450, 300, 0, 500)
	tt.Frame()
	if !tt.HasText("已安装模块") || !tt.HasText(a.Paths().Home) {
		t.Fatalf("advanced tab missing module matrix or data dir: %v", tt.Texts())
	}

	// Subset module build hides disabled tabs cleanly
	aCore := testHostWithModules(t, core.ModuleConfig{Capture: compiled.Capture, History: compiled.History}, nil, nil)
	vCore := newSettingsView(aCore, "")
	ttCore := ui.NewTester(vCore.view, 860, 640)
	ttCore.Frame()
	if ttCore.HasText("PureImage · 看图") || ttCore.HasText("PureVideo · 视频") || ttCore.HasText("PureZip · 压缩") {
		t.Fatalf("disabled modules should hide sidebar tabs: %v", ttCore.Texts())
	}
}

type spyPlugin struct {
	id         string
	mod        core.ModuleID
	matcher    purekit.Matcher
	commands   []core.Command
	onExecute  func(cmd core.Command, paths []string)
	stayInTray bool
	hasOpenFn  func() bool
	busyFn     func() bool
}

func (s *spyPlugin) ID() string { return s.id }
func (s *spyPlugin) Info() purekit.PluginInfo {
	return purekit.PluginInfo{ID: s.id, Name: s.id, ModuleID: s.mod}
}
func (s *spyPlugin) Init(purekit.Host) error     { return nil }
func (s *spyPlugin) Start() error                { return nil }
func (s *spyPlugin) Stop() error                 { return nil }
func (s *spyPlugin) Features() []purekit.Feature { return nil }
func (s *spyPlugin) SettingsTab() *purekit.SettingsTab {
	return nil
}
func (s *spyPlugin) Hotkeys() []purekit.HotkeySpec     { return nil }
func (s *spyPlugin) TrayItems() []purekit.TrayItemSpec { return nil }
func (s *spyPlugin) HasOpenWindows() bool {
	if s.hasOpenFn != nil {
		return s.hasOpenFn()
	}
	return false
}
func (s *spyPlugin) ShouldStayInTray() bool { return s.stayInTray }
func (s *spyPlugin) IsBusyForGlobalHooks() bool {
	if s.busyFn != nil {
		return s.busyFn()
	}
	return false
}
func (s *spyPlugin) Matchers() []purekit.Matcher {
	if s.matcher == nil {
		return nil
	}
	return []purekit.Matcher{s.matcher}
}
func (s *spyPlugin) CLICommands() []purekit.CLICommandSpec {
	out := make([]purekit.CLICommandSpec, 0, len(s.commands))
	for _, cmd := range s.commands {
		c := cmd
		out = append(out, purekit.CLICommandSpec{
			Command:    c,
			TakesPaths: c.TakesPaths(),
			Execute: func(paths []string) {
				if s.onExecute != nil {
					s.onExecute(c, paths)
				}
			},
		})
	}
	return out
}

type archiveSpyMatcher struct{}

func (archiveSpyMatcher) ID() string    { return "purezip.matcher" }
func (archiveSpyMatcher) Title() string { return "zip spy" }
func (archiveSpyMatcher) Match(ctx purekit.MatchContext) []purekit.MatchResult {
	if len(ctx.SelectedFiles) > 0 && strings.HasSuffix(strings.ToLower(ctx.SelectedFiles[0]), ".zip") {
		return []purekit.MatchResult{{FeatureID: "purezip.open", PluginID: "purezip"}}
	}
	return nil
}

type videoSpyMatcher struct{}

func (videoSpyMatcher) ID() string    { return "purevideo.matcher" }
func (videoSpyMatcher) Title() string { return "video spy" }
func (videoSpyMatcher) Match(ctx purekit.MatchContext) []purekit.MatchResult {
	if len(ctx.SelectedFiles) > 0 && strings.HasSuffix(strings.ToLower(ctx.SelectedFiles[0]), ".mp4") {
		return []purekit.MatchResult{{FeatureID: "purevideo.open", PluginID: "purevideo"}}
	}
	return nil
}

func TestBarePathCLIRouting(t *testing.T) {
	compiled := CompiledModules()
	if compiled.Zip {
		a := testHostWithModules(t, compiled, nil, nil)
		if !a.isArchiveByMatchers("bundle.zip") || !a.isArchiveByMatchers("archive.7z") {
			t.Fatal("expected PureZip matcher to recognize archive paths")
		}
		if a.isArchiveByMatchers("photo.png") {
			t.Fatal("unexpected archive match for .png")
		}
	}
	if compiled.Video {
		a := testHostWithModules(t, compiled, nil, nil)
		if !a.isVideoByMatchers("demo.mp4") || !a.isVideoByMatchers("clip.mkv") {
			t.Fatal("expected PureVideo matcher to recognize video paths")
		}
		if a.isVideoByMatchers("photo.png") {
			t.Fatal("unexpected video match for .png")
		}
	}

	var gotCmd core.Command
	var gotPaths []string
	var mu sync.Mutex
	record := func(cmd core.Command, paths []string) {
		mu.Lock()
		gotCmd = cmd
		gotPaths = append([]string(nil), paths...)
		mu.Unlock()
	}

	paths := testHostPaths(t)
	app, err := NewApp(Options{
		Paths:    paths,
		Config:   config.Load(paths.Settings),
		Headless: true,
		Plugins: []purekit.Plugin{
			&spyPlugin{id: "pureimage", mod: core.ModuleViewer, commands: []core.Command{core.CmdOpenViewer}, onExecute: record},
			&spyPlugin{id: "purevideo", mod: core.ModuleVideo, matcher: videoSpyMatcher{}, commands: []core.Command{core.CmdOpenVideo}, onExecute: record},
			&spyPlugin{id: "purezip", mod: core.ModuleZip, matcher: archiveSpyMatcher{}, commands: []core.Command{core.CmdOpenZip}, onExecute: record},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Shutdown()

	app.HandleArgs([]string{"release.zip"})
	if gotCmd != core.CmdOpenZip || len(gotPaths) != 1 || gotPaths[0] != "release.zip" {
		t.Fatalf("archive bare path routed to (%s, %v), want (%s, [release.zip])", gotCmd, gotPaths, core.CmdOpenZip)
	}

	app.HandleArgs([]string{"clip.mp4"})
	if gotCmd != core.CmdOpenVideo || len(gotPaths) != 1 || gotPaths[0] != "clip.mp4" {
		t.Fatalf("video bare path routed to (%s, %v), want (%s, [clip.mp4])", gotCmd, gotPaths, core.CmdOpenVideo)
	}

	app.HandleArgs([]string{"shot.png"})
	if gotCmd != core.CmdOpenViewer || len(gotPaths) != 1 || gotPaths[0] != "shot.png" {
		t.Fatalf("image bare path routed to (%s, %v), want (%s, [shot.png])", gotCmd, gotPaths, core.CmdOpenViewer)
	}
}

func TestStartupReadOnlyLegacySettings(t *testing.T) {
	paths := testHostPaths(t)
	legacyJSON := `{
  "hotkeys": {
    "captureRegion": "F2",
    "showHistory": "Alt+V"
  },
  "appearance": {
    "theme": "dark",
    "previewHeight": 144
  },
  "capture": {
    "saveFolder": "D:/LegacyShots",
    "includeCursor": true
  },
  "pins": {
    "opacity": 0.72,
    "borderThickness": 4
  },
  "history": {
    "maxEntries": 123,
    "pasteOnEnter": true
  },
  "viewer": {
    "wheelZoom": false,
    "spacePreview": true,
    "language": "en-US"
  },
  "zip": {
    "defaultFormat": "7z",
    "level": 9
  }
}`
	if err := os.WriteFile(paths.Settings, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(paths.Settings)
	if err != nil {
		t.Fatal(err)
	}

	logger, err := core.OpenLogger(paths.Logs, false)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()

	compiled := CompiledModules()
	cfgMgr := config.Load(paths.Settings)
	app, err := NewApp(Options{
		Paths:    paths,
		Config:   cfgMgr,
		Modules:  compiled,
		Logger:   logger,
		Headless: true,
	})
	if err != nil {
		t.Fatalf("NewApp with legacy settings: %v", err)
	}
	app.Start([]string{"--background"})
	app.Shutdown()

	afterBytes, err := os.ReadFile(paths.Settings)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatalf("startup mutated legacy settings.json on disk!\nbefore:\n%s\nafter:\n%s", beforeBytes, afterBytes)
	}

	hc := app.HostConfig()
	if hc.Hotkeys.CaptureRegion != "F2" || hc.Appearance.Theme != "dark" {
		t.Fatalf("unexpected HostConfig loaded from legacy settings: %+v", hc)
	}
	if compiled.Capture {
		psCfg := config.LoadPureShot(app.Config(config.PluginPureShot))
		if psCfg.Capture.SaveFolder != "D:/LegacyShots" || !psCfg.Capture.IncludeCursor || psCfg.Pins.BorderThickness != 4 {
			t.Fatalf("unexpected legacy PureShot config: %+v", psCfg)
		}
	}
	if compiled.History {
		pcCfg := config.LoadPureClip(app.Config(config.PluginPureClip))
		if pcCfg.History.MaxEntries != 123 || pcCfg.PreviewHeight != 144 {
			t.Fatalf("unexpected legacy PureClip config: %+v", pcCfg)
		}
	}
	if compiled.Viewer {
		piCfg := config.LoadPureImage(app.Config(config.PluginPureImage))
		if piCfg.WheelZoom || !piCfg.SpacePreview || piCfg.Language != "en-US" {
			t.Fatalf("unexpected legacy PureImage config: %+v", piCfg)
		}
		if !app.ShouldStayInTray() {
			t.Error("legacy SpacePreview=true should make PureImage stay in tray")
		}
	}
	if compiled.Zip {
		pzCfg := config.LoadPureZip(app.Config(config.PluginPureZip))
		if pzCfg.DefaultFormat != "7z" || pzCfg.Level != 9 {
			t.Fatalf("unexpected legacy PureZip config: %+v", pzCfg)
		}
	}
	_ = time.Millisecond
}

func TestSettingsHotkeyRecordingCallbackAndSave(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	v := newSettingsView(a, "")
	tt := ui.NewTester(v.view, 860, 640)
	tt.Frame()

	launcherIdx := -1
	for i, hk := range v.hotkeys {
		if hk.spec.ID == "host.launcher" {
			launcherIdx = i
			break
		}
	}
	if launcherIdx < 0 {
		t.Fatal("missing host.launcher hotkey entry")
	}

	v.recordingID = "host.launcher"
	v.onRecording(platform.HotkeyResult{Err: "「A」不能单独作热键"})
	tt.Frame()
	if v.recordingID != "host.launcher" || !tt.HasText("「A」不能单独作热键") {
		t.Fatalf("expected recording error displayed while staying active: recordingID=%q texts=%v", v.recordingID, tt.Texts())
	}

	v.onRecording(platform.HotkeyResult{Gesture: core.Gesture{Modifiers: core.ModAlt, Key: "Q"}})
	tt.Frame()
	if v.recordingID != "" || v.hotkeys[launcherIdx].draft != "Alt+Q" {
		t.Fatalf("after Alt+Q: recordingID=%q draft=%q", v.recordingID, v.hotkeys[launcherIdx].draft)
	}
	if !tt.HasText("已录制: Alt+Q") {
		t.Fatalf("expected recorded status banner, texts=%v", tt.Texts())
	}

	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	tt.Frame()

	if got := a.HostConfig().Launcher.Shortcut; got != "Alt+Q" {
		t.Fatalf("saved Launcher.Shortcut = %q, want Alt+Q", got)
	}
	a.hotkeyMu.RLock()
	reg, ok := a.hotkeys["host.launcher"]
	a.hotkeyMu.RUnlock()
	if !ok || reg.String() != "Alt+Q" {
		t.Fatalf("registered hotkeys[host.launcher] = (%q, %v), want Alt+Q", reg.String(), ok)
	}
}

func TestWinKeyTakeoverFallbackAndSettingsToggle(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	hc := a.HostConfig()
	hc.Hotkeys.TakeoverWinKeys = false
	if err := a.SaveHostConfig(hc); err != nil {
		t.Fatal(err)
	}

	a.registerShortcutFn = func(acc string, fn func()) error {
		if strings.Contains(acc, "Win+") {
			return fmt.Errorf("Hot key is already registered")
		}
		return nil
	}

	v := newSettingsView(a, "")
	tt := ui.NewTester(v.view, 860, 640)
	tt.Frame()

	launcherIdx := -1
	for i, hk := range v.hotkeys {
		if hk.spec.ID == "host.launcher" {
			launcherIdx = i
			break
		}
	}
	if launcherIdx < 0 {
		t.Fatal("missing host.launcher hotkey entry")
	}

	// Recording Win+Space automatically enables TakeoverWinKeys even on an existing config with false.
	v.recordingID = "host.launcher"
	v.onRecording(platform.HotkeyResult{Gesture: core.Gesture{Modifiers: core.ModWin, Key: "SPACE"}})
	tt.Frame()
	if !v.hostDraft.Hotkeys.TakeoverWinKeys {
		t.Fatal("expected TakeoverWinKeys to auto-enable after recording Win+Space")
	}
	if !strings.Contains(v.status, "Win+Space") {
		t.Fatalf("unexpected recording status: %q", v.status)
	}

	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	tt.Frame()

	if !a.HostConfig().Hotkeys.TakeoverWinKeys {
		t.Fatal("expected TakeoverWinKeys=true persisted")
	}
	if got := a.HostConfig().Launcher.Shortcut; got != "Win+Space" {
		t.Fatalf("Launcher.Shortcut = %q, want Win+Space", got)
	}
	if errMsg := a.HotkeyErrorByID("host.launcher"); errMsg != "" {
		t.Fatalf("unexpected HotkeyErrorByID after takeover fallback: %q", errMsg)
	}
	a.hotkeyMu.RLock()
	tk := a.takeoverHotkeys["host.launcher"]
	a.hotkeyMu.RUnlock()
	if tk.String() != "Win+Space" {
		t.Fatalf("takeoverHotkeys[host.launcher] = %q, want Win+Space", tk.String())
	}

	// Toggling TakeoverWinKeys off rejects system-occupied Win combos cleanly.
	tt.Scroll(450, 300, 0, 520)
	tt.Frame()
	if err := tt.Click("开关：接管系统 Win 组合键"); err != nil {
		t.Fatalf("toggle TakeoverWinKeys off: %v", err)
	}
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click save after toggle off: %v", err)
	}
	tt.Frame()

	if a.HostConfig().Hotkeys.TakeoverWinKeys {
		t.Fatal("expected TakeoverWinKeys=false persisted")
	}
	if errMsg := a.HotkeyErrorByID("host.launcher"); !strings.Contains(errMsg, "接管系统 Win 组合键") {
		t.Fatalf("HotkeyErrorByID after disable = %q, want guidance referencing 接管系统 Win 组合键", errMsg)
	}
	a.hotkeyMu.RLock()
	tkLen := len(a.takeoverHotkeys)
	a.hotkeyMu.RUnlock()
	if tkLen != 0 {
		t.Fatalf("takeoverHotkeys should be empty when disabled, got %d", tkLen)
	}

	// Win+L must always be rejected.
	v.hotkeys[launcherIdx].draft = "Win+L"
	tt.Frame()
	if errMsg := v.hotkeyError(launcherIdx); !strings.Contains(errMsg, "Win+L") {
		t.Fatalf("expected Win+L validation error, got %q", errMsg)
	}
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click save with Win+L: %v", err)
	}
	tt.Frame()
	if got := a.HostConfig().Launcher.Shortcut; got != "Win+Space" {
		t.Fatalf("Win+L overwrote saved shortcut: %q", got)
	}
}

func TestSettingsHotToggleModules(t *testing.T) {
	compiled := CompiledModules()
	if !compiled.History || !compiled.Capture {
		t.Skip("requires PureClip and PureShot compiled")
	}

	a := testHostWithModules(t, compiled, nil, nil)
	a.Start([]string{"--background"})
	a.ReloadHotkeys()
	a.hotkeyMu.RLock()
	_, hasClipHK := a.hotkeys["pureclip.show"]
	a.hotkeyMu.RUnlock()
	if !hasClipHK {
		t.Fatal("expected pureclip.show hotkey registered before disable")
	}

	initialVer := a.Bus().Version(purekit.CapClipboardHistory)
	if initialVer == 0 {
		t.Fatal("expected initial CapClipboardHistory bus version > 0")
	}

	v := newSettingsView(a, "advanced")
	tt := ui.NewTester(v.view, 860, 640)
	tt.Frame()
	if !tt.HasText("PureClip · 剪贴板") {
		t.Fatalf("expected PureClip sidebar tab before disable, texts=%v", tt.Texts())
	}

	tt.Scroll(450, 300, 0, 600)
	tt.Frame()
	tt.Scroll(450, 300, 0, 600)
	tt.Frame()
	if err := tt.Click("开关：启用 PureClip"); err != nil {
		t.Fatalf("toggle PureClip off: %v", err)
	}
	tt.Frame()
	if !v.isDirty() {
		t.Fatal("expected settingsView dirty after toggling module")
	}
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("save disable PureClip: %v", err)
	}
	tt.Frame()

	if a.ModuleEnabled(core.ModuleHistory) {
		t.Fatal("expected PureClip module disabled immediately after save")
	}
	if a.PluginByID("pureclip") != nil {
		t.Fatal("expected pureclip removed from PluginByID")
	}
	if a.Bus().Has(purekit.CapClipboardHistory) {
		t.Fatal("expected CapClipboardHistory unregistered after hot disable")
	}
	if !a.HostConfig().IsModuleDisabled(core.ModuleHistory) {
		t.Fatalf("expected ModuleHistory persisted in DisabledModules, got %+v", a.HostConfig().DisabledModules)
	}
	if tt.HasText("PureClip · 剪贴板") {
		t.Fatalf("expected PureClip tab removed from sidebar, texts=%v", tt.Texts())
	}
	a.hotkeyMu.RLock()
	_, hasClipHK = a.hotkeys["pureclip.show"]
	a.hotkeyMu.RUnlock()
	if hasClipHK {
		t.Fatal("expected pureclip.show hotkey unregistered after disable")
	}
	for _, it := range a.QueryLauncher(purekit.MatchContext{Query: "clip"}) {
		if it.PluginID == "pureclip" {
			t.Fatalf("launcher still returned disabled pureclip item: %+v", it)
		}
	}

	// Reloading config from disk preserves disabled state across restarts.
	reloadedCfg := config.Load(a.Paths().Settings)
	logger2, err := core.OpenLogger(a.Paths().Logs, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logger2.Close() })
	app2, err := NewApp(Options{
		Paths:    a.Paths(),
		Config:   reloadedCfg,
		Modules:  compiled,
		Logger:   logger2,
		Headless: true,
	})
	if err != nil {
		t.Fatalf("NewApp reload with disabled module: %v", err)
	}
	t.Cleanup(func() { app2.Shutdown() })
	if app2.ModuleEnabled(core.ModuleHistory) || app2.PluginByID("pureclip") != nil {
		t.Fatal("restarted app should respect persisted DisabledModules")
	}

	// Re-enabling PureClip hot-starts it and bumps bus capability version.
	if err := tt.Click("开关：启用 PureClip"); err != nil {
		t.Fatalf("toggle PureClip back on: %v", err)
	}
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("save re-enable PureClip: %v", err)
	}
	tt.Frame()

	if !a.ModuleEnabled(core.ModuleHistory) || a.PluginByID("pureclip") == nil {
		t.Fatal("expected PureClip active after re-enable")
	}
	if ver := a.Bus().Version(purekit.CapClipboardHistory); ver <= initialVer {
		t.Fatalf("expected CapClipboardHistory bus version > %d after restart, got %d", initialVer, ver)
	}
	if a.HostConfig().IsModuleDisabled(core.ModuleHistory) {
		t.Fatalf("expected ModuleHistory cleared from DisabledModules, got %+v", a.HostConfig().DisabledModules)
	}
	if !tt.HasText("PureClip · 剪贴板") {
		t.Fatalf("expected PureClip tab restored in sidebar, texts=%v", tt.Texts())
	}
	a.hotkeyMu.RLock()
	_, hasClipHK = a.hotkeys["pureclip.show"]
	a.hotkeyMu.RUnlock()
	if !hasClipHK {
		t.Fatal("expected pureclip.show hotkey restored after re-enable")
	}

	// Guard against disabling all installed modules.
	v.modDraft = core.ModuleConfig{}
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("save all disabled: %v", err)
	}
	tt.Frame()
	if !strings.Contains(v.status, "至少保留") {
		t.Fatalf("expected minimum-module guard status, got %q", v.status)
	}
	if !a.ActiveModules().Any() {
		t.Fatal("active modules must not become empty")
	}
}

type routeSpyPlugin struct {
	id           string
	featureID    string
	cmd          core.Command
	matchCount   int
	executedPath string
}

func (p *routeSpyPlugin) ID() string    { return p.id }
func (p *routeSpyPlugin) Title() string { return p.id }
func (p *routeSpyPlugin) Info() purekit.PluginInfo {
	return purekit.PluginInfo{ID: p.id, Name: p.id, ModuleID: core.ModuleCapture}
}
func (p *routeSpyPlugin) Init(purekit.Host) error           { return nil }
func (p *routeSpyPlugin) Start() error                      { return nil }
func (p *routeSpyPlugin) Stop() error                       { return nil }
func (p *routeSpyPlugin) SettingsTab() *purekit.SettingsTab { return nil }
func (p *routeSpyPlugin) Hotkeys() []purekit.HotkeySpec     { return nil }
func (p *routeSpyPlugin) TrayItems() []purekit.TrayItemSpec { return nil }
func (p *routeSpyPlugin) CLICommands() []purekit.CLICommandSpec {
	if p.cmd == "" {
		return nil
	}
	return []purekit.CLICommandSpec{{
		Command: p.cmd,
		Execute: func(paths []string) {
			if len(paths) > 0 {
				p.executedPath = paths[0]
			}
		},
	}}
}
func (p *routeSpyPlugin) HasOpenWindows() bool       { return false }
func (p *routeSpyPlugin) ShouldStayInTray() bool     { return true }
func (p *routeSpyPlugin) IsBusyForGlobalHooks() bool { return false }
func (p *routeSpyPlugin) Features() []purekit.Feature {
	return nil
}
func (p *routeSpyPlugin) Matchers() []purekit.Matcher { return []purekit.Matcher{p} }
func (p *routeSpyPlugin) Match(ctx purekit.MatchContext) []purekit.MatchResult {
	p.matchCount++
	if p.featureID == "" || len(ctx.SelectedFiles) == 0 {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(ctx.SelectedFiles[0]))
	if (p.id == "purezip" && ext == ".zip") || (p.id == "purevideo" && ext == ".mp4") {
		return []purekit.MatchResult{{FeatureID: p.featureID, PluginID: p.id}}
	}
	return nil
}

func TestRouteLaunchSkipsUnrelatedPluginMatchers(t *testing.T) {
	paths := testHostPaths(t)
	shotSpy := &routeSpyPlugin{id: "pureshot"}
	imgSpy := &routeSpyPlugin{id: "pureimage", cmd: core.CmdOpenViewer}
	zipSpy := &routeSpyPlugin{id: "purezip", featureID: "purezip.open", cmd: core.CmdOpenZip}
	vidSpy := &routeSpyPlugin{id: "purevideo", featureID: "purevideo.open", cmd: core.CmdOpenVideo}

	app, err := NewApp(Options{
		Paths:    paths,
		Config:   config.Load(paths.Settings),
		Headless: true,
		Plugins:  []purekit.Plugin{shotSpy, imgSpy, zipSpy, vidSpy},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Shutdown()

	imgPath := filepath.Join(t.TempDir(), "sample.png")
	if !app.routeLaunch(core.LaunchRequest{HasCommand: true, Command: core.CmdOpenViewer, Paths: []string{imgPath}}) {
		t.Fatal("expected routeLaunch to handle CmdOpenViewer")
	}
	if imgSpy.executedPath != imgPath {
		t.Fatalf("expected pureimage executed %q, got %q", imgPath, imgSpy.executedPath)
	}
	if shotSpy.matchCount != 0 {
		t.Fatalf("expected pureshot matcher skipped when opening image, got %d calls", shotSpy.matchCount)
	}
	if zipSpy.matchCount != 1 || vidSpy.matchCount != 1 {
		t.Fatalf("expected only purezip and purevideo matchers checked once each, got zip=%d vid=%d", zipSpy.matchCount, vidSpy.matchCount)
	}

	zipPath := filepath.Join(t.TempDir(), "archive.zip")
	_ = app.routeLaunch(core.LaunchRequest{HasCommand: true, Command: core.CmdOpenViewer, Paths: []string{zipPath}})
	if zipSpy.executedPath != zipPath || shotSpy.matchCount != 0 {
		t.Fatalf("expected archive routed to purezip without touching pureshot, zipExecuted=%q shotMatch=%d", zipSpy.executedPath, shotSpy.matchCount)
	}
}

func TestHandleArgsCOMServerNoopAndHandleShellDropPaths(t *testing.T) {
	paths := testHostPaths(t)
	shotSpy := &routeSpyPlugin{id: "pureshot"}
	imgSpy := &routeSpyPlugin{id: "pureimage", cmd: core.CmdOpenViewer}
	zipSpy := &routeSpyPlugin{id: "purezip", featureID: "purezip.open", cmd: core.CmdOpenZip}
	vidSpy := &routeSpyPlugin{id: "purevideo", featureID: "purevideo.open", cmd: core.CmdOpenVideo}

	app, err := NewApp(Options{
		Paths:    paths,
		Config:   config.Load(paths.Settings),
		Headless: true,
		Plugins:  []purekit.Plugin{shotSpy, imgSpy, zipSpy, vidSpy},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Shutdown()

	app.HandleArgs([]string{"--background", "--com-server"})
	app.HandleArgs([]string{"-Embedding"})
	if imgSpy.executedPath != "" || zipSpy.executedPath != "" || vidSpy.executedPath != "" {
		t.Fatalf("expected bare COM server flags to be a no-op, got img=%q zip=%q vid=%q", imgSpy.executedPath, zipSpy.executedPath, vidSpy.executedPath)
	}

	imgPath := filepath.Join(t.TempDir(), "photo.png")
	app.HandleShellDropPaths([]string{"  ", imgPath})
	if imgSpy.executedPath != imgPath || shotSpy.matchCount != 0 {
		t.Fatalf("expected shell drop routed to pureimage without pureshot matching: img=%q shotMatch=%d", imgSpy.executedPath, shotSpy.matchCount)
	}

	zipPath := filepath.Join(t.TempDir(), "bundle.zip")
	app.HandleShellDropPaths([]string{zipPath})
	if zipSpy.executedPath != zipPath {
		t.Fatalf("expected shell drop zip routed to purezip, got %q", zipSpy.executedPath)
	}
}

func TestTrayDoubleClickDetectorAndOpensSettings(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.Start([]string{"--background"})

	t0 := time.Unix(1_700_000_000, 0)
	pos := core.Point{X: 1820, Y: 1056}
	maxInterval := 500 * time.Millisecond

	if a.handleTrayClickAt(t0, pos, maxInterval, 10, 10) {
		t.Fatal("first single click must not trigger double-click")
	}
	if a.settingsView != nil {
		t.Fatal("settingsView should still be nil after single click")
	}

	// Second click too far away must not trigger.
	if a.handleTrayClickAt(t0.Add(150*time.Millisecond), core.Point{X: pos.X + 40, Y: pos.Y}, maxInterval, 10, 10) {
		t.Fatal("click outside double-click distance must not trigger")
	}
	if a.settingsView != nil {
		t.Fatal("settingsView should still be nil after out-of-range click")
	}

	// Second click after timeout must not trigger.
	if a.handleTrayClickAt(t0.Add(800*time.Millisecond), pos, maxInterval, 10, 10) {
		t.Fatal("click after double-click timeout must not trigger")
	}
	if a.settingsView != nil {
		t.Fatal("settingsView should still be nil after timed-out click")
	}

	// Quick second click within distance and interval triggers Settings.
	if !a.handleTrayClickAt(t0.Add(1000*time.Millisecond), core.Point{X: pos.X + 4, Y: pos.Y - 3}, maxInterval, 10, 10) {
		t.Fatal("expected second click within interval and distance to open Settings")
	}
	if a.settingsView == nil {
		t.Fatal("expected settingsView to be created on tray double-click")
	}

	// Immediate third click should start a fresh click pair instead of re-firing.
	if a.handleTrayClickAt(t0.Add(1120*time.Millisecond), pos, maxInterval, 10, 10) {
		t.Fatal("rapid third click immediately after double-click should not trigger again")
	}
}

func TestComputeTrayMenuPhysicalBounds(t *testing.T) {
	t.Run("bottom_right_1080p_100pct", func(t *testing.T) {
		work := core.RectI{X: 0, Y: 0, W: 1920, H: 1032}
		phys, clampedH, scrollable := computeTrayMenuPhysicalBounds(core.Point{X: 1840, Y: 1055}, work, 1.0, 280, 320)
		if scrollable || clampedH != 320 {
			t.Fatalf("expected non-scrollable 320 DIP, got scrollable=%v clampedH=%d", scrollable, clampedH)
		}
		if phys.W != 280 || phys.H != 320 {
			t.Fatalf("unexpected physical size %+v", phys)
		}
		if phys.X < work.X || phys.X+phys.W > work.X+work.W || phys.Y < work.Y || phys.Y+phys.H > work.Y+work.H {
			t.Fatalf("menu %+v escaped work area %+v", phys, work)
		}
	})

	t.Run("high_dpi_4k_200pct", func(t *testing.T) {
		work := core.RectI{X: 0, Y: 0, W: 3840, H: 2064}
		phys, clampedH, scrollable := computeTrayMenuPhysicalBounds(core.Point{X: 3720, Y: 2110}, work, 2.0, 280, 320)
		if scrollable || clampedH != 320 {
			t.Fatalf("expected non-scrollable 320 DIP, got scrollable=%v clampedH=%d", scrollable, clampedH)
		}
		if phys.W != 560 || phys.H != 640 {
			t.Fatalf("expected 2.0x physical 560x640, got %+v", phys)
		}
		if phys.X < work.X || phys.X+phys.W > work.X+work.W || phys.Y < work.Y || phys.Y+phys.H > work.Y+work.H {
			t.Fatalf("4K menu %+v escaped work area %+v", phys, work)
		}
	})

	t.Run("resolution_shrink_clamps_and_scrolls", func(t *testing.T) {
		work := core.RectI{X: 0, Y: 0, W: 800, H: 540}
		phys, clampedH, scrollable := computeTrayMenuPhysicalBounds(core.Point{X: 760, Y: 570}, work, 1.5, 300, 480)
		if !scrollable || clampedH >= 480 {
			t.Fatalf("expected scrollable clamped menu on shrunk resolution, got scrollable=%v clampedH=%d", scrollable, clampedH)
		}
		if phys.X < work.X || phys.X+phys.W > work.X+work.W || phys.Y < work.Y || phys.Y+phys.H > work.Y+work.H {
			t.Fatalf("shrunk menu %+v escaped work area %+v", phys, work)
		}
	})

	t.Run("top_taskbar_flips_below_cursor", func(t *testing.T) {
		work := core.RectI{X: 0, Y: 48, W: 1920, H: 1032}
		phys, _, _ := computeTrayMenuPhysicalBounds(core.Point{X: 1800, Y: 20}, work, 1.0, 280, 320)
		if phys.Y < work.Y || phys.Y+phys.H > work.Y+work.H {
			t.Fatalf("top taskbar menu %+v escaped work area %+v", phys, work)
		}
	})

	t.Run("negative_multimonitor_coords", func(t *testing.T) {
		work := core.RectI{X: -1920, Y: 0, W: 1920, H: 1032}
		phys, _, _ := computeTrayMenuPhysicalBounds(core.Point{X: -120, Y: 1055}, work, 1.0, 280, 320)
		if phys.X < work.X || phys.X+phys.W > work.X+work.W || phys.Y < work.Y || phys.Y+phys.H > work.Y+work.H {
			t.Fatalf("negative monitor menu %+v escaped work area %+v", phys, work)
		}
	})
}

func TestTrayMenuEntriesParityAndInteraction(t *testing.T) {
	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.Start([]string{"--background"})

	entries := a.buildTrayEntries()
	items := a.buildTrayMenu().Items()
	if len(entries) != len(items) {
		t.Fatalf("entries len %d != native menu items len %d", len(entries), len(items))
	}
	for i := range entries {
		if entries[i].Separator {
			if items[i].Type != mygo.MenuItemSeparator {
				t.Fatalf("index %d: expected separator menu item, got type %v", i, items[i].Type)
			}
			continue
		}
		if entries[i].Label != items[i].Label ||
			entries[i].Accelerator != items[i].Accelerator ||
			entries[i].Checkbox != (items[i].Type == mygo.MenuItemCheckbox) ||
			entries[i].Checked != items[i].Checked ||
			entries[i].Disabled != items[i].Disabled {
			t.Fatalf("index %d mismatch: entry=%+v item=%+v", i, entries[i], items[i])
		}
	}

	// Opening headless tray menu and resetting on display change.
	a.showTrayMenu()
	if a.trayMenuView == nil || a.trayMenuView.closed {
		t.Fatal("expected trayMenuView to be open")
	}
	a.handleDisplayChange()
	if a.trayMenuView != nil {
		t.Fatal("expected handleDisplayChange to close open trayMenuView")
	}

	// Pressing Escape dismisses the menu.
	a.showTrayMenu()
	dipW, dipH := measureTrayMenuDIPSize(a.trayMenuView.entries)
	tt := ui.NewTester(a.trayMenuView.view, dipW, dipH)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.trayMenuView != nil {
		t.Fatal("expected Escape key to close trayMenuView")
	}

	// Clicking Settings closes menu and opens Settings.
	a.showTrayMenu()
	view := a.trayMenuView
	dipW, dipH = measureTrayMenuDIPSize(view.entries)
	tt = ui.NewTester(view.view, dipW, dipH)
	tt.Frame()
	settingsLabel := i18n.S("设置", "Settings")
	if err := tt.Click(settingsLabel); err != nil {
		t.Fatalf("click %q: %v", settingsLabel, err)
	}
	tt.Frame()
	if !view.closed || a.trayMenuView != nil {
		t.Fatal("expected clicking menu item to close tray menu")
	}
	if a.settingsView == nil {
		t.Fatal("expected clicking Settings tray entry to open Settings")
	}
}

func TestDynamicShortcutHintsAcrossTrayLauncherAndSettings(t *testing.T) {
	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	compiled := CompiledModules()
	a := testHostWithModules(t, compiled, nil, nil)
	a.Start([]string{"--background"})

	hc := a.HostConfig()
	hc.Launcher.MaxResults = 30
	if err := a.SaveHostConfig(hc); err != nil {
		t.Fatalf("SaveHostConfig initial MaxResults: %v", err)
	}

	a.ShowLauncher()
	if a.launcherView == nil {
		t.Fatal("expected headless launcherView created")
	}

	hc = a.HostConfig()
	hc.Launcher.Shortcut = "Alt+Q"
	hc.Hotkeys.Launcher = "Alt+Q"
	hc.Hotkeys.ShowHistory = "Alt+V"
	hc.Hotkeys.OpenMonitor = "Ctrl+Alt+M"
	hc.Hotkeys.OpenFind = "Ctrl+Alt+F"
	hc.Hotkeys.OpenTune = "Ctrl+Alt+T"
	hc.Hotkeys.CaptureRegion = "F2"
	if err := a.SaveHostConfig(hc); err != nil {
		t.Fatalf("SaveHostConfig: %v", err)
	}
	a.ReloadHotkeys()

	// 1. Tray entries & menu items reflect every custom shortcut.
	trayItems := a.buildTrayMenu().Items()
	checkTrayAccel := func(prefix, want string) {
		it := findMenuItem(trayItems, prefix)
		if it == nil {
			t.Fatalf("missing tray item %q", prefix)
		}
		if it.Accelerator != want {
			t.Fatalf("tray item %q accelerator = %q, want %q", prefix, it.Accelerator, want)
		}
	}
	checkTrayAccel("快捷启动器", "Alt+Q")
	if compiled.History {
		checkTrayAccel("剪贴板历史", "Alt+V")
	}
	if compiled.Monitor {
		checkTrayAccel("硬件与系统监控", "Ctrl+Alt+M")
	}
	if compiled.Find {
		checkTrayAccel("PureFind 极速搜索", "Ctrl+Alt+F")
	}
	if compiled.Tune {
		checkTrayAccel("PureTune 系统优化", "Ctrl+Alt+T")
	}
	if compiled.Capture {
		checkTrayAccel("区域截图", "F2")
	}

	// 2. Open Launcher refreshed on ReloadHotkeys().
	checkLauncherShortcut := func(id, want string) {
		for _, it := range a.launcherView.items {
			if it.ID == id {
				if it.Shortcut != want {
					t.Fatalf("launcher item %q shortcut = %q, want %q", id, it.Shortcut, want)
				}
				return
			}
		}
		t.Fatalf("launcher item %q not found", id)
	}
	if compiled.History {
		checkLauncherShortcut("pureclip.show", "Alt+V")
	}
	if compiled.Monitor {
		checkLauncherShortcut("puremonitor.open", "Ctrl+Alt+M")
	}
	if compiled.Find {
		checkLauncherShortcut("purefind.open", "Ctrl+Alt+F")
	}
	if compiled.Tune {
		checkLauncherShortcut("puretune.open", "Ctrl+Alt+T")
	}
	if compiled.Capture {
		checkLauncherShortcut("pureshot.region", "F2")
	}

	// 3. Quick Launcher Settings card tip reflects live shortcut in ZH & EN (no hardcoded Alt+Space).
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)
	zhTip := quickLauncherCardTip(a.HostConfig().Launcher.Shortcut)
	if !strings.Contains(zhTip, "Alt+Q") || strings.Contains(zhTip, "Alt+Space") {
		t.Fatalf("unexpected ZH launcher tip: %q", zhTip)
	}

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)
	enTip := quickLauncherCardTip(a.HostConfig().Launcher.Shortcut)
	if !strings.Contains(enTip, "Alt+Q") || strings.Contains(enTip, "Alt+Space") {
		t.Fatalf("unexpected EN launcher tip: %q", enTip)
	}
	if emptyTip := quickLauncherCardTip(""); strings.Contains(emptyTip, "Alt+Space") {
		t.Fatalf("empty shortcut tip should not reference Alt+Space: %q", emptyTip)
	}

	sv := newSettingsView(a, "general")
	foundLauncherHK := false
	for _, hk := range sv.hotkeys {
		if hk.spec.ID == "host.launcher" {
			foundLauncherHK = true
			if hk.draft != "Alt+Q" {
				t.Fatalf("settingsView host.launcher draft = %q, want Alt+Q", hk.draft)
			}
		}
	}
	if !foundLauncherHK {
		t.Fatal("missing host.launcher hotkey in settingsView")
	}

	tt := ui.NewTester(sv.view, 860, 640)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			if !tt.HasText("General & Appearance") || !tt.HasText("Quick Launcher") {
				t.Fatalf("vibrant=%v dark=%v: Settings general view did not render expected headings, texts=%v", vibrant, dark, tt.Texts())
			}
		}
	}

	tipT := ui.NewTester(func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		bg := pal.Bg
		if pal.Vibrant {
			bg = ui.Transparent
		}
		ui.Column(c).Fill().Background(bg).Padding(16).Children(func() {
			pureui.SettingCardTip(c, "Quick Launcher", quickLauncherCardTip(a.HostConfig().Launcher.Shortcut), pal, func() {})
		})
	}, 480, 240)
	for _, vibrant := range []bool{true, false} {
		tipT.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tipT.SetDark(dark)
			tipT.Advance(500 * time.Millisecond)
			r, ok := tipT.Find("Info")
			if !ok {
				t.Fatalf("vibrant=%v dark=%v: expected Info button in SettingCardTip, texts=%v", vibrant, dark, tipT.Texts())
			}
			tipT.Move(r.X+r.W/2, r.Y+r.H/2)
			tipT.Frame()
			if !tipT.HasText(enTip) || tipT.HasText("Alt+Space") {
				t.Fatalf("vibrant=%v dark=%v: expected hovered InfoTip %q without Alt+Space, info=%+v texts=%v", vibrant, dark, enTip, r, tipT.Texts())
			}
			tipT.Move(479, 239)
			tipT.Frame()
		}
	}

	// 4. TrayMenuView renders all updated accelerators cleanly.
	menuEntries := a.buildTrayEntries()
	mw, mh := measureTrayMenuDIPSize(menuEntries)
	mt := ui.NewTester(newTrayMenuView(a, menuEntries, false).view, mw, mh)
	mt.SetVibrancy(true)
	mt.SetDark(true)
	mt.Advance(500 * time.Millisecond)
	if !mt.HasText("Alt+Q") {
		t.Fatalf("expected Alt+Q rendered in trayMenuView, texts=%v", mt.Texts())
	}
	if compiled.Monitor && !mt.HasText("Ctrl+Alt+M") {
		t.Fatalf("expected Ctrl+Alt+M rendered in trayMenuView, texts=%v", mt.Texts())
	}
	if compiled.Find && !mt.HasText("Ctrl+Alt+F") {
		t.Fatalf("expected Ctrl+Alt+F rendered in trayMenuView, texts=%v", mt.Texts())
	}
	if compiled.Tune && !mt.HasText("Ctrl+Alt+T") {
		t.Fatalf("expected Ctrl+Alt+T rendered in trayMenuView, texts=%v", mt.Texts())
	}
}

type stubAsyncMatcher struct {
	hits []purekit.MatchResult
}

func (m *stubAsyncMatcher) ID() string    { return "stub.async" }
func (m *stubAsyncMatcher) Title() string { return "Stub Async" }
func (m *stubAsyncMatcher) Match(purekit.MatchContext) []purekit.MatchResult {
	return nil
}
func (m *stubAsyncMatcher) MatchAsync(_ context.Context, ctx purekit.MatchContext) []purekit.MatchResult {
	if strings.TrimSpace(ctx.Query) == "" {
		return nil
	}
	return m.hits
}

func TestLauncherAsyncMatcherAndPreScored(t *testing.T) {
	ran := false
	plug := &spyPlugin{
		id:  "stubasync",
		mod: core.ModuleFind,
		matcher: &stubAsyncMatcher{
			hits: []purekit.MatchResult{
				{
					FeatureID: "stubasync.pinyin_hit",
					PluginID:  "stubasync",
					Title:     "截图合集.png",
					Subtitle:  `D:\Media`,
					Score:     1650,
					PreScored: true,
					Badge:     "File",
					Execute: func(context.Context) error {
						ran = true
						return nil
					},
				},
			},
		},
	}
	paths := testHostPaths(t)
	logger, err := core.OpenLogger(paths.Logs, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logger.Close() })
	a, err := NewApp(Options{
		Paths:    paths,
		Config:   config.Load(paths.Settings),
		Logger:   logger,
		Headless: true,
		Plugins:  []purekit.Plugin{plug},
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(func() { a.Shutdown() })
	a.Start([]string{"--background"})

	// Query "jthj" does not substring-match "截图合集.png", so PreScored: true must keep it at Score 1650.
	items := a.QueryLauncher(purekit.MatchContext{Query: "jthj"})
	if len(items) == 0 || items[0].ID != "stubasync.pinyin_hit" || items[0].Score != 1650 {
		t.Fatalf("expected PreScored AsyncMatcher result first, got %+v", items)
	}

	lv := newLauncherView(a, purekit.MatchContext{})
	lv.query = "jthj"
	lv.refresh()
	if len(lv.items) == 0 || lv.items[0].ID != "stubasync.pinyin_hit" {
		t.Fatalf("expected headless launcherView refresh to include AsyncMatcher result, got %+v", lv.items)
	}
	lv.execute(0)
	if !ran || !lv.closed {
		t.Fatalf("expected item executed and launcher closed: ran=%v closed=%v", ran, lv.closed)
	}
}

func TestPeriodicMemoryTrimWhenOnlyMonitorBarResident(t *testing.T) {
	var winOpen atomic.Bool
	var hooksBusy atomic.Bool
	plug := &spyPlugin{
		id:         "puremonitor",
		mod:        core.ModuleMonitor,
		stayInTray: true,
		hasOpenFn:  winOpen.Load,
		busyFn:     hooksBusy.Load,
	}

	paths := testHostPaths(t)
	logger, err := core.OpenLogger(paths.Logs, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logger.Close() })

	a, err := NewApp(Options{
		Paths:    paths,
		Config:   config.Load(paths.Settings),
		Logger:   logger,
		Headless: true,
		Plugins:  []purekit.Plugin{plug},
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	var heapCalls, procCalls atomic.Int32
	a.trimHeapFn = func() { heapCalls.Add(1) }
	a.trimProcessFn = func() { procCalls.Add(1) }

	// Monitor bar / tray only: HasOpenWindows == false, ShouldStayInTray == true.
	if !a.ShouldStayInTray() || a.HasOpenWindows() || !a.canTrimIdleMemory() {
		t.Fatalf("unexpected monitor-only idle state: tray=%v open=%v canTrim=%v",
			a.ShouldStayInTray(), a.HasOpenWindows(), a.canTrimIdleMemory())
	}

	// Below thresholds: skip unnecessary GC on non-deep tick.
	if didHeap, didProc := a.runPeriodicMemoryTrimTick(1, 512<<10, 512<<10); didHeap || didProc {
		t.Fatalf("expected tick 1 below threshold to skip, got (%v, %v)", didHeap, didProc)
	}

	// Free heap above threshold triggers Go heap return even while monitor bar is active.
	if didHeap, didProc := a.runPeriodicMemoryTrimTick(2, 3<<20, 0); !didHeap || didProc {
		t.Fatalf("expected tick 2 heap trim, got (%v, %v)", didHeap, didProc)
	}
	// Garbage above threshold also triggers Go heap return.
	if didHeap, didProc := a.runPeriodicMemoryTrimTick(3, 0, 5<<20); !didHeap || didProc {
		t.Fatalf("expected tick 3 garbage trim, got (%v, %v)", didHeap, didProc)
	}
	// Every 5th tick triggers full working-set trim.
	if didHeap, didProc := a.runPeriodicMemoryTrimTick(5, 0, 0); didHeap || !didProc {
		t.Fatalf("expected tick 5 process trim, got (%v, %v)", didHeap, didProc)
	}
	if heapCalls.Load() != 2 || procCalls.Load() != 1 {
		t.Fatalf("unexpected trim counts: heap=%d proc=%d", heapCalls.Load(), procCalls.Load())
	}

	// Open dashboard/main window -> periodic trim must pause.
	winOpen.Store(true)
	if didHeap, didProc := a.runPeriodicMemoryTrimTick(5, 8<<20, 8<<20); didHeap || didProc {
		t.Fatalf("expected trim skipped while window open, got (%v, %v)", didHeap, didProc)
	}
	winOpen.Store(false)

	// Interactive capture/recording busy hooks -> periodic trim must pause.
	hooksBusy.Store(true)
	if didHeap, didProc := a.runPeriodicMemoryTrimTick(5, 8<<20, 8<<20); didHeap || didProc {
		t.Fatalf("expected trim skipped while hooks busy, got (%v, %v)", didHeap, didProc)
	}
	hooksBusy.Store(false)

	// Real readHeapTrimMetrics returns valid non-panicking readings.
	_, _ = readHeapTrimMetrics()

	// Shutdown stops periodic trim cleanly and blocks further ticks.
	a.Shutdown()
	if a.canTrimIdleMemory() {
		t.Fatal("expected canTrimIdleMemory() == false after Shutdown")
	}
	if didHeap, didProc := a.runPeriodicMemoryTrimTick(10, 8<<20, 8<<20); didHeap || didProc {
		t.Fatalf("expected trim skipped after Shutdown, got (%v, %v)", didHeap, didProc)
	}
}
