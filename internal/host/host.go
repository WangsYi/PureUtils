package host

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	"pureutils/pkg/purekit/storage"
	pureui "pureutils/pkg/purekit/ui"
)

var _ purekit.RichNotifier = (*App)(nil)

//go:embed icon.png
var iconPNG []byte

// Options configures a PureUtils plugin host instance.
type Options struct {
	Paths     core.Paths
	Config    *config.Manager
	Modules   core.ModuleConfig
	Logger    *core.Logger
	Headless  bool
	Clipboard clipboard.Service
	Plugins   []purekit.Plugin
	QuitFunc  func()
}

// App is the thin PureUtils host kernel that assembles enabled plugins,
// shared services (Config/Storage/Clipboard/Bus), tray, hotkeys, and Settings.
type App struct {
	paths    core.Paths
	log      *core.Logger
	headless bool

	cfgMgr   *config.Manager
	storeMgr *storage.Manager
	clip     clipboard.Service
	bus      *purekit.Bus

	compiled  core.ModuleConfig
	installed core.ModuleConfig
	custom    bool

	pluginMu    sync.RWMutex
	modules     core.ModuleConfig
	plugins     []purekit.Plugin
	pluginByID  map[string]purekit.Plugin
	cliHandlers map[core.Command]purekit.CLICommandSpec

	tray               *mygo.Tray
	trayWanted         atomic.Bool
	trayMu             sync.Mutex
	trayWatcher        *platform.TaskbarWatcher
	trayVerifyTimer    *time.Timer
	trayVerifyGen      uint64
	trayVerifyDelays   []time.Duration
	trayShellReadyFn   func() bool
	trayHealthyFn      func() bool
	trayRecreateFn     func() error
	trayMenuWin        *mygo.Window
	trayMenuView       *trayMenuView
	trayIconBadged     bool
	trayDblClick       trayDoubleClickDetector
	displayChangeOff   func()
	hotkeyMu           sync.RWMutex
	hotkeys            map[string]core.Gesture
	takeoverHotkeys    map[string]core.Gesture
	hotkeyErrs         map[core.Command]string
	hotkeyErrByID      map[string]string
	winTakeover        *platform.HotkeyTakeover
	registerShortcutFn func(acc string, fn func()) error

	hookMu       sync.Mutex
	hookSuppress map[string]bool

	settingsWin    *mygo.Window
	settingsView   *settingsView
	onboardingWin  *mygo.Window
	onboardingView *onboardingView
	notifs         *notificationCenter

	launcherWin         *mygo.Window
	launcherView        *launcherView
	apps                *appIndex
	launcherCtxProvider func() purekit.MatchContext
	launcherIdleMu      sync.Mutex
	launcherIdleTimer   *time.Timer

	updater    *Updater
	updateMu   sync.Mutex
	updateStop chan struct{}

	trimMu        sync.Mutex
	trimTimer     *time.Timer
	deepTrimTimer *time.Timer
	trimStop      chan struct{}
	trimHeapFn    func()
	trimProcessFn func()

	dropTarget   *platform.ShellDropTargetServer
	comIdleMu    sync.Mutex
	comIdleTimer *time.Timer

	quitHook     func()
	started      atomic.Bool
	shuttingDown atomic.Bool
}

var _ purekit.Host = (*App)(nil)

// NewApp constructs the host shell and initializes enabled plugins.
// Construction is strictly read-only on legacy settings/databases.
func NewApp(opts Options) (*App, error) {
	cfgMgr := opts.Config
	if cfgMgr == nil {
		cfgMgr = config.Load(opts.Paths.Settings)
	}
	storeMgr, err := storage.NewManager(opts.Paths.Home)
	if err != nil {
		return nil, fmt.Errorf("host: init storage manager: %w", err)
	}

	hc := cfgMgr.Host()
	if !opts.Headless {
		lang := i18n.SetPreference(hc.Appearance.Language)
		mygo.App.SetLocale(i18n.MyGoLocale(lang))
	} else if normPref := i18n.NormalizePref(hc.Appearance.Language); normPref != i18n.PrefAuto {
		i18n.SetPreference(normPref)
	}
	clipSvc := opts.Clipboard
	if clipSvc == nil && !opts.Headless {
		mgr, err := clipboard.NewWin32Manager(clipboard.ManagerOptions{
			Debounce:          time.Duration(hc.Advanced.DebounceMs) * time.Millisecond,
			SelfWriteSuppress: time.Duration(hc.Advanced.SelfWriteSuppressMs) * time.Millisecond,
			Log:               opts.Logger,
		})
		if err != nil {
			return nil, fmt.Errorf("host: init clipboard manager: %w", err)
		}
		clipSvc = mgr
	}

	compiled := CompiledModules()
	installed := opts.Modules
	if !compiled.Capture {
		installed.Capture = false
	}
	if !compiled.History {
		installed.History = false
	}
	if !compiled.Viewer {
		installed.Viewer = false
	}
	if !compiled.Zip {
		installed.Zip = false
	}
	if !compiled.Video {
		installed.Video = false
	}
	if !compiled.Monitor {
		installed.Monitor = false
	}
	if !compiled.Find {
		installed.Find = false
	}
	if !compiled.Tune {
		installed.Tune = false
	}
	active := installed
	if opts.Plugins == nil {
		active = applyDisabledModules(installed, hc)
	}

	a := &App{
		paths:           opts.Paths,
		log:             opts.Logger,
		headless:        opts.Headless,
		cfgMgr:          cfgMgr,
		storeMgr:        storeMgr,
		clip:            clipSvc,
		bus:             purekit.NewBus(),
		compiled:        compiled,
		installed:       installed,
		modules:         active,
		custom:          opts.Plugins != nil,
		pluginByID:      map[string]purekit.Plugin{},
		cliHandlers:     map[core.Command]purekit.CLICommandSpec{},
		hotkeys:         map[string]core.Gesture{},
		takeoverHotkeys: map[string]core.Gesture{},
		hotkeyErrs:      map[core.Command]string{},
		hotkeyErrByID:   map[string]string{},
		hookSuppress:    map[string]bool{},
		quitHook:        opts.QuitFunc,
	}
	a.notifs = newNotificationCenter(a)
	a.apps = newAppIndex(opts.Paths.Home, opts.Headless, a.clip, opts.Logger, func() {
		if cur := a.launcherView; cur != nil && !cur.closed {
			mygo.RunOnMain(func() {
				if lv := a.launcherView; lv != nil && !lv.closed {
					lv.refreshAppsAndInvalidate()
				}
			})
		}
	})

	var trayStatusMu sync.Mutex
	var lastTrayStatus UpdateStatus
	var lastTrayAutoInstall bool
	lastTrayPctBucket := -1
	a.updater = NewUpdater(UpdaterOptions{
		CurrentVersion: core.AppVersion,
		DataDir:        filepath.Join(opts.Paths.Home, "updates"),
		OnChange: func(snap UpdateSnapshot) {
			a.InvalidateSettings()
			pctBucket := -1
			if snap.Status == UpdateDownloading && snap.TotalBytes > 0 {
				pct := int((snap.DoneBytes * 100) / snap.TotalBytes)
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				pctBucket = pct / 5
			}
			trayStatusMu.Lock()
			statusChanged := snap.Status != lastTrayStatus
			autoChanged := snap.AutoInstall != lastTrayAutoInstall
			pctChanged := snap.Status == UpdateDownloading && pctBucket != lastTrayPctBucket
			if statusChanged || autoChanged || pctChanged {
				lastTrayStatus = snap.Status
				lastTrayAutoInstall = snap.AutoInstall
				lastTrayPctBucket = pctBucket
			}
			trayStatusMu.Unlock()
			if autoChanged || pctChanged || (statusChanged && (snap.Status == UpdateAvailable || snap.Status == UpdateDownloading ||
				snap.Status == UpdateReady || snap.Status == UpdateInstalling ||
				snap.Status == UpdateUpToDate || snap.Status == UpdateError || snap.Status == UpdateIdle)) {
				a.RebuildTray()
			}
		},
		OnNotify: func(title, body string) {
			a.NotifyRich(purekit.Notification{
				Title:       title,
				Body:        body,
				Kind:        purekit.NotifyInfo,
				Icon:        pureui.IconDownload,
				SettingsTab: "advanced",
			})
		},
		OnQuit:   a.Quit,
		Log:      opts.Logger,
	})

	var candidates []purekit.Plugin
	if opts.Plugins != nil {
		candidates = append(candidates, opts.Plugins...)
	} else {
		for _, f := range BuiltinPlugins() {
			if active.Enabled(f.ModuleID) && f.New != nil {
				candidates = append(candidates, f.New())
			}
		}
	}

	var initialized []purekit.Plugin
	for _, p := range candidates {
		if p == nil {
			continue
		}
		if err := p.Init(a); err != nil {
			for i := len(initialized) - 1; i >= 0; i-- {
				_ = initialized[i].Stop()
			}
			if opts.Clipboard == nil && a.clip != nil {
				a.clip.Close()
			}
			return nil, fmt.Errorf("host: init plugin %s: %w", p.ID(), err)
		}
		initialized = append(initialized, p)
		a.plugins = append(a.plugins, p)
		a.pluginByID[p.ID()] = p
		for _, spec := range p.CLICommands() {
			if spec.Command != "" {
				a.cliHandlers[spec.Command] = spec
			}
		}
	}
	return a, nil
}

