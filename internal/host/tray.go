package host

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

var (
	trayBadgedIconOnce sync.Once
	trayBadgedIconPNG  []byte
)

func renderTrayIconWithUpdateBadge(basePNG []byte) ([]byte, error) {
	if len(basePNG) == 0 {
		return nil, image.ErrFormat
	}
	src, err := png.Decode(bytes.NewReader(basePNG))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, image.ErrFormat
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)

	size := float64(min(w, h))
	r := max(3.0, size*0.22)
	ringR := r + max(1.5, size*0.055)
	pad := max(1.0, size*0.02)
	cx := float64(w) - ringR - pad
	cy := ringR + pad

	blendOver := func(px, py int, cr, cg, cb, ca float64) {
		if ca <= 0 {
			return
		}
		if ca > 1 {
			ca = 1
		}
		off := py*dst.Stride + px*4
		dr := float64(dst.Pix[off+0]) / 255.0
		dg := float64(dst.Pix[off+1]) / 255.0
		db := float64(dst.Pix[off+2]) / 255.0
		da := float64(dst.Pix[off+3]) / 255.0

		outA := ca + da*(1-ca)
		if outA <= 0 {
			return
		}
		dst.Pix[off+0] = uint8(math.Round(((cr*ca + dr*da*(1-ca)) / outA) * 255.0))
		dst.Pix[off+1] = uint8(math.Round(((cg*ca + dg*da*(1-ca)) / outA) * 255.0))
		dst.Pix[off+2] = uint8(math.Round(((cb*ca + db*da*(1-ca)) / outA) * 255.0))
		dst.Pix[off+3] = uint8(math.Round(outA * 255.0))
	}

	x0 := max(0, int(math.Floor(cx-ringR-1)))
	x1 := min(w-1, int(math.Ceil(cx+ringR+1)))
	y0 := max(0, int(math.Floor(cy-ringR-1)))
	y1 := min(h-1, int(math.Ceil(cy+ringR+1)))

	// Dark contrast ring (#141418, alpha 0.90) then vivid coral-orange dot (#FF5A36).
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			d := math.Hypot(float64(px)+0.5-cx, float64(py)+0.5-cy)
			if ringA := math.Max(0, math.Min(1, ringR-d+0.5)); ringA > 0 {
				blendOver(px, py, 0x14/255.0, 0x14/255.0, 0x18/255.0, ringA*0.90)
			}
			if dotA := math.Max(0, math.Min(1, r-d+0.5)); dotA > 0 {
				blendOver(px, py, 0xFF/255.0, 0x5A/255.0, 0x36/255.0, dotA)
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func trayIconBytes(hasUpdate bool) []byte {
	if !hasUpdate {
		return iconPNG
	}
	trayBadgedIconOnce.Do(func() {
		if rendered, err := renderTrayIconWithUpdateBadge(iconPNG); err == nil && len(rendered) > 0 {
			trayBadgedIconPNG = rendered
		}
	})
	if len(trayBadgedIconPNG) > 0 {
		return trayBadgedIconPNG
	}
	return iconPNG
}

func (a *App) activeTrayUpdateSnapshot() (UpdateSnapshot, bool) {
	if a.updater == nil {
		return UpdateSnapshot{}, false
	}
	snap := a.updater.Snapshot()
	if snap.Release == nil || strings.TrimSpace(snap.Release.TagName) == "" {
		return snap, false
	}
	switch snap.Status {
	case UpdateAvailable:
		if snap.Release.TagName == a.HostConfig().Update.SkippedVersion {
			return snap, false
		}
		return snap, true
	case UpdateDownloading, UpdateReady, UpdateInstalling:
		return snap, true
	default:
		return snap, false
	}
}

func trayUpdatePercent(snap UpdateSnapshot) (int, bool) {
	if snap.TotalBytes <= 0 {
		return 0, false
	}
	pct := int((snap.DoneBytes * 100) / snap.TotalBytes)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

var defaultTrayVerifyDelays = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
	15 * time.Second,
	25 * time.Second,
}

func (a *App) createTray() {
	a.trayWanted.Store(true)
	if a.headless || a.tray != nil {
		return
	}
	a.ensureTaskbarWatcher()
	if err := a.createTrayIcon(); err != nil && a.log != nil {
		a.log.Errorf("托盘创建失败: %v", err)
	}
	a.scheduleTrayVerify(0)
}

func (a *App) ensureTaskbarWatcher() {
	if a.headless || a.shuttingDown.Load() {
		return
	}
	a.trayMu.Lock()
	existing := a.trayWatcher
	a.trayMu.Unlock()
	if existing != nil {
		return
	}
	watcher, err := platform.WatchTaskbarCreated(func() {
		if a.shuttingDown.Load() || !a.trayWanted.Load() {
			return
		}
		if a.log != nil {
			a.log.Infof("检测到任务栏重建，校验托盘图标状态")
		}
		a.scheduleTrayVerify(1500 * time.Millisecond)
	})
	if err != nil {
		if a.log != nil {
			a.log.Warnf("监听任务栏重建消息失败: %v", err)
		}
		return
	}
	a.trayMu.Lock()
	if a.shuttingDown.Load() || a.trayWatcher != nil {
		a.trayMu.Unlock()
		watcher.Close()
		return
	}
	a.trayWatcher = watcher
	a.trayMu.Unlock()
}

func (a *App) createTrayIcon() error {
	platform.AllowTaskbarMessages()
	trayID := mygo.App.Name()
	if trayID == "" {
		trayID = "PureUtils"
	}
	_, hasUpdate := a.activeTrayUpdateSnapshot()
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      trayID,
		Icon:    trayIconBytes(hasUpdate),
		ToolTip: trayID,
	})
	if err != nil {
		return err
	}
	a.trayIconBadged = hasUpdate
	tray.OnClick(func() {
		a.handleTrayClick()
	})
	tray.OnRightClick(func() {
		a.showTrayMenu()
	})
	if a.displayChangeOff == nil {
		a.displayChangeOff = mygo.Screen.OnDisplaysChanged(func() {
			a.handleDisplayChange()
		})
	}
	a.tray = tray
	a.updateTrayStatus()
	platform.AllowTaskbarMessages()
	return nil
}