// NewAppWithModules creates a host App for production startup from main.go.
func NewAppWithModules(paths core.Paths, cfgMgr *config.Manager, modules core.ModuleConfig, log *core.Logger) (*App, error) {
	return NewApp(Options{
		Paths:   paths,
		Config:  cfgMgr,
		Modules: modules,
		Logger:  log,
	})
}

func (a *App) Config(pluginID string) config.Section {
	return a.cfgMgr.Section(pluginID)
}

func (a *App) HostConfig() config.HostConfig {
	return a.cfgMgr.Host()
}

func (a *App) SaveHostConfig(cfg config.HostConfig) error {
	prevHC := a.cfgMgr.Host()
	if err := a.cfgMgr.SaveHost(cfg); err != nil {
		if a.log != nil {
			a.log.Errorf("保存设置失败: %v", err)
		}
		return err
	}
	hc := a.cfgMgr.Host()
	prevLang := i18n.Current()
	langChanged := false
	if !a.headless {
		nextLang := i18n.SetPreference(hc.Appearance.Language)
		langChanged = nextLang != prevLang
		mygo.App.SetLocale(i18n.MyGoLocale(nextLang))
	} else if normPref := i18n.NormalizePref(hc.Appearance.Language); normPref != i18n.PrefAuto {
		nextLang := i18n.SetPreference(normPref)
		langChanged = nextLang != prevLang
	}
	if a.clip != nil {
		a.clip.SetTimings(
			time.Duration(hc.Advanced.DebounceMs)*time.Millisecond,
			time.Duration(hc.Advanced.SelfWriteSuppressMs)*time.Millisecond,
		)
	}
	modulesChanged, modErr := a.applyPluginModules(hc)
	if !a.headless {
		mygo.Theme.SetSource(mygo.ThemeSource(hc.ThemeSource()))
		if !isIsolatedTestInstance() {
			a.ReloadHotkeys()
			startupChanged := hc.Advanced.RunOnStartup != prevHC.Advanced.RunOnStartup ||
				hc.Advanced.RunElevatedOnStartup != prevHC.Advanced.RunElevatedOnStartup
			if serr := a.applyStartupSetting(startupChanged); serr != nil {
				if hc.Advanced.RunElevatedOnStartup && !prevHC.Advanced.RunElevatedOnStartup {
					hc.Advanced.RunElevatedOnStartup = false
					_ = a.cfgMgr.SaveHost(hc)
				}
				if a.log != nil {
					a.log.Warnf("更新开机自启失败: %v", serr)
				}
				return serr
			}
		}
		if a.ShouldStayInTray() && a.tray == nil {
			a.createTray()
		} else if !a.ShouldStayInTray() && !a.HasOpenWindows() {
			a.Quit()
			return modErr
		}
	} else if modulesChanged {
		a.ReloadHotkeys()
	}
	if langChanged && a.settingsView != nil && !a.settingsView.closed && !a.settingsView.saving {
		if a.headless {
			a.settingsView.refreshForLanguageChange()
		} else {
			mygo.RunOnMain(func() {
				if a.settingsView != nil && !a.settingsView.closed {
					a.settingsView.refreshForLanguageChange()
				}
			})
		}
	}
	if (langChanged || modulesChanged) && a.onboardingView != nil {
		if a.headless {
			a.onboardingView.refreshForLanguageChange()
		} else {
			mygo.RunOnMain(func() {
				if a.onboardingView != nil {
					a.onboardingView.refreshForLanguageChange()
				}
			})
		}
	}
	a.RebuildTray()
	if a.log != nil {
		a.log.Infof("设置已保存")
	}
	return modErr
}

func applyDisabledModules(installed core.ModuleConfig, hc config.HostConfig) core.ModuleConfig {
	out := installed
	if hc.IsModuleDisabled(core.ModuleCapture) {
		out.Capture = false
	}
	if hc.IsModuleDisabled(core.ModuleRecord) {
		out.Record = false
	}
	if hc.IsModuleDisabled(core.ModuleHistory) {
		out.History = false
	}
	if hc.IsModuleDisabled(core.ModuleViewer) {
		out.Viewer = false
	}
	if hc.IsModuleDisabled(core.ModuleZip) {
		out.Zip = false
	}
	if hc.IsModuleDisabled(core.ModuleVideo) {
		out.Video = false
	}
	if hc.IsModuleDisabled(core.ModuleMonitor) {
		out.Monitor = false
	}
	if hc.IsModuleDisabled(core.ModuleFind) {
		out.Find = false
	}
	if hc.IsModuleDisabled(core.ModuleTune) {
		out.Tune = false
	}
	if hc.IsModuleDisabled(core.ModuleEdit) {
		out.Edit = false
	}
	return out
}

func (a *App) snapshotPlugins() []purekit.Plugin {
	a.pluginMu.RLock()
	plugins := a.plugins
	a.pluginMu.RUnlock()
	return plugins
}

func (a *App) applyPluginModules(hc config.HostConfig) (bool, error) {
	if a.custom {
		return false, nil
	}
	desired := applyDisabledModules(a.installed, hc)

	a.pluginMu.RLock()
	curActive := a.modules
	curPlugins := a.plugins
	a.pluginMu.RUnlock()
	if desired == curActive {
		return false, nil
	}

	var toStop []purekit.Plugin
	var kept []purekit.Plugin
	keptByID := map[string]purekit.Plugin{}
	for _, p := range curPlugins {
		mod := p.Info().ModuleID
		if mod != "" && !desired.Enabled(mod) {
			toStop = append(toStop, p)
			continue
		}
		kept = append(kept, p)
		keptByID[p.ID()] = p
	}

	if len(toStop) > 0 {
		keptCLI := make(map[core.Command]purekit.CLICommandSpec)
		for _, p := range kept {
			for _, spec := range p.CLICommands() {
				if spec.Command != "" {
					keptCLI[spec.Command] = spec
				}
			}
		}
		stoppedMods := curActive
		if !desired.Capture {
			stoppedMods.Capture = false
		}
		if !desired.Record {
			stoppedMods.Record = false
		}
		if !desired.History {
			stoppedMods.History = false
		}
		if !desired.Viewer {
			stoppedMods.Viewer = false
		}
		if !desired.Zip {
			stoppedMods.Zip = false
		}
		if !desired.Video {
			stoppedMods.Video = false
		}
		if !desired.Monitor {
			stoppedMods.Monitor = false
		}
		if !desired.Find {
			stoppedMods.Find = false
		}
		if !desired.Tune {
			stoppedMods.Tune = false
		}
		a.pluginMu.Lock()
		a.plugins = kept
		a.pluginByID = keptByID
		a.cliHandlers = keptCLI
		a.modules = stoppedMods
		a.pluginMu.Unlock()

		for i := len(toStop) - 1; i >= 0; i-- {
			p := toStop[i]
			if err := p.Stop(); err != nil && a.log != nil {
				a.log.Warnf("停用组件 %s 时出错: %v", p.ID(), err)
			} else if a.log != nil {
				a.log.Infof("已停用组件 %s", p.ID())
			}
		}
	}

	actualMods := desired
	nextByID := make(map[string]purekit.Plugin, len(keptByID))
	mapsCopy := func() {
		a.pluginMu.RLock()
		for k, v := range a.pluginByID {
			nextByID[k] = v
		}
		a.pluginMu.RUnlock()
	}
	mapsCopy()

	var firstErr error
	factories := BuiltinPlugins()
	for _, f := range factories {
		if !desired.Enabled(f.ModuleID) || f.New == nil {
			continue
		}
		if _, exists := nextByID[f.ID]; exists {
			continue
		}
		p := f.New()
		if p == nil {
			continue
		}
		if err := p.Init(a); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s", i18n.F("启用组件 %s 失败: %w", "Failed to enable module %s: %w", f.ID, err))
			}
			if a.log != nil {
				a.log.Errorf("热启用组件 %s Init 失败: %v", f.ID, err)
			}
			switch f.ModuleID {
			case core.ModuleCapture:
				actualMods.Capture = false
			case core.ModuleRecord:
				actualMods.Record = false
			case core.ModuleHistory:
				actualMods.History = false
			case core.ModuleViewer:
				actualMods.Viewer = false
			case core.ModuleZip:
				actualMods.Zip = false
			case core.ModuleVideo:
				actualMods.Video = false
			case core.ModuleMonitor:
				actualMods.Monitor = false
			case core.ModuleFind:
				actualMods.Find = false
			case core.ModuleTune:
				actualMods.Tune = false
			case core.ModuleEdit:
				actualMods.Edit = false
			}
			continue
		}
		if a.started.Load() {
			if err := p.Start(); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s", i18n.F("启动组件 %s 失败: %w", "Failed to start module %s: %w", p.ID(), err))
				}
				if a.log != nil {
					a.log.Errorf("热启用组件 %s Start 失败: %v", p.ID(), err)
				}
			}
		}
		nextByID[p.ID()] = p
		if a.log != nil {
			a.log.Infof("已启用组件 %s", p.ID())
		}
	}

	nextPlugins := make([]purekit.Plugin, 0, len(nextByID))
	added := make(map[string]bool, len(nextByID))
	for _, f := range factories {
		if p, ok := nextByID[f.ID]; ok {
			nextPlugins = append(nextPlugins, p)
			added[f.ID] = true
		}
	}
	for _, p := range curPlugins {
		if _, ok := nextByID[p.ID()]; ok && !added[p.ID()] {
			nextPlugins = append(nextPlugins, p)
			added[p.ID()] = true
		}
	}
	nextCLI := make(map[core.Command]purekit.CLICommandSpec)
	for _, p := range nextPlugins {
		for _, spec := range p.CLICommands() {
			if spec.Command != "" {
				nextCLI[spec.Command] = spec
			}
		}
	}

	a.pluginMu.Lock()
	a.plugins = nextPlugins
	a.pluginByID = nextByID
	a.cliHandlers = nextCLI
	a.modules = actualMods
	a.pluginMu.Unlock()

	return true, firstErr
}

func (a *App) Storage(pluginID string) storage.PluginStorage {
	return a.storeMgr.Plugin(pluginID)
}

func (a *App) Clipboard() clipboard.Service { return a.clip }
func (a *App) Bus() *purekit.Bus            { return a.bus }
func (a *App) Log() *core.Logger            { return a.log }
func (a *App) Headless() bool               { return a.headless }
func (a *App) Paths() core.Paths            { return a.paths }

func (a *App) Notify(title, body string) {
	a.NotifyRich(purekit.Notification{
		Title: title,
		Body:  body,
		Kind:  purekit.NotifyInfo,
	})
}