func (a *App) recreateTray() error {
	if a.headless || a.shuttingDown.Load() {
		return nil
	}
	if a.tray != nil {
		a.tray.Destroy()
		a.tray = nil
	}
	return a.createTrayIcon()
}

func (a *App) trayVerifyScheduleLocked() []time.Duration {
	if len(a.trayVerifyDelays) > 0 {
		return a.trayVerifyDelays
	}
	return defaultTrayVerifyDelays
}

func (a *App) isTrayVerifyActive(gen uint64) bool {
	a.trayMu.Lock()
	active := !a.shuttingDown.Load() && a.trayWanted.Load() && a.trayVerifyGen == gen
	a.trayMu.Unlock()
	return active
}

func (a *App) scheduleTrayVerify(initialDelay time.Duration) {
	if a.shuttingDown.Load() || !a.trayWanted.Load() {
		return
	}
	if a.headless && a.trayShellReadyFn == nil && a.trayHealthyFn == nil && a.trayRecreateFn == nil {
		return
	}
	a.trayMu.Lock()
	if a.shuttingDown.Load() || !a.trayWanted.Load() {
		a.trayMu.Unlock()
		return
	}
	a.trayVerifyGen++
	gen := a.trayVerifyGen
	if a.trayVerifyTimer != nil {
		a.trayVerifyTimer.Stop()
		a.trayVerifyTimer = nil
	}
	delays := a.trayVerifyScheduleLocked()
	delay := initialDelay
	if delay <= 0 {
		delay = delays[0]
	}
	a.trayVerifyTimer = time.AfterFunc(delay, func() {
		a.runTrayVerifyStep(gen, 0, 0)
	})
	a.trayMu.Unlock()
}

func (a *App) scheduleNextTrayVerify(gen uint64, nextStep, attempts int) {
	a.trayMu.Lock()
	defer a.trayMu.Unlock()
	if a.shuttingDown.Load() || !a.trayWanted.Load() || a.trayVerifyGen != gen {
		return
	}
	delays := a.trayVerifyScheduleLocked()
	if nextStep >= len(delays) {
		return
	}
	a.trayVerifyTimer = time.AfterFunc(delays[nextStep], func() {
		a.runTrayVerifyStep(gen, nextStep, attempts)
	})
}