// NotifyRich displays an interactive in-app Windows 11 Mica toast notification
// instead of a system/OS toast, allowing direct file/folder opening on click.
func (a *App) NotifyRich(n purekit.Notification) {
	if a.notifs != nil {
		a.notifs.Show(n)
	}
}

func (a *App) ModuleEnabled(id core.ModuleID) bool {
	if a.custom {
		for _, p := range a.snapshotPlugins() {
			if p.Info().ModuleID == id {
				return true
			}
		}
		return false
	}
	return a.compiled.Enabled(id) && a.ActiveModules().Enabled(id)
}

func (a *App) ReloadHotkeys() {
	a.registerHotkeys()
	refreshLauncher := func() {
		if a.launcherView != nil && !a.launcherView.closed {
			a.launcherView.refresh()
			a.launcherView.invalidate()
		}
	}
	if a.headless {
		refreshLauncher()
		return
	}
	if !a.shuttingDown.Load() {
		mygo.RunOnMain(refreshLauncher)
	}
}

func (a *App) OpenSettings(tabID string) {
	if a.headless {
		a.ShowSettings(tabID)
		return
	}
	mygo.RunOnMain(func() { a.ShowSettings(tabID) })
}

// InvalidateSettings triggers a thread-safe repaint of the Settings window if open.
func (a *App) InvalidateSettings() {
	if a.headless || a.shuttingDown.Load() {
		return
	}
	mygo.RunOnMain(func() {
		if a.settingsView != nil && !a.settingsView.closed {
			a.settingsView.invalidate()
		}
	})
}

func (a *App) ExecuteCommand(cmd core.Command, paths ...string) {
	copied := append([]string(nil), paths...)
	if a.headless {
		a.dispatch(cmd, copied)
		return
	}
	mygo.RunOnMain(func() { a.dispatch(cmd, copied) })
}

func (a *App) HotkeyError(cmd core.Command) string {
	a.hotkeyMu.RLock()
	defer a.hotkeyMu.RUnlock()
	return a.hotkeyErrs[cmd]
}

// HotkeyErrorByID returns any registration error associated with a specific HotkeySpec ID.
func (a *App) HotkeyErrorByID(id string) string {
	a.hotkeyMu.RLock()
	defer a.hotkeyMu.RUnlock()
	return a.hotkeyErrByID[id]
}

func (a *App) SetGlobalHookSuppressed(source string, suppressed bool) {
	if source == "" {
		return
	}
	a.hookMu.Lock()
	if suppressed {
		a.hookSuppress[source] = true
	} else {
		delete(a.hookSuppress, source)
	}
	a.hookMu.Unlock()
}

func (a *App) IsGlobalHookSuppressed() bool {
	a.hookMu.Lock()
	busy := len(a.hookSuppress) > 0
	a.hookMu.Unlock()
	if busy {
		return true
	}
	for _, p := range a.snapshotPlugins() {
		if p.IsBusyForGlobalHooks() {
			return true
		}
	}
	return false
}

func (a *App) NotifyWindowClosed() {
	if !a.ShouldStayInTray() && !a.HasOpenWindows() {
		a.Quit()
		return
	}
	if !a.HasOpenWindows() {
		a.scheduleIdleMemoryTrim()
	}
}

const (
	idleTrimDelay            = 5 * time.Second
	idleDeepTrimDelay        = 45 * time.Second
	periodicHeapTrimInterval = 2 * time.Minute
	periodicDeepTrimEvery    = 5
	periodicFreeHeapMinBytes = uint64(2 << 20)
	periodicGarbageMinBytes  = uint64(4 << 20)
)

func (a *App) canTrimIdleMemory() bool {
	return !a.shuttingDown.Load() && !a.HasOpenWindows() && !a.IsGlobalHookSuppressed()
}

func (a *App) doTrimHeap() {
	fn := a.trimHeapFn
	if fn == nil {
		fn = platform.TrimWorkingSet
	}
	fn()
}

func (a *App) doTrimProcess() {
	fn := a.trimProcessFn
	if fn == nil {
		fn = platform.TrimProcessWorkingSet
	}
	fn()
}

func readHeapTrimMetrics() (freeBytes, garbageBytes uint64) {
	samples := [3]metrics.Sample{
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/heap/live:bytes"},
	}
	metrics.Read(samples[:])
	if samples[0].Value.Kind() == metrics.KindUint64 {
		freeBytes = samples[0].Value.Uint64()
	}
	var objBytes, liveBytes uint64
	if samples[1].Value.Kind() == metrics.KindUint64 {
		objBytes = samples[1].Value.Uint64()
	}
	if samples[2].Value.Kind() == metrics.KindUint64 {
		liveBytes = samples[2].Value.Uint64()
	}
	if objBytes > liveBytes {
		garbageBytes = objBytes - liveBytes
	}
	return freeBytes, garbageBytes
}

func (a *App) runPeriodicMemoryTrimTick(tick int, freeBytes, garbageBytes uint64) (didHeap, didProcess bool) {
	if !a.canTrimIdleMemory() {
		return false, false
	}
	if tick > 0 && tick%periodicDeepTrimEvery == 0 {
		a.doTrimProcess()
		return false, true
	}
	if freeBytes >= periodicFreeHeapMinBytes || garbageBytes >= periodicGarbageMinBytes {
		a.doTrimHeap()
		return true, false
	}
	return false, false
}

func (a *App) startPeriodicMemoryTrim() {
	if a.headless || a.shuttingDown.Load() {
		return
	}
	a.trimMu.Lock()
	if a.trimStop != nil {
		a.trimMu.Unlock()
		return
	}
	stop := make(chan struct{})
	a.trimStop = stop
	a.trimMu.Unlock()

	go func() {
		ticker := time.NewTicker(periodicHeapTrimInterval)
		defer ticker.Stop()
		tick := 0
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				tick++
				if !a.canTrimIdleMemory() {
					continue
				}
				freeBytes, garbageBytes := readHeapTrimMetrics()
				a.runPeriodicMemoryTrimTick(tick, freeBytes, garbageBytes)
			}
		}
	}()
}

func (a *App) stopPeriodicMemoryTrim() {
	a.trimMu.Lock()
	if a.trimTimer != nil {
		a.trimTimer.Stop()
		a.trimTimer = nil
	}
	if a.deepTrimTimer != nil {
		a.deepTrimTimer.Stop()
		a.deepTrimTimer = nil
	}
	if a.trimStop != nil {
		close(a.trimStop)
		a.trimStop = nil
	}
	a.trimMu.Unlock()
}

func (a *App) scheduleIdleMemoryTrim() {
	if a.headless || a.shuttingDown.Load() {
		return
	}
	a.trimMu.Lock()
	if a.trimTimer != nil {
		a.trimTimer.Stop()
	}
	if a.deepTrimTimer != nil {
		a.deepTrimTimer.Stop()
	}
	a.trimTimer = time.AfterFunc(idleTrimDelay, func() {
		if !a.canTrimIdleMemory() {
			return
		}
		a.doTrimHeap()
	})
	a.deepTrimTimer = time.AfterFunc(idleDeepTrimDelay, func() {
		if !a.canTrimIdleMemory() {
			return
		}
		a.doTrimProcess()
	})
	a.trimMu.Unlock()
}

// Plugins returns a shallow copy of active plugins in registration order.
func (a *App) Plugins() []purekit.Plugin {
	return append([]purekit.Plugin(nil), a.snapshotPlugins()...)
}

// PluginByID returns the initialized plugin matching id, if active.
func (a *App) PluginByID(id string) purekit.Plugin {
	a.pluginMu.RLock()
	p := a.pluginByID[id]
	a.pluginMu.RUnlock()
	return p
}

// InstalledModules returns the install-time module flags clamped by compiled modules.
func (a *App) InstalledModules() core.ModuleConfig { return a.installed }

// ActiveModules returns the currently enabled module configuration.
func (a *App) ActiveModules() core.ModuleConfig {
	a.pluginMu.RLock()
	m := a.modules
	a.pluginMu.RUnlock()
	return m
}

// CompiledModules returns the compile-time compiled module flags.
func (a *App) CompiledModules() core.ModuleConfig { return a.compiled }

// ShouldStayInTray reports whether closing all windows keeps the host resident in tray.
func (a *App) ShouldStayInTray() bool {
	for _, p := range a.snapshotPlugins() {
		if p.ShouldStayInTray() {
			return true
		}
	}
	return false
}

// HasOpenWindows reports whether the host or any active plugin currently has an open window.
func (a *App) HasOpenWindows() bool {
	if a.settingsWin != nil || a.onboardingWin != nil {
		return true
	}
	if a.launcherWin != nil && !a.launcherWin.IsDestroyed() && a.launcherWin.IsVisible() {
		return true
	}
	for _, p := range a.snapshotPlugins() {
		if p.HasOpenWindows() {
			return true
		}
	}
	return false
}

// Start boots active plugins, hotkeys, tray, and initial command-line launch action.
func (a *App) Start(args []string) {
	startAt := time.Now()
	if a.log != nil {
		a.log.Infof("PureUtils 启动，数据目录 %s，模块 shot=%v record=%v clip=%v image=%v video=%v zip=%v monitor=%v find=%v tune=%v edit=%v",
			a.paths.Home,
			a.ModuleEnabled(core.ModuleCapture),
			a.ModuleEnabled(core.ModuleRecord),
			a.ModuleEnabled(core.ModuleHistory),
			a.ModuleEnabled(core.ModuleViewer),
			a.ModuleEnabled(core.ModuleVideo),
			a.ModuleEnabled(core.ModuleZip),
			a.ModuleEnabled(core.ModuleMonitor),
			a.ModuleEnabled(core.ModuleFind),
			a.ModuleEnabled(core.ModuleTune),
			a.ModuleEnabled(core.ModuleEdit),
		)
	}

	for _, p := range a.snapshotPlugins() {
		pt := time.Now()
		if err := p.Start(); err != nil && a.log != nil {
			a.log.Errorf("插件 %s 启动失败: %v", p.ID(), err)
		}
		if elapsed := time.Since(pt); elapsed >= 500*time.Millisecond && a.log != nil {
			a.log.Warnf("插件 %s 启动较慢: %v", p.ID(), elapsed.Round(time.Millisecond))
		}
	}
	a.started.Store(true)
	if !a.headless && !isIsolatedTestInstance() && a.ModuleEnabled(core.ModuleViewer) {
		a.startShellDropTarget()
	}

	req := core.ParseArgs(args)
	if !a.headless {
		if !isIsolatedTestInstance() {
			a.registerHotkeys()
			if a.apps != nil {
				a.apps.Start()
			}
		}
		if a.ShouldStayInTray() || (req.Background && !req.COMServer) {
			a.createTray()
		}
		if !isIsolatedTestInstance() {
			a.startPeriodicMemoryTrim()
			go func() {
				if a.shuttingDown.Load() {
					return
				}
				_ = a.applyStartupSetting(false)
			}()
			if a.updater != nil {
				go a.updater.CleanupOldDownloads()
				a.startUpdateScheduler()
			}
		}
	}
	if elapsed := time.Since(startAt); elapsed >= time.Second && a.log != nil {
		a.log.Warnf("PureUtils 主线程启动阶段较慢: %v", elapsed.Round(time.Millisecond))
	}

	switch {
	case a.routeLaunch(req):
	case req.HasCommand && req.Command == core.CmdShowOnboarding && req.OnboardingStep != "":
		a.ShowOnboardingStep(req.OnboardingStep)
	case req.HasCommand:
		a.ExecuteCommand(req.Command)
	case !a.headless && !isIsolatedTestInstance() && a.shouldAutoShowOnboarding(req):
		a.ShowOnboarding()
	case !req.Background && !a.ShouldStayInTray():
		switch {
		case a.ModuleEnabled(core.ModuleViewer):
			a.ExecuteCommand(core.CmdOpenViewer)
		case a.ModuleEnabled(core.ModuleVideo):
			a.ExecuteCommand(core.CmdOpenVideo)
		case a.ModuleEnabled(core.ModuleZip):
			a.ExecuteCommand(core.CmdOpenZip)
		case a.ModuleEnabled(core.ModuleMonitor):
			a.ExecuteCommand(core.CmdOpenMonitor)
		case a.ModuleEnabled(core.ModuleFind):
			a.ExecuteCommand(core.CmdOpenFind)
		case a.ModuleEnabled(core.ModuleTune):
			a.ExecuteCommand(core.CmdOpenTune)
		case a.ModuleEnabled(core.ModuleEdit):
			a.ExecuteCommand(core.CmdOpenEdit)
		case len(a.snapshotPlugins()) == 0:
			a.ExecuteCommand(core.CmdShowSettings)
		}
	}
	if (req.Background || a.ShouldStayInTray()) && !a.HasOpenWindows() {
		a.scheduleIdleMemoryTrim()
	}
	if req.COMServer && !a.ShouldStayInTray() && !a.HasOpenWindows() {
		a.scheduleCOMIdleExit()
	}
}