func (a *App) checkTrayHealthy(healthyFn func() bool) bool {
	if healthyFn != nil {
		return healthyFn()
	}
	if a.headless {
		return a.tray != nil
	}
	var ok bool
	mygo.RunOnMain(func() {
		if a.shuttingDown.Load() || a.tray == nil {
			return
		}
		b := a.tray.Bounds()
		ok = b.Width > 0 && b.Height > 0
	})
	return ok
}

func (a *App) runTrayVerifyStep(gen uint64, step, attempts int) {
	a.trayMu.Lock()
	if a.shuttingDown.Load() || !a.trayWanted.Load() || a.trayVerifyGen != gen {
		a.trayMu.Unlock()
		return
	}
	shellReadyFn := a.trayShellReadyFn
	healthyFn := a.trayHealthyFn
	recreateFn := a.trayRecreateFn
	delays := a.trayVerifyScheduleLocked()
	a.trayMu.Unlock()

	shellReady := true
	if shellReadyFn != nil {
		shellReady = shellReadyFn()
	} else if !a.headless {
		shellReady = platform.ShellTrayWindow() != 0
	}
	if !shellReady {
		if step+1 < len(delays) {
			a.scheduleNextTrayVerify(gen, step+1, attempts)
		}
		return
	}

	if a.checkTrayHealthy(healthyFn) {
		if attempts > 0 && a.log != nil {
			a.log.Infof("托盘图标已恢复显示")
		}
		return
	}

	nextAttempts := attempts + 1
	if a.log != nil {
		a.log.Warnf("检测到托盘图标未注册到任务栏，正在重新创建 (第 %d 次)", nextAttempts)
	}
	var recreateErr error
	if recreateFn != nil {
		recreateErr = recreateFn()
	} else if !a.headless {
		mygo.RunOnMain(func() {
			if !a.isTrayVerifyActive(gen) {
				return
			}
			recreateErr = a.recreateTray()
		})
	}
	if recreateErr != nil && a.log != nil {
		a.log.Warnf("重新创建托盘图标失败 (第 %d 次): %v", nextAttempts, recreateErr)
	}

	if step+1 < len(delays) {
		a.scheduleNextTrayVerify(gen, step+1, nextAttempts)
	}
}

func (a *App) stopTrayRecovery() {
	a.trayMu.Lock()
	a.trayVerifyGen++
	if a.trayVerifyTimer != nil {
		a.trayVerifyTimer.Stop()
		a.trayVerifyTimer = nil
	}
	watcher := a.trayWatcher
	a.trayWatcher = nil
	a.trayMu.Unlock()
	if watcher != nil {
		watcher.Close()
	}
}