func (a *App) startShellDropTarget() {
	if a.dropTarget != nil {
		return
	}
	srv, err := platform.StartShellDropTarget(platform.PureImageDropTargetCLSID, func(paths []string) {
		if len(paths) == 0 || a.shuttingDown.Load() {
			return
		}
		copied := append([]string(nil), paths...)
		mygo.RunOnMain(func() {
			a.HandleShellDropPaths(copied)
		})
	})
	if err != nil {
		if a.log != nil {
			a.log.Warnf("启动 Shell DropTarget COM 服务失败: %v", err)
		}
		return
	}
	a.dropTarget = srv
	if a.log != nil {
		a.log.Infof("Shell DropTarget COM 服务已就绪: %s", platform.PureImageDropTargetCLSID)
	}
}

func (a *App) stopCOMIdleTimer() {
	a.comIdleMu.Lock()
	if a.comIdleTimer != nil {
		a.comIdleTimer.Stop()
		a.comIdleTimer = nil
	}
	a.comIdleMu.Unlock()
}

func (a *App) scheduleCOMIdleExit() {
	if a.headless || a.shuttingDown.Load() {
		return
	}
	a.comIdleMu.Lock()
	if a.comIdleTimer != nil {
		a.comIdleTimer.Stop()
	}
	a.comIdleTimer = time.AfterFunc(15*time.Second, func() {
		if a.shuttingDown.Load() {
			return
		}
		mygo.RunOnMain(func() {
			if !a.shuttingDown.Load() && !a.ShouldStayInTray() && !a.HasOpenWindows() {
				a.Quit()
			}
		})
	})
	a.comIdleMu.Unlock()
}