func (a *App) buildTrayEntries() []trayMenuEntry {
	var primary []trayMenuEntry
	var toggles []trayMenuEntry

	if hc := a.HostConfig(); hc.Launcher.Enabled {
		primary = append(primary, trayMenuEntry{
			Label:       i18n.S("快捷启动器", "Quick Launcher"),
			Accelerator: hc.Launcher.Shortcut,
			OnClick:     func() { a.ExecuteCommand(core.CmdOpenLauncher) },
		})
	}

	for _, p := range a.snapshotPlugins() {
		for _, spec := range p.TrayItems() {
			e, ok := a.trayEntryFromSpec(spec)
			if !ok {
				continue
			}
			if spec.Section == purekit.TraySectionToggle {
				toggles = append(toggles, e)
			} else {
				primary = append(primary, e)
			}
		}
	}

	var entries []trayMenuEntry
	appendGroup := func(group []trayMenuEntry) {
		if len(group) == 0 {
			return
		}
		if len(entries) > 0 {
			entries = append(entries, trayMenuEntry{Separator: true})
		}
		entries = append(entries, group...)
	}

	snap, hasUpdate := a.activeTrayUpdateSnapshot()
	if hasUpdate {
		tag := snap.Release.TagName
		var topUpdate trayMenuEntry
		switch snap.Status {
		case UpdateReady:
			topUpdate = trayMenuEntry{
				Label:   i18n.F("立即更新并重启 (%s)", "Update & Restart (%s)", tag),
				Accent:  true,
				OnClick: func() { a.UpdateAndRestart() },
			}
		case UpdateAvailable:
			topUpdate = trayMenuEntry{
				Label:   i18n.F("更新并重启 (%s)", "Update & Restart (%s)", tag),
				Accent:  true,
				OnClick: func() { a.UpdateAndRestart() },
			}
		case UpdateDownloading:
			if pct, ok := trayUpdatePercent(snap); ok {
				if snap.AutoInstall {
					topUpdate = trayMenuEntry{
						Label:   i18n.F("正在更新 %s (%d%%)…", "Updating %s (%d%%)…", tag, pct),
						Accent:  true,
						OnClick: func() { a.OpenSettings("advanced") },
					}
				} else {
					topUpdate = trayMenuEntry{
						Label:   i18n.F("下载中 %s (%d%%) · 完成后重启", "Downloading %s (%d%%) · Restart on finish", tag, pct),
						Accent:  true,
						OnClick: func() { a.UpdateAndRestart() },
					}
				}
			} else if snap.AutoInstall {
				topUpdate = trayMenuEntry{
					Label:   i18n.F("正在更新 %s…", "Updating %s…", tag),
					Accent:  true,
					OnClick: func() { a.OpenSettings("advanced") },
				}
			} else {
				topUpdate = trayMenuEntry{
					Label:   i18n.F("下载中 %s · 完成后重启", "Downloading %s · Restart on finish", tag),
					Accent:  true,
					OnClick: func() { a.UpdateAndRestart() },
				}
			}
		case UpdateInstalling:
			topUpdate = trayMenuEntry{
				Label:    i18n.F("正在安装更新 %s…", "Installing %s…", tag),
				Accent:   true,
				Disabled: true,
			}
		}
		appendGroup([]trayMenuEntry{topUpdate})
	}

	footer := make([]trayMenuEntry, 0, 4)
	if !hasUpdate {
		footer = append(footer, trayMenuEntry{
			Label:   i18n.S("检查更新", "Check for Updates"),
			OnClick: func() { a.ExecuteCommand(core.CmdCheckUpdate) },
		})
	}
	footer = append(footer,
		trayMenuEntry{
			Label:   i18n.S("使用引导", "Setup Guide"),
			OnClick: func() { a.ExecuteCommand(core.CmdShowOnboarding) },
		},
		trayMenuEntry{
			Label:   i18n.S("设置", "Settings"),
			OnClick: func() { a.ExecuteCommand(core.CmdShowSettings) },
		},
		trayMenuEntry{
			Label:   i18n.S("退出 PureUtils", "Quit PureUtils"),
			OnClick: func() { a.ExecuteCommand(core.CmdExit) },
		},
	)

	appendGroup(primary)
	appendGroup(toggles)
	appendGroup(footer)

	return entries
}

func (a *App) trayEntryFromSpec(spec purekit.TrayItemSpec) (trayMenuEntry, bool) {
	if spec.Kind == purekit.TrayItemSeparator {
		return trayMenuEntry{Separator: true}, true
	}
	onClick := spec.OnClick
	cmd := spec.Command
	return trayMenuEntry{
		Checkbox:    spec.Kind == purekit.TrayItemCheckbox,
		Checked:     spec.Checked,
		Disabled:    spec.Disabled,
		Label:       spec.Label,
		Accelerator: spec.Accelerator,
		OnClick: func() {
			if onClick != nil {
				if a.headless {
					onClick()
				} else {
					mygo.RunOnMain(onClick)
				}
				return
			}
			if cmd != "" {
				a.ExecuteCommand(cmd)
			}
		},
	}, true
}

func (a *App) buildTrayMenu() *mygo.Menu {
	entries := a.buildTrayEntries()
	items := make([]*mygo.MenuItem, 0, len(entries))
	for _, e := range entries {
		if e.Separator {
			items = append(items, mygo.Separator())
			continue
		}
		fn := e.OnClick
		mi := &mygo.MenuItem{
			Label:       e.Label,
			Accelerator: e.Accelerator,
			Checked:     e.Checked,
			Disabled:    e.Disabled,
		}
		if e.Checkbox {
			mi.Type = mygo.MenuItemCheckbox
		}
		if fn != nil {
			mi.Click = func(*mygo.MenuItem, *mygo.Window) { fn() }
		}
		items = append(items, mi)
	}
	return mygo.NewMenu(items)
}