// HandleShellDropPaths opens files delivered directly via Windows Shell COM DropTarget.
func (a *App) HandleShellDropPaths(paths []string) {
	cleaned := make([]string, 0, len(paths))
	for _, p := range paths {
		if s := strings.TrimSpace(p); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 || a.shuttingDown.Load() {
		return
	}
	a.stopCOMIdleTimer()
	if a.log != nil {
		a.log.Infof("收到 Shell DropTarget 打开请求: files=%d", len(cleaned))
	}
	_ = a.routeLaunch(core.LaunchRequest{
		Command:    core.CmdOpenViewer,
		HasCommand: true,
		Paths:      cleaned,
		ViewPath:   cleaned[0],
	})
}

// HandleArgs dispatches a second-instance command line.
func (a *App) HandleArgs(args []string) {
	if !a.headless && a.trayWanted.Load() {
		a.scheduleTrayVerify(500 * time.Millisecond)
	}
	req := core.ParseArgs(args)
	if req.COMServer && !req.HasCommand && len(req.Paths) == 0 {
		return
	}
	a.stopCOMIdleTimer()
	if a.log != nil {
		a.log.Infof("收到外部启动命令: argc=%d cmd=%s", len(args), req.Command)
	}
	switch {
	case a.routeLaunch(req):
	case req.HasCommand && req.Command == core.CmdShowOnboarding && req.OnboardingStep != "":
		a.ShowOnboardingStep(req.OnboardingStep)
	case req.HasCommand:
		a.ExecuteCommand(req.Command)
	case a.ModuleEnabled(core.ModuleHistory):
		a.ExecuteCommand(core.CmdShowHistory)
	case a.ModuleEnabled(core.ModuleViewer):
		a.ExecuteCommand(core.CmdOpenViewer)
	case a.ModuleEnabled(core.ModuleVideo):
		a.ExecuteCommand(core.CmdOpenVideo)
	case a.ModuleEnabled(core.ModuleZip):
		a.ExecuteCommand(core.CmdOpenZip)
	case a.ModuleEnabled(core.ModuleMonitor):
		a.ExecuteCommand(core.CmdOpenMonitor)
	case a.ModuleEnabled(core.ModuleFind):
		a.ExecuteCommand(core.CmdOpenFind)
	case a.ModuleEnabled(core.ModuleTune):
		a.ExecuteCommand(core.CmdOpenTune)
	case a.ModuleEnabled(core.ModuleEdit):
		a.ExecuteCommand(core.CmdOpenEdit)
	default:
		a.ExecuteCommand(core.CmdShowSettings)
	}
}

func (a *App) routeLaunch(req core.LaunchRequest) bool {
	if !req.HasCommand || !req.Command.TakesPaths() {
		return false
	}
	dispatchPaths := append([]string(nil), req.Paths...)
	if req.Command == core.CmdOpenViewer && len(req.Paths) > 0 {
		if a.isArchiveByMatchers(req.Paths[0]) {
			a.pluginMu.RLock()
			_, hasZip := a.cliHandlers[core.CmdOpenZip]
			a.pluginMu.RUnlock()
			if hasZip {
				a.dispatch(core.CmdOpenZip, dispatchPaths)
				return true
			}
		}
		if a.isVideoByMatchers(req.Paths[0]) {
			a.pluginMu.RLock()
			_, hasVideo := a.cliHandlers[core.CmdOpenVideo]
			a.pluginMu.RUnlock()
			if hasVideo {
				a.dispatch(core.CmdOpenVideo, dispatchPaths)
				return true
			}
		}
		if !a.isImageByMatchers(req.Paths[0]) && a.isTextEditByMatchers(req.Paths[0]) {
			a.pluginMu.RLock()
			_, hasEdit := a.cliHandlers[core.CmdOpenEdit]
			a.pluginMu.RUnlock()
			if hasEdit {
				a.dispatch(core.CmdOpenEdit, dispatchPaths)
				return true
			}
		}
	}
	a.pluginMu.RLock()
	spec, ok := a.cliHandlers[req.Command]
	a.pluginMu.RUnlock()
	if ok && spec.Execute != nil {
		a.dispatch(req.Command, dispatchPaths)
		return true
	}
	if a.log != nil {
		a.log.Warnf("命令 %s 所属插件未启用或未编译", req.Command)
	}
	if !a.headless {
		a.NotifyRich(purekit.Notification{
			Title:       i18n.S("功能组件未启用", "Module Disabled"),
			Body:        i18n.F("命令 %s 对应的组件当前未启用，可在「设置 → 高级」中开启。", "The module for command %s is currently disabled. Enable it in Settings → Advanced.", req.Command),
			Kind:        purekit.NotifyWarning,
			Icon:        pureui.IconAlertCircle,
			SettingsTab: "advanced",
		})
	}
	return true
}

func (a *App) isImageByMatchers(path string) bool {
	return a.matchFeatureByPath("pureimage", path, "pureimage.open")
}

func (a *App) isVideoByMatchers(path string) bool {
	return a.matchFeatureByPath("purevideo", path, "purevideo.open")
}

func (a *App) isArchiveByMatchers(path string) bool {
	return a.matchFeatureByPath("purezip", path, "purezip.open")
}

func (a *App) isTextEditByMatchers(path string) bool {
	return a.matchFeatureByPath("pureedit", path, "pureedit.open")
}

func (a *App) matchFeatureByPath(pluginID, path, featureID string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	p := a.PluginByID(pluginID)
	if p == nil {
		return false
	}
	ctx := purekit.MatchContext{SelectedFiles: []string{path}}
	for _, m := range p.Matchers() {
		for _, res := range m.Match(ctx) {
			if res.FeatureID == featureID {
				return true
			}
		}
	}
	return false
}

func (a *App) dispatch(cmd core.Command, paths []string) {
	if a.shuttingDown.Load() {
		return
	}
	if a.log != nil {
		a.log.Infof("执行命令: %s (paths=%d)", cmd, len(paths))
	}
	trace := core.BeginPerf()
	defer core.EndPerf("cmd."+string(cmd), trace)

	switch cmd {
	case core.CmdOpenLauncher:
		a.ToggleLauncher()
		return
	case core.CmdShowSettings:
		a.ShowSettings("")
		return
	case core.CmdShowOnboarding:
		a.ShowOnboarding()
		return
	case core.CmdCheckUpdate:
		a.ShowSettings("advanced")
		a.CheckForUpdates(true)
		return
	case core.CmdPerfReport:
		if report := core.PerfReport(); report != "" && a.log != nil {
			a.log.Infof("\n%s", report)
		}
		return
	case core.CmdExit:
		a.Quit()
		return
	}

	a.pluginMu.RLock()
	spec, ok := a.cliHandlers[cmd]
	a.pluginMu.RUnlock()
	if ok && spec.Execute != nil {
		spec.Execute(paths)
	}
}

func isIsolatedTestInstance() bool {
	return strings.TrimSpace(os.Getenv("PUREUTILS_INSTANCE_ID")) != ""
}

// IsElevated reports whether the host process currently runs with administrator privileges.
func (a *App) IsElevated() bool {
	if a.headless {
		return false
	}
	return platform.IsElevated()
}

func sanitizeOnboardingStepID(stepID string) string {
	stepID = strings.TrimSpace(stepID)
	if stepID == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(stepID); i++ {
		ch := stepID[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func buildElevatedRelaunchArgs(pid int, extraArgs string) string {
	extraArgs = strings.TrimSpace(extraArgs)
	if extraArgs == "" {
		return fmt.Sprintf("--wait-pid %d", pid)
	}
	return fmt.Sprintf("--wait-pid %d %s", pid, extraArgs)
}

func (a *App) relaunchAsAdmin(extraArgs string, launch func(string) error, quit func()) error {
	if launch == nil {
		launch = platform.RelaunchElevated
	}
	if quit == nil {
		quit = a.Quit
	}
	if err := launch(buildElevatedRelaunchArgs(os.Getpid(), extraArgs)); err != nil {
		if a.log != nil {
			a.log.Warnf("以管理员身份重启失败: %v", err)
		}
		if errors.Is(err, platform.ErrElevationCanceled) {
			return errors.New(i18n.S("用户取消了管理员权限授权", "Administrator elevation was canceled"))
		}
		return err
	}
	if a.log != nil {
		a.log.Infof("正在以管理员身份重启 PureUtils")
	}
	quit()
	return nil
}

// RestartAsAdmin prompts UAC elevation to relaunch PureUtils with administrator privileges.
func (a *App) RestartAsAdmin() error {
	if a.headless || platform.IsElevated() {
		return nil
	}
	return a.relaunchAsAdmin("--settings", platform.RelaunchElevated, a.Quit)
}

// RestartAsAdminToOnboarding saves pending onboarding drafts and relaunches elevated back to stepID.
func (a *App) RestartAsAdminToOnboarding(stepID string) error {
	if v := a.onboardingView; v != nil {
		v.flushDirtyPathDrafts()
	}
	if a.headless || platform.IsElevated() {
		return nil
	}
	extra := "--onboarding"
	if clean := sanitizeOnboardingStepID(stepID); clean != "" {
		extra = "--onboarding=" + clean
	}
	v := a.onboardingView
	if v != nil {
		v.setSkipCompleteOnClose(true)
	}
	if err := a.relaunchAsAdmin(extra, platform.RelaunchElevated, a.Quit); err != nil {
		if v != nil {
			v.setSkipCompleteOnClose(false)
		}
		return err
	}
	return nil
}

func (a *App) applyStartupSetting(interactive bool) error {
	hc := a.HostConfig()
	args := ""
	if !a.ModuleEnabled(core.ModuleCapture) && !a.ModuleEnabled(core.ModuleRecord) && !a.ModuleEnabled(core.ModuleHistory) && !a.ModuleEnabled(core.ModuleFind) &&
		(a.ModuleEnabled(core.ModuleViewer) || a.ModuleEnabled(core.ModuleVideo) || a.ModuleEnabled(core.ModuleZip) || a.ModuleEnabled(core.ModuleMonitor) || a.ModuleEnabled(core.ModuleTune) || a.ModuleEnabled(core.ModuleEdit)) {
		args = "--background"
	}
	if hc.Advanced.RunOnStartup && hc.Advanced.RunElevatedOnStartup {
		if err := platform.SetElevatedRunOnStartupWithArgs(true, args, interactive); err != nil {
			if a.log != nil {
				a.log.Warnf("更新管理员开机自启失败: %v", err)
			}
			if errors.Is(err, platform.ErrElevationCanceled) {
				return errors.New(i18n.S("需要管理员权限配置计划任务（已取消）", "Administrator approval is required for elevated startup (canceled)"))
			}
			return err
		}
		return nil
	}
	var firstErr error
	if err := platform.SetElevatedRunOnStartupWithArgs(false, "", interactive); err != nil {
		if a.log != nil {
			a.log.Warnf("清理管理员开机自启计划任务失败: %v", err)
		}
		if errors.Is(err, platform.ErrElevationCanceled) {
			firstErr = errors.New(i18n.S("需要管理员权限移除计划任务（已取消）", "Administrator approval is required to remove the elevated task (canceled)"))
		} else {
			firstErr = err
		}
	}
	if err := platform.SetRunOnStartupWithArgs(hc.Advanced.RunOnStartup, args); err != nil {
		if a.log != nil {
			a.log.Warnf("更新开机自启失败: %v", err)
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Updater returns the host self-updater instance.
func (a *App) Updater() *Updater { return a.updater }

// CheckForUpdates starts an asynchronous release check using saved update settings.
func (a *App) CheckForUpdates(manual bool) {
	a.CheckForUpdatesWithConfig(a.HostConfig().Update, manual)
}

// CheckForUpdatesWithConfig starts an asynchronous release check using uc.
func (a *App) CheckForUpdatesWithConfig(uc config.UpdateConfig, manual bool) {
	if a.updater == nil || a.shuttingDown.Load() {
		return
	}
	a.updater.StartCheck(uc, manual)
}

// DownloadUpdate starts downloading the discovered release using configured mirror settings.
func (a *App) DownloadUpdate() {
	if a.updater == nil || a.shuttingDown.Load() {
		return
	}
	a.updater.StartDownload(a.HostConfig().Update.DownloadSource)
}

// CancelUpdateDownload aborts an active update download.
func (a *App) CancelUpdateDownload() {
	if a.updater != nil {
		a.updater.CancelDownload()
	}
}

// InstallUpdate launches the downloaded installer and exits cleanly.
func (a *App) InstallUpdate() error {
	if a.updater == nil {
		return fmt.Errorf("%s", i18n.S("更新器未初始化", "Updater is not initialized"))
	}
	return a.updater.InstallAndRestart()
}

// UpdateAndRestart initiates a one-click update and restart from the tray menu:
// ready updates install immediately, available updates download and auto-install,
// and in-flight downloads arm auto-install (or open Settings if already armed).
func (a *App) UpdateAndRestart() {
	if a.updater == nil || a.shuttingDown.Load() {
		a.OpenSettings("advanced")
		return
	}
	snap := a.updater.Snapshot()
	tag := ""
	if snap.Release != nil {
		tag = snap.Release.TagName
	}
	switch snap.Status {
	case UpdateReady:
		if err := a.InstallUpdate(); err != nil {
			if a.log != nil {
				a.log.Errorf("托盘一键更新启动失败: %v", err)
			}
			a.NotifyRich(purekit.Notification{
				Title:       i18n.S("安装更新失败", "Failed to Install Update"),
				Body:        err.Error(),
				Kind:        purekit.NotifyError,
				Icon:        pureui.IconDownload,
				SettingsTab: "advanced",
			})
		}
	case UpdateAvailable:
		a.updater.StartDownloadAndInstall(a.HostConfig().Update.DownloadSource)
		a.NotifyRich(purekit.Notification{
			Title:       i18n.F("正在更新至 %s", "Updating to %s", tag),
			Body:        i18n.S("下载完成后将自动安装并重启。", "PureUtils will install and restart automatically when ready."),
			Kind:        purekit.NotifyInfo,
			Icon:        pureui.IconDownload,
			SettingsTab: "advanced",
		})
	case UpdateDownloading:
		if !snap.AutoInstall {
			a.updater.StartDownloadAndInstall(a.HostConfig().Update.DownloadSource)
			a.NotifyRich(purekit.Notification{
				Title:       i18n.F("正在更新至 %s", "Updating to %s", tag),
				Body:        i18n.S("下载完成后将自动安装并重启。", "Will install and restart automatically once download completes."),
				Kind:        purekit.NotifyInfo,
				Icon:        pureui.IconDownload,
				SettingsTab: "advanced",
			})
			return
		}
		a.OpenSettings("advanced")
	default:
		a.OpenSettings("advanced")
	}
}

// SkipUpdateVersion records ver so background notifications ignore it until a newer tag appears.
func (a *App) SkipUpdateVersion(ver string) error {
	hc := a.HostConfig()
	hc.Update.SkippedVersion = strings.TrimSpace(ver)
	err := a.SaveHostConfig(hc)
	if err == nil {
		a.RebuildTray()
	}
	return err
}

func (a *App) startUpdateScheduler() {
	a.updateMu.Lock()
	if a.updateStop != nil {
		close(a.updateStop)
	}
	stop := make(chan struct{})
	a.updateStop = stop
	a.updateMu.Unlock()

	go func() {
		initTimer := time.NewTimer(10 * time.Second)
		defer initTimer.Stop()
		select {
		case <-stop:
			return
		case <-initTimer.C:
		}
		a.maybeRunAutoUpdateCheck()

		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.maybeRunAutoUpdateCheck()
			}
		}
	}()
}

func (a *App) maybeRunAutoUpdateCheck() {
	if a.updater == nil || a.shuttingDown.Load() {
		return
	}
	uc := a.HostConfig().Update
	if !uc.AutoCheck {
		return
	}
	interval := time.Duration(uc.CheckIntervalHours) * time.Hour
	if a.updater.ShouldAutoCheck(interval, time.Now()) {
		a.updater.StartCheck(uc, false)
	}
}

func (a *App) stopUpdateScheduler() {
	a.updateMu.Lock()
	if a.updateStop != nil {
		close(a.updateStop)
		a.updateStop = nil
	}
	a.updateMu.Unlock()
	if a.updater != nil {
		a.updater.Stop()
	}
}

// Quit exits the application loop (or invokes test QuitFunc).
func (a *App) Quit() {
	if a.quitHook != nil {
		a.quitHook()
		return
	}
	if !a.headless {
		mygo.App.Quit()
	}
}

// Shutdown cleanly tears down shortcuts, plugins, clipboard, tray, and logger.
func (a *App) Shutdown() {
	if a.shuttingDown.Swap(true) {
		return
	}
	a.stopPeriodicMemoryTrim()
	a.cancelLauncherIdleRelease()
	if a.apps != nil {
		a.apps.Stop()
	}
	a.stopCOMIdleTimer()
	if a.dropTarget != nil {
		a.dropTarget.Close()
		a.dropTarget = nil
	}
	a.stopUpdateScheduler()
	if a.winTakeover != nil {
		a.winTakeover.Close()
		a.winTakeover = nil
	}
	if !a.headless {
		mygo.GlobalShortcut.UnregisterAll()
		a.closeTrayMenu()
		if a.notifs != nil {
			a.notifs.CloseAll()
		}
		if a.launcherWin != nil && !a.launcherWin.IsDestroyed() {
			a.launcherWin.Close()
		}
		if a.settingsWin != nil {
			a.settingsWin.Close()
		}
		if a.onboardingWin != nil {
			a.onboardingWin.Close()
		}
	} else {
		a.closeTrayMenu()
		if a.notifs != nil {
			a.notifs.CloseAll()
		}
	}
	if a.displayChangeOff != nil {
		a.displayChangeOff()
		a.displayChangeOff = nil
	}
	plugins := a.snapshotPlugins()
	for i := len(plugins) - 1; i >= 0; i-- {
		_ = plugins[i].Stop()
	}
	if a.clip != nil {
		a.clip.Close()
	}
	a.stopTrayRecovery()
	if a.tray != nil {
		a.tray.Destroy()
		a.tray = nil
	}
	if a.log != nil {
		if report := core.PerfReport(); report != "" {
			a.log.Infof("\n%s", report)
		}
		a.log.Infof("PureUtils 退出")
		a.log.Close()
	}
}