// RebuildTray refreshes tray items and tooltip on the UI thread.
func (a *App) RebuildTray() {
	if a.headless {
		return
	}
	mygo.RunOnMain(func() {
		if a.shuttingDown.Load() {
			return
		}
		if a.tray == nil {
			if a.ShouldStayInTray() {
				a.createTray()
			}
			return
		}
		if a.trayMenuView != nil && !a.trayMenuView.closed {
			a.trayMenuView.refresh(a.buildTrayEntries())
			if a.trayMenuWin != nil && !a.trayMenuWin.IsDestroyed() {
				a.trayMenuWin.Invalidate()
			}
		}
		a.updateTrayStatus()
	})
}

func (a *App) updateTrayStatus() {
	if a.tray == nil {
		return
	}
	snap, hasUpdate := a.activeTrayUpdateSnapshot()
	if a.trayIconBadged != hasUpdate {
		_ = a.tray.SetIcon(trayIconBytes(hasUpdate), false)
		a.trayIconBadged = hasUpdate
	}
	if hasUpdate {
		tag := snap.Release.TagName
		switch snap.Status {
		case UpdateReady:
			a.tray.SetToolTip(i18n.F("PureUtils — 新版本 %s 已就绪（右键更新并重启）", "PureUtils — %s Ready (Right-click to update & restart)", tag))
		case UpdateDownloading:
			if pct, ok := trayUpdatePercent(snap); ok {
				a.tray.SetToolTip(i18n.F("PureUtils — 正在下载 %s (%d%%)", "PureUtils — Downloading %s (%d%%)", tag, pct))
			} else {
				a.tray.SetToolTip(i18n.F("PureUtils — 正在下载 %s…", "PureUtils — Downloading %s…", tag))
			}
		case UpdateInstalling:
			a.tray.SetToolTip(i18n.F("PureUtils — 正在安装 %s…", "PureUtils — Installing %s…", tag))
		default:
			a.tray.SetToolTip(i18n.F("PureUtils — 发现新版本 %s（右键更新并重启）", "PureUtils — Update %s Available (Right-click to update & restart)", tag))
		}
		return
	}
	plugins := a.snapshotPlugins()
	for _, p := range plugins {
		for _, spec := range p.TrayItems() {
			if spec.ID == "pureclip.monitoring" {
				status := i18n.S("剪贴板监控中", "Clipboard Monitoring Active")
				if !spec.Checked {
					status = i18n.S("剪贴板监控已暂停", "Clipboard Monitoring Paused")
				}
				a.tray.SetToolTip("PureUtils — " + status)
				return
			}
		}
	}
	var names []string
	for _, p := range plugins {
		if name := strings.TrimSpace(p.Info().Name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		a.tray.SetToolTip("PureUtils")
		return
	}
	a.tray.SetToolTip("PureUtils — " + strings.Join(names, " · "))
}

// SuspendHotkeys temporarily unregisters active global shortcuts without altering
// stored configuration or error state (used while recording a new shortcut).
func (a *App) SuspendHotkeys() {
	if !a.headless {
		mygo.GlobalShortcut.UnregisterAll()
	}
	if a.winTakeover != nil {
		a.winTakeover.Close()
	}
}

func (a *App) registerHotkeys() {
	if !a.headless {
		mygo.GlobalShortcut.UnregisterAll()
	}

	hc := a.HostConfig()
	nextHotkeys := map[string]core.Gesture{}
	nextTakeover := map[string]core.Gesture{}
	nextErrs := map[core.Command]string{}
	nextErrByID := map[string]string{}
	cmdByID := map[string]core.Command{}
	var takeoverBindings []platform.HotkeyBinding

	recordErr := func(spec purekit.HotkeySpec, msg string) {
		nextErrByID[spec.ID] = msg
		if spec.Command != "" {
			nextErrs[spec.Command] = msg
		}
	}

	regFn := a.registerShortcutFn
	if regFn == nil && !a.headless {
		regFn = mygo.GlobalShortcut.Register
	}

	registerSpec := func(spec purekit.HotkeySpec) {
		if spec.CurrentGesture == nil {
			return
		}
		text := strings.TrimSpace(spec.CurrentGesture())
		if text == "" {
			return
		}
		cmdByID[spec.ID] = spec.Command
		g, err := core.ParseGesture(text)
		if err != nil {
			recordErr(spec, err.Error())
			if a.log != nil {
				a.log.Warnf("热键 %s(%s) 无效: %v", spec.ID, text, err)
			}
			return
		}
		if g.Modifiers == core.ModWin && g.Key == "L" {
			recordErr(spec, i18n.S("Win+L 是系统锁屏，不能占用", "Win+L is reserved by Windows Lock Screen"))
			if a.log != nil {
				a.log.Warnf("热键 %s=%s 不可占用: 系统锁屏", spec.ID, g)
			}
			return
		}
		cb := spec.Callback
		cmd := spec.Command
		trigger := func() {
			if cb != nil {
				if a.headless {
					cb()
				} else {
					mygo.RunOnMain(cb)
				}
			} else if cmd != "" {
				a.ExecuteCommand(cmd)
			}
		}
		if regFn != nil {
			if err := regFn(g.String(), trigger); err != nil {
				if core.RequiresTakeover(g) {
					if hc.Hotkeys.TakeoverWinKeys {
						takeoverBindings = append(takeoverBindings, platform.HotkeyBinding{
							ID:       spec.ID,
							Gesture:  g,
							Callback: trigger,
						})
						nextHotkeys[spec.ID] = g
						nextTakeover[spec.ID] = g
						if a.log != nil {
							a.log.Infof("热键 %s=%s 已被系统占用，改由 Win 钩子接管", spec.ID, g)
						}
						return
					}
					recordErr(spec, i18n.S("系统已占用该 Win 组合键，请在下方开启「接管系统 Win 组合键」开关", "This Win shortcut is reserved by Windows; enable \"Take over system Win hotkeys\" below"))
					if a.log != nil {
						a.log.Warnf("注册热键 %s=%s 失败（未开启 Win 接管）: %v", spec.ID, g, err)
					}
					return
				}
				recordErr(spec, i18n.F("%v（可能已被系统或其他程序占用）", "%v (may already be in use by Windows or another app)", err))
				if a.log != nil {
					a.log.Warnf("注册热键 %s=%s 失败: %v", spec.ID, g, err)
				}
				return
			}
		}
		nextHotkeys[spec.ID] = g
	}

	if hc.Launcher.Enabled {
		shortcut := hc.Launcher.Shortcut
		registerSpec(purekit.HotkeySpec{
			ID:             "host.launcher",
			Command:        core.CmdOpenLauncher,
			Label:          i18n.S("快捷启动器", "Quick Launcher"),
			DefaultGesture: "Alt+Space",
			CurrentGesture: func() string { return shortcut },
			Callback:       a.ToggleLauncher,
		})
	}

	for _, p := range a.snapshotPlugins() {
		for _, spec := range p.Hotkeys() {
			registerSpec(spec)
		}
	}

	if len(takeoverBindings) > 0 && !a.headless {
		if a.winTakeover == nil {
			a.winTakeover = platform.NewHotkeyTakeover(a.IsGlobalHookSuppressed)
		}
		if err := a.winTakeover.SetBindings(takeoverBindings); err != nil {
			for _, b := range takeoverBindings {
				msg := i18n.F("Win 钩子接管失败: %v", "Win key hook failed: %v", err)
				nextErrByID[b.ID] = msg
				delete(nextTakeover, b.ID)
				if cmd := cmdByID[b.ID]; cmd != "" {
					nextErrs[cmd] = msg
				}
			}
			if a.log != nil {
				a.log.Warnf("安装 Win 组合键接管钩子失败: %v", err)
			}
		}
	} else if a.winTakeover != nil {
		a.winTakeover.Close()
	}

	a.hotkeyMu.Lock()
	a.hotkeys = nextHotkeys
	a.takeoverHotkeys = nextTakeover
	a.hotkeyErrs = nextErrs
	a.hotkeyErrByID = nextErrByID
	a.hotkeyMu.Unlock()

	if len(nextErrByID) == 0 && a.log != nil {
		a.log.Infof("热键已注册")
	}
}
