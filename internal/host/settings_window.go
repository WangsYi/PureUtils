package host

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

type (
	settingsNavPill struct{}
	settingsNavBg   struct{}
)

type settingsSection struct {
	id         string
	pluginID   string
	brand      string
	label      string
	title      string
	sub        string
	icon       *ui.SVG
	tab        *purekit.SettingsTab
	pluginView purekit.SettingsTabView
}

func settingsSidebarLabel(id, fallback string) string {
	switch id {
	case "pureshot":
		return i18n.S("截图贴图", "Capture")
	case "purerecord":
		return i18n.S("录屏", "Recorder")
	case "pureclip":
		return i18n.S("剪贴板", "Clipboard")
	case "pureimage":
		return i18n.S("看图", "Image")
	case "purevideo":
		return i18n.S("视频", "Video")
	case "purezip":
		return i18n.S("压缩", "Archive")
	case "puremonitor":
		return i18n.S("硬件监控", "Monitor")
	case "purefind":
		return i18n.S("文件搜索", "Search")
	case "puretune":
		return i18n.S("系统优化", "Optimizer")
	default:
		return fallback
	}
}

func settingsPluginBrand(id string) string {
	switch id {
	case "pureshot":
		return "PureShot"
	case "purerecord":
		return "PureRecord"
	case "pureclip":
		return "PureClip"
	case "pureimage":
		return "PureImage"
	case "purevideo":
		return "PureVideo"
	case "purezip":
		return "PureZip"
	case "puremonitor":
		return "PureMonitor"
	case "purefind":
		return "PureFind"
	case "puretune":
		return "PureTune"
	default:
		return ""
	}
}

type hotkeyEntry struct {
	pluginID string
	spec     purekit.HotkeySpec
	orig     string
	draft    string
}

type settingsView struct {
	app    *App
	win    *mygo.Window
	closed bool

	section  string
	tab      int
	sections []settingsSection

	hostOrig    config.HostConfig
	hostDraft   config.HostConfig
	modOrig     core.ModuleConfig
	modDraft    core.ModuleConfig
	themeIdx    int
	langIdx     int
	launcherMax float64

	hotkeys []hotkeyEntry

	updateIntervalIdx int
	updateChannelIdx  int

	recorder         *platform.HotkeyRecorder
	recordingID      string
	recordingErr     string
	status           string
	statusIsRecorded bool
	saving           bool
}

// ShowSettings opens or focuses the unified Settings window, optionally navigating to tabID.
func (a *App) ShowSettings(tabID string) {
	if a.log != nil {
		a.log.Infof("打开设置窗口: tab=%q reuse=%v", tabID, a.settingsWin != nil)
	}
	if a.settingsWin != nil {
		if tabID != "" && a.settingsView != nil {
			a.settingsView.selectSection(tabID)
		}
		a.settingsWin.Show()
		a.settingsWin.Focus()
		if !a.headless {
			_ = platform.FocusWindow(platform.HWND(a.settingsWin.NativeHandle()))
		}
		a.settingsWin.Invalidate()
		return
	}

	h := newSettingsView(a, tabID)
	a.settingsView = h
	if a.headless {
		return
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          i18n.S("PureUtils 设置", "PureUtils Settings"),
		Width:          920,
		Height:         660,
		MinWidth:       720,
		MinHeight:      540,
		StateKey:       "settings",
		Vibrancy:       mygo.VibrancyMica,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(h.view),
	})
	_ = win.SetIcon(iconPNG)
	h.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		h.closed = true
		h.stopRecorder()
		if a.settingsWin == win {
			a.settingsWin = nil
			a.settingsView = nil
		}
		a.NotifyWindowClosed()
	})
	a.settingsWin = win
	if a.log != nil {
		a.log.Infof("设置窗口已创建: section=%q", h.section)
	}
	win.Focus()
	_ = platform.FocusWindow(platform.HWND(win.NativeHandle()))
}

func newSettingsView(a *App, initialTabID string) *settingsView {
	h := &settingsView{
		app:     a,
		section: "general",
	}
	h.buildSections()
	h.loadFromHost()
	if initialTabID != "" {
		h.selectSection(initialTabID)
	}
	return h
}

func (h *settingsView) buildSections() {
	type collectedTab struct {
		pluginID string
		tab      *purekit.SettingsTab
	}
	type collectedHotkey struct {
		pluginID string
		spec     purekit.HotkeySpec
	}

	var pluginTabs []collectedTab
	specs := []collectedHotkey{
		{
			spec: purekit.HotkeySpec{
				ID:             "host.launcher",
				Command:        core.CmdOpenLauncher,
				Label:          i18n.S("快捷启动器", "Quick Launcher"),
				DefaultGesture: "Alt+Space",
				CurrentGesture: func() string {
					return h.app.HostConfig().Launcher.Shortcut
				},
				SetGesture: func(g string) error {
					hc := h.app.HostConfig()
					hc.Launcher.Shortcut = g
					hc.Hotkeys.Launcher = g
					return h.app.SaveHostConfig(hc)
				},
				Callback: h.app.ToggleLauncher,
			},
		},
	}

	for _, p := range h.app.snapshotPlugins() {
		if tab := p.SettingsTab(); tab != nil && tab.NewView != nil {
			pluginTabs = append(pluginTabs, collectedTab{pluginID: p.ID(), tab: tab})
		}
		for _, hk := range p.Hotkeys() {
			if hk.SetGesture != nil {
				specs = append(specs, collectedHotkey{pluginID: p.ID(), spec: hk})
			}
		}
	}
	sort.Slice(pluginTabs, func(i, j int) bool {
		if pluginTabs[i].tab.Order != pluginTabs[j].tab.Order {
			return pluginTabs[i].tab.Order < pluginTabs[j].tab.Order
		}
		return pluginTabs[i].tab.ID < pluginTabs[j].tab.ID
	})

	secs := []settingsSection{
		{
			id:    "general",
			label: i18n.S("常规", "General"),
			title: i18n.S("常规与外观", "General & Appearance"),
			sub:   "",
			icon:  pureui.IconSliders,
		},
	}
	for _, pt := range pluginTabs {
		shortLabel := settingsSidebarLabel(pt.tab.ID, pt.tab.Title)
		brand := settingsPluginBrand(pt.tab.ID)
		secs = append(secs, settingsSection{
			id:         pt.tab.ID,
			pluginID:   pt.pluginID,
			brand:      brand,
			label:      shortLabel,
			title:      shortLabel,
			sub:        pt.tab.Subtitle,
			icon:       pt.tab.Icon,
			tab:        pt.tab,
			pluginView: pt.tab.NewView(h.app),
		})
	}
	secs = append(secs, settingsSection{
		id:    "advanced",
		label: i18n.S("高级", "Advanced"),
		title: i18n.S("高级与维护", "Advanced & Updates"),
		sub:   "",
		icon:  pureui.IconWrench,
	})
	h.sections = secs

	h.hotkeys = make([]hotkeyEntry, 0, len(specs))
	for _, ch := range specs {
		var cur string
		if ch.spec.CurrentGesture != nil {
			cur = strings.TrimSpace(ch.spec.CurrentGesture())
		}
		h.hotkeys = append(h.hotkeys, hotkeyEntry{
			pluginID: ch.pluginID,
			spec:     ch.spec,
			orig:     cur,
			draft:    cur,
		})
	}
}

func (h *settingsView) loadFromHost() {
	hc := h.app.HostConfig()
	h.hostOrig = hc.Clone()
	h.hostDraft = hc.Clone()
	active := h.app.ActiveModules()
	h.modOrig = active
	h.modDraft = active
	h.themeIdx = themeIndex(hc.Appearance.Theme)
	h.langIdx = langIndex(hc.Appearance.Language)
	h.launcherMax = float64(hc.Launcher.MaxResults)
	h.updateIntervalIdx = updateIntervalIndex(hc.Update.CheckIntervalHours)
	h.updateChannelIdx = updateChannelIndex(hc.Update.Channel)
	for i := range h.hotkeys {
		var cur string
		if h.hotkeys[i].spec.CurrentGesture != nil {
			cur = strings.TrimSpace(h.hotkeys[i].spec.CurrentGesture())
		}
		h.hotkeys[i].orig = cur
		h.hotkeys[i].draft = cur
	}
}

func (h *settingsView) refreshForLanguageChange() {
	if h.closed {
		return
	}
	prevSection := h.section
	h.buildSections()
	h.selectSection(prevSection)
	h.loadFromHost()
	if h.win != nil {
		h.win.SetTitle(i18n.S("PureUtils 设置", "PureUtils Settings"))
	}
	h.invalidate()
}

func (h *settingsView) selectSection(id string) {
	for i, s := range h.sections {
		if s.id == id {
			h.section = id
			h.tab = i
			return
		}
	}
	if len(h.sections) > 0 {
		h.section = h.sections[0].id
		h.tab = 0
	}
}

func (h *settingsView) tabIndex(id string) int {
	for i, s := range h.sections {
		if s.id == id {
			return i
		}
	}
	return 0
}

func (h *settingsView) view(c *ui.Context) {
	pal := pureui.ApplyTheme(c)
	if idx := h.tabIndex(h.section); idx != h.tab {
		h.tab = idx
	}
	ui.Column(c).Fill().Background(pal.Bg).Children(func() {
		pureui.WindowTitleBar(c, pal, pureui.IconSettings, pal.Accent, pal.AccentEnd,
			i18n.S("PureUtils 设置", "PureUtils Settings"), core.ShortVersion(core.AppVersion), 40, nil)
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			h.sidebar(c, pal)
			if !pal.Vibrant {
				ui.Box(c).Width(1).FillHeight().Background(pal.Border)
			}
			h.contentPane(c, pal)
		})
	})
}

func (h *settingsView) sidebar(c *ui.Context, pal pureui.Palette) {
	sideBg := pal.SidebarBg
	if pal.Vibrant {
		sideBg = ui.Transparent
	}
	pillCol := pal.Accent
	if pal.Dark {
		pillCol = pal.AccentHover
	}
	activeBg := pal.CardHover
	activeBorder := pal.Border
	if pal.Vibrant {
		activeBg = pal.CardBg
		if !pal.Dark {
			activeBg = pal.ControlBg
		}
	}
	hoverBg := pal.CardBg
	if !pal.Dark && !pal.Vibrant {
		hoverBg = pal.CardHover
	}

	ui.Column(c).Width(204).FillHeight().Background(sideBg).Children(func() {
		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(8, 10, 10, 10).Gap(3).Children(func() {
				for i, sec := range h.sections {
					i := i
					sec := sec
					active := h.section == sec.id
					btn := ui.ButtonBase(c.Key(sec.id)).FillWidth().Height(36).Radius(8).
						Label(sec.label).FocusRing(false).Transition(hostHoverTransition)

					bg := ui.Transparent
					fg := pal.TextSecondary
					iconFg := pal.TextMuted
					weight := 500
					switch {
					case active:
						fg = pal.Text
						iconFg = pillCol
						weight = 600
					case btn.Pressed():
						bg = pal.CardActive
						fg = pal.Text
						iconFg = pal.TextSecondary
					case btn.Hovered():
						bg = hoverBg
						fg = pal.Text
						iconFg = pal.TextSecondary
					}
					btn.Background(bg)
					btn.Children(func() {
						if active {
							selBg := activeBg
							if btn.Pressed() {
								selBg = pal.CardActive
							}
							ui.Box(c.Key("nav-active-bg")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
								Radius(8).Background(selBg).Border(1, activeBorder).
								InsetShadow(0, 1, 0, 0, pal.Specular).PassThrough().
								Transition(ui.ElementTransition{Match: settingsNavBg{}, Animation: &hostSelectionSpring})
						}
						ui.Row(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
							Padding(0, 12, 0, 9).Gap(10).AlignItems(ui.Center).PassThrough().Children(func() {
							ui.Box(c).Size(3, 16).Shrink(0).Center().Children(func() {
								if active {
									ui.Box(c.Key("nav-pill")).Size(3, 16).Radius(1.5).Background(pillCol).
										Shadow(0, 0, 8, 0, pillCol.Alpha(0.35)).
										Transition(ui.ElementTransition{Match: settingsNavPill{}, Animation: &hostSelectionSpring})
								}
							})
							ui.Icon(c, sec.icon).Size(15, 15).TextColor(iconFg).Shrink(0)
							ui.Text(c, sec.label).FontSize(13).FontWeight(weight).SingleLine().TextColor(fg).Grow(1).MinWidth(0)
						})
					})
					btn.OnClick(func() {
						h.section = sec.id
						h.tab = i
						h.invalidate()
					})
				}
			})
		})

		ui.Box(c).Padding(8, 12, 12, 12).Children(func() {
			h.renderSidebarStatus(c, pal)
		})
	})
}

func (h *settingsView) renderSidebarStatus(c *ui.Context, pal pureui.Palette) {
	dot := pal.Accent
	summary := i18n.S("无启用插件", "No active plugins")

	plugins := h.app.snapshotPlugins()
	foundClip := false
	for _, p := range plugins {
		for _, item := range p.TrayItems() {
			if item.ID == "pureclip.monitoring" {
				foundClip = true
				if item.Checked {
					dot = pal.Success
					summary = i18n.S("剪贴板监听中", "Clipboard Active")
				} else {
					dot = pal.Warning
					summary = i18n.S("剪贴板已暂停", "Clipboard Paused")
				}
				break
			}
		}
		if foundClip {
			break
		}
	}
	if !foundClip && len(plugins) > 0 {
		summary = i18n.F("已启用 %d 个模块", "%d modules active", len(plugins))
	}

	ui.Row(c).FillWidth().Padding(7, 10).Gap(8).Radius(8).AlignItems(ui.Center).
		Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
		Transition(hostHoverTransition).Children(func() {
		ui.Box(c).Size(10, 10).Radius(5).Background(dot.Alpha(0.22)).Center().Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(dot)
		})
		ui.Text(c, summary).FontSize(11).FontWeight(500).SingleLine().TextColor(pal.TextMuted).
			Grow(1).MinWidth(0).ContentTransition(ui.ContentTransition{})
	})
}

func (h *settingsView) contentPane(c *ui.Context, pal pureui.Palette) {
	sec := h.sections[clampInt(h.tab, 0, len(h.sections)-1)]
	ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(pal.Bg).Children(func() {
		ui.Column(c).Padding(12, 28, 12, 28).Gap(4).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, sec.title).FontSize(23).FontWeight(600).TextColor(pal.Text).
					ContentTransition(ui.ContentTransition{})
				if sec.brand != "" {
					pureui.PillBadge(c, sec.brand, pal.TextMuted, pal.ControlBg)
				}
			})
			if sec.sub != "" {
				ui.Text(c, sec.sub).FontSize(12).TextColor(pal.TextMuted).ContentTransition(ui.ContentTransition{})
			}
		})

		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c.Key(sec.id)).Padding(6, 28, 24, 28).Gap(18).Transition(hostPageEnterTransition).Children(func() {
				switch sec.id {
				case "general":
					h.general(c, pal)
				case "advanced":
					h.advanced(c, pal)
				default:
					if sec.pluginView != nil {
						sec.pluginView.Render(c, pal)
					}
				}
			})
		})

		h.bottomSaveBar(c, pal)
	})
}

func (h *settingsView) bottomSaveBar(c *ui.Context, pal pureui.Palette) {
	dirty := h.isDirty()
	if !dirty && h.recordingID == "" && h.status == "" {
		return
	}
	barBg := pal.BgSolid
	if !pal.Vibrant {
		barBg = pal.CardBg
	}
	shadowCol := ui.RGBA(0, 0, 0, 0.28)
	if !pal.Dark {
		shadowCol = ui.RGBA(24, 24, 27, 0.11)
	}
	renderStatusDot := func(col ui.Color) {
		ui.Box(c).Size(10, 10).Radius(5).Background(col.Alpha(0.24)).Center().Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(col)
		})
	}
	ui.Row(c.Key("settings-save-bar")).Margin(4, 28, 14, 28).Padding(8, 12, 8, 14).Gap(8).
		Radius(11).AlignItems(ui.Center).Background(barBg).
		Border(1, pal.BorderStrong).InsetShadow(0, 1, 0, 0, pal.Specular).
		Shadow(0, 10, 28, 0, shadowCol).Transition(hostSaveBarTransition).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			switch {
			case h.recordingID != "":
				if h.recordingErr != "" {
					renderStatusDot(pal.Danger)
					ui.Text(c, h.recordingErr).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Danger).ContentTransition(ui.ContentTransition{})
				} else {
					renderStatusDot(pal.Accent)
					ui.Text(c, i18n.S("录制中 · 按下组合键 · Esc 取消", "Recording · Press shortcut · Esc to cancel")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Accent).ContentTransition(ui.ContentTransition{})
				}
			case dirty:
				if h.statusIsRecorded && h.status != "" {
					renderStatusDot(pal.Accent)
					ui.Text(c, h.status).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Accent).ContentTransition(ui.ContentTransition{})
				} else {
					renderStatusDot(pal.Warning)
					ui.Text(c, i18n.S("有未保存的更改", "Unsaved changes")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.TextSecondary).ContentTransition(ui.ContentTransition{})
				}
			case h.status != "":
				renderStatusDot(pal.Success)
				ui.Text(c, h.status).FontSize(11.5).SingleLine().TextColor(pal.TextSecondary).ContentTransition(ui.ContentTransition{})
			}
		})
		if dirty {
			ui.Button(c, i18n.S("放弃更改", "Discard")).Shrink(0).OnClick(func() {
				h.stopRecorder()
				h.loadFromHost()
				for i := range h.sections {
					if h.sections[i].tab != nil && h.sections[i].tab.NewView != nil {
						h.sections[i].pluginView = h.sections[i].tab.NewView(h.app)
					}
				}
				h.statusIsRecorded = false
				h.status = ""
				h.invalidate()
			}).Border(0, ui.Transparent)
			ui.PrimaryButton(c, i18n.S("保存", "Save")).Shrink(0).OnClick(func() { h.save(c) })
		} else if h.status != "" && h.recordingID == "" {
			pureui.IconButton(c, pureui.IconClose, i18n.S("关闭提示", "Dismiss"), i18n.S("关闭提示", "Dismiss"), false, false, pal).
				Size(24, 24).Radius(6).Shrink(0).OnClick(func() {
				h.status = ""
				h.invalidate()
			})
		}
	})
}

func (h *settingsView) general(c *ui.Context, pal pureui.Palette) {
	pureui.SettingCard(c, i18n.S("外观与显示", "Appearance & Display"), "", pal, func() {
		pureui.SettingRow(c, i18n.S("主题模式", "Theme"), "", pal, func() {
			seg := ui.Segmented(c, &h.themeIdx, i18n.S("跟随系统", "System"), i18n.S("浅色", "Light"), i18n.S("深色", "Dark")).Label(i18n.S("主题", "Theme"))
			seg.Border(0, ui.Transparent)
			if seg.Changed() {
				h.hostDraft.Appearance.Theme = themeKeyFromIndex(h.themeIdx)
			}
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("界面语言", "Language"), "", pal, func() {
			seg := ui.Segmented(c, &h.langIdx, i18n.S("跟随系统", "Auto"), "简体中文", "English").Label(i18n.S("界面语言", "Language"))
			seg.Border(0, ui.Transparent)
			if seg.Changed() {
				h.hostDraft.Appearance.Language = langPrefFromIndex(h.langIdx)
			}
		})
	})

	pureui.SettingCardTip(c, i18n.S("全局热键", "Global Hotkeys"), i18n.S("冲突或无效热键会在对应行下方提示，保存后立即生效", "Conflicts or invalid shortcuts appear below each row and take effect on Save"), pal, func() {
		if len(h.hotkeys) == 0 {
			ui.Text(c, i18n.S("当前没有启用提供全局热键的功能插件", "No enabled modules provide global hotkeys")).FontSize(12).TextColor(pal.TextMuted)
			return
		}
		for i := range h.hotkeys {
			if i > 0 {
				ui.Divider(c)
			}
			h.hotkeyRow(c, i, pal)
		}
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("接管系统 Win 组合键", "Take Over System Win Hotkeys"), i18n.S("当 Win+V、Win+Shift+S、Win+Space 等被系统占用时，自动通过底层键盘钩子接管并屏蔽开始菜单（不支持 Win+L）", "Intercept reserved Win shortcuts like Win+V or Win+Shift+S via low-level hook (Win+L excluded)"), pal, func() {
			ui.Switch(c, &h.hostDraft.Hotkeys.TakeoverWinKeys).Label(i18n.S("开关：接管系统 Win 组合键", "Toggle: Take over system Win hotkeys"))
		})
	})

	pureui.SettingCardTip(c, i18n.S("快捷启动器", "Quick Launcher"), quickLauncherCardTip(h.app.HostConfig().Launcher.Shortcut), pal, func() {
		pureui.SettingRow(c, i18n.S("启用快捷启动器", "Enable Quick Launcher"), "", pal, func() {
			ui.Switch(c, &h.hostDraft.Launcher.Enabled).Label(i18n.S("开关：启用快捷启动器", "Toggle: Enable Quick Launcher"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("最多显示结果数", "Max Results"), "", pal, func() {
			if ui.NumberInput(c, &h.launcherMax, 4, 30, 1).Label(i18n.S("数值：启动器最大结果数", "Number: Launcher max results")).Changed() {
				h.hostDraft.Launcher.MaxResults = int(h.launcherMax)
			}
		})
	})
}

func quickLauncherCardTip(shortcut string) string {
	if sc := strings.TrimSpace(shortcut); sc != "" {
		return i18n.F("按下全局热键（%s）快速搜索插件能力并自动识别当前剪贴板或资源管理器选中项", "Press %s to search plugin actions, clipboard history, and Explorer selections", sc)
	}
	return i18n.S("在上方设置全局热键后可快速搜索插件能力并自动识别当前剪贴板或资源管理器选中项", "Set a global shortcut above to search plugin actions, clipboard history, and Explorer selections")
}

func (h *settingsView) hotkeyRow(c *ui.Context, idx int, pal pureui.Palette) {
	entry := &h.hotkeys[idx]
	spec := entry.spec
	recording := h.recordingID == spec.ID
	errMsg := h.hotkeyError(idx)
	val := strings.TrimSpace(entry.draft)

	recTip := i18n.S("点击录制快捷键", "Click to record shortcut")
	if spec.DefaultGesture != "" {
		recTip = i18n.F("默认 %s · 点击录制快捷键", "Default %s · Click to record", spec.DefaultGesture)
	}
	if recording {
		recTip = i18n.S("按下组合键完成录制，或按 Esc 取消", "Press key combination to set, or Esc to cancel")
	}

	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(1, 0).Children(func() {
			ui.Text(c, spec.Label).FontSize(13).FontWeight(500).SingleLine().TextColor(pal.Text).Grow(1).MinWidth(0)

			if entry.draft != spec.DefaultGesture {
				resetTooltip := i18n.F("恢复默认热键 (%s)", "Reset to default (%s)", spec.DefaultGesture)
				if spec.DefaultGesture == "" {
					resetTooltip = i18n.S("清空热键", "Clear shortcut")
				}
				pureui.IconButton(c.Key("hk-reset-"+spec.ID), pureui.IconRotateCcw, i18n.S("恢复默认", "Reset ")+spec.Label, resetTooltip, false, false, pal).
					Size(26, 26).Radius(6).Shrink(0).Transition(hostInlineFadeTransition).
					OnClick(func() {
						entry.draft = spec.DefaultGesture
						h.invalidate()
					})
			}

			recLabel := i18n.S("录制", "Record ") + spec.Label
			if recording {
				recLabel = i18n.S("停止", "Stop ") + spec.Label
			}
			chip := ui.ButtonBase(c.Key("hk-"+spec.ID)).MinWidth(98).Height(28).Padding(0, 12).Gap(6).Radius(7).Center().Shrink(0).
				Label(recLabel).Tooltip(recTip).Transition(hostHoverTransition)

			chipBg := ui.Transparent
			chipBorder := pal.Border
			chipFg := pal.TextMuted
			chipText := i18n.S("点击设置", "Click to set")
			chipWeight := 400
			switch {
			case recording:
				chipBg = pal.AccentSoft
				chipBorder = pal.Accent
				chipFg = pal.Accent
				chipText = i18n.S("按下组合键…", "Press keys…")
				chipWeight = 600
				chip.Shadow(0, 0, 12, 0, pal.Accent.Alpha(0.28))
			case val != "":
				chipBg = pal.ControlBg
				chipBorder = pal.Border
				chipFg = pal.Text
				chipText = val
				chipWeight = 500
				chip.InsetShadow(0, 1, 0, 0, pal.Specular)
				if chip.Pressed() {
					chipBg = pal.CardActive
					chipBorder = pal.BorderStrong
				} else if chip.Hovered() {
					chipBg = pal.CardHover
					chipBorder = pal.BorderStrong
				}
			default:
				if chip.Pressed() {
					chipBg = pal.CardActive
					chipBorder = pal.BorderStrong
					chipFg = pal.Text
				} else if chip.Hovered() {
					chipBg = pal.ControlBg
					chipBorder = pal.BorderStrong
					chipFg = pal.TextSecondary
				}
			}
			chip.Background(chipBg).Border(1, chipBorder)
			chip.Children(func() {
				if recording {
					ui.Box(c).Size(6, 6).Radius(3).Background(pal.Accent).Shrink(0)
				}
				ui.Text(c, chipText).FontSize(12).FontWeight(chipWeight).SingleLine().TextColor(chipFg).
					ContentTransition(ui.ContentTransition{})
			})
			chip.OnClick(func() {
				if recording {
					h.stopRecorder()
					h.statusIsRecorded = false
					h.status = ""
					h.invalidate()
				} else {
					h.startRecording(spec.ID)
				}
			})
		})
		if errMsg != "" {
			ui.Box(c.Key("hk-err-"+spec.ID)).Transition(hostCardTransition).Children(func() {
				ui.Text(c, errMsg).FontSize(11).TextColor(pal.Danger)
			})
		}
	})
}

func (h *settingsView) hotkeyError(idx int) string {
	entry := &h.hotkeys[idx]
	text := strings.TrimSpace(entry.draft)
	if text == "" {
		return ""
	}
	g, err := core.ParseGesture(text)
	if err != nil {
		return err.Error()
	}
	if g.Modifiers == core.ModWin && g.Key == "L" {
		return i18n.S("Win+L 是系统锁屏，不能占用", "Win+L is reserved by Windows Lock Screen")
	}
	if msg := h.app.HotkeyErrorByID(entry.spec.ID); msg != "" {
		return msg
	}
	if entry.spec.Command != "" {
		return h.app.HotkeyError(entry.spec.Command)
	}
	return ""
}

func (h *settingsView) advanced(c *ui.Context, pal pureui.Palette) {
	h.renderUpdateCard(c, pal)

	pureui.SettingCard(c, i18n.S("系统与日志", "System & Logs"), "", pal, func() {
		pureui.SettingRow(c, i18n.S("开机自动启动", "Launch on Startup"), "", pal, func() {
			ui.Switch(c, &h.hostDraft.Advanced.RunOnStartup).Label(i18n.S("开关：开机自动启动", "Toggle: Launch on Startup"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(
			c,
			i18n.S("开机以管理员身份自启（免 UAC）", "Launch Elevated at Logon (No UAC)"),
			i18n.S("通过 Windows 计划任务在登录时以最高权限静默自启，避免每次弹窗且让全局热键在管理员窗口上也可生效", "Register a Windows logon scheduled task with highest privileges to avoid UAC prompts and keep global hotkeys active over elevated windows"),
			pal,
			func() {
				sw := ui.Switch(c, &h.hostDraft.Advanced.RunElevatedOnStartup).Label(i18n.S("开关：开机以管理员身份自启", "Toggle: Launch Elevated on Startup"))
				if sw.Changed() && h.hostDraft.Advanced.RunElevatedOnStartup {
					h.hostDraft.Advanced.RunOnStartup = true
				}
			},
		)
		ui.Divider(c)
		pureui.SettingRowTip(
			c,
			i18n.S("当前运行权限", "Privilege Level"),
			i18n.S("普通权限下，当焦点位于以管理员运行的程序（如 Argus / 任务管理器）上时，Windows 会拦截全局热键（UIPI）", "When running as a standard user, Windows UIPI blocks global hotkeys while an elevated window has focus"),
			pal,
			func() {
				if h.app.IsElevated() {
					pureui.PillBadge(c, i18n.S("管理员权限", "Administrator"), pal.Success, pal.SuccessSoft)
				} else {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						pureui.PillBadge(c, i18n.S("普通权限", "Standard User"), pal.TextMuted, pal.ControlBg)
						elevBtn := ui.ButtonBase(c).Height(26).Padding(0, 10).Radius(7).Gap(5).AlignItems(ui.Center).
							Label(i18n.S("以管理员身份重启", "Restart as Admin")).
							Tooltip(i18n.S("以管理员身份重启 PureUtils", "Restart PureUtils with administrator privileges")).
							InsetShadow(0, 1, 0, 0, pal.Specular).Transition(hostHoverTransition)
						elevBg := pal.ControlBg
						elevBorder := pal.Border
						if elevBtn.Pressed() {
							elevBg = pal.CardActive
							elevBorder = pal.BorderStrong
						} else if elevBtn.Hovered() {
							elevBg = pal.CardHover
							elevBorder = pal.BorderStrong
						}
						elevBtn.Background(elevBg).Border(1, elevBorder)
						elevBtn.Children(func() {
							ui.Icon(c, pureui.IconShield).Size(12, 12).TextColor(pal.TextSecondary)
							ui.Text(c, i18n.S("提权重启", "Elevate")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
						})
						elevBtn.OnClick(func() {
							if err := h.app.RestartAsAdmin(); err != nil {
								h.statusIsRecorded = false
								h.status = i18n.S("提权重启失败: ", "Elevated restart failed: ") + err.Error()
								h.invalidate()
							}
						})
					})
				}
			},
		)
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("记录详细日志", "Verbose Logging"), i18n.S("写入更多调试上下文到每日日志文件以便排查问题", "Write detailed diagnostic context to daily log files"), pal, func() {
			ui.Switch(c, &h.hostDraft.Advanced.VerboseLogging).Label(i18n.S("开关：记录详细日志", "Toggle: Verbose Logging"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(
			c,
			i18n.S("首次使用引导", "Setup Guide"),
			i18n.S("重新打开首次使用向导，查看系统权限、可选组件下载状态以及右键/文件关联配置", "Reopen the guided setup wizard to review privileges, optional engines, and Explorer integration"),
			pal,
			func() {
				pureui.IconButton(c, pureui.IconCompass,
					i18n.S("打开使用引导", "Open Setup Guide"),
					i18n.S("重新打开首次使用引导", "Reopen the setup guide"),
					false, false, pal).OnClick(func() {
					h.app.ShowOnboarding()
				})
			},
		)
	})

	pureui.SettingCard(c, i18n.S("存储与维护", "Storage & Data"), "", pal, func() {
		pureui.SettingRow(c, i18n.S("数据目录", "Data Folder"), h.app.Paths().Home, pal, func() {
			pureui.IconButton(c, pureui.IconFolder,
				i18n.S("打开数据目录", "Open Data Folder"),
				i18n.S("在资源管理器中打开数据目录", "Open data folder in Explorer"),
				false, false, pal).OnClick(func() {
				if err := mygo.Shell.OpenPath(h.app.Paths().Home); err != nil {
					h.statusIsRecorded = false
					h.status = i18n.S("打开目录失败: ", "Failed to open folder: ") + err.Error()
				}
				h.invalidate()
			})
		})
	})

	pureui.SettingCardTip(c, i18n.S("已安装模块", "Installed Modules"), i18n.S("可实时开启或关闭已安装的组件，保存后立即生效（无需重启）；精简构建未包含的组件无法开启", "Enable or disable modules live without restarting; excluded modules in Core builds cannot be enabled"), pal, func() {
		type builtinRow struct {
			id        string
			shortName string
			mod       core.ModuleID
			title     string
			desc      string
			compiled  bool
			draftPtr  *bool
		}
		builtins := []builtinRow{
			{"pureshot", "PureShot", core.ModuleCapture, "PureShot", i18n.S("区域/整屏/滚动长截图、9 种标注与置顶悬浮贴图", "Region/full-screen/scrolling capture, 9 annotations & pins"), h.app.compiled.Capture, &h.modDraft.Capture},
			{"purerecord", "PureRecord", core.ModuleRecord, i18n.S("PureRecord（测试）", "PureRecord (Beta)"), i18n.S("区域/窗口/全屏/游戏录屏、实时边框提示与微信预设直发", "Region/window/fullscreen/game recording, live border & WeChat export"), h.app.compiled.Record, &h.modDraft.Record},
			{"pureclip", "PureClip", core.ModuleHistory, "PureClip", i18n.S("自动监听文本/富文本/图片/文件并持久化检索", "Auto-capture text/rich text/images/files with instant search"), h.app.compiled.History, &h.modDraft.History},
			{"pureimage", "PureImage", core.ModuleViewer, "PureImage", i18n.S("支持 JPEG Turbo/HEIC/AVIF/JXL/RAW、动图与资源管理器空格预览", "JPEG Turbo/HEIC/AVIF/JXL/RAW, animations & Explorer space preview"), h.app.compiled.Viewer, &h.modDraft.Viewer},
			{"purevideo", "PureVideo", core.ModuleVideo, "PureVideo", i18n.S("内置 libmpv 硬件解码，支持 21 种常见视频格式与外挂字幕", "Built-in libmpv hardware decoding for 21 formats & external subtitles"), h.app.compiled.Video, &h.modDraft.Video},
			{"purezip", "PureZip", core.ModuleZip, "PureZip", i18n.S("浏览/智能解压/多线程压缩/加密/右键菜单与文件关联", "Browse, smart extract, multi-threaded compress, encrypt & shell integration"), h.app.compiled.Zip, &h.modDraft.Zip},
			{"puremonitor", "PureMonitor", core.ModuleMonitor, "PureMonitor", i18n.S("任务栏/悬浮窗系统状态监控、硬件配置详情与游戏帧率 HUD", "Taskbar/floating system monitor, hardware specs & game FPS HUD"), h.app.compiled.Monitor, &h.modDraft.Monitor},
			{"purefind", "PureFind", core.ModuleFind, "PureFind", i18n.S("全盘文件与应用极速搜索（自研 NTFS USN 引擎与拼音检索）", "Instant global file & app search with native NTFS USN engine & Pinyin"), h.app.compiled.Find, &h.modDraft.Find},
			{"puretune", "PureTune", core.ModuleTune, "PureTune", i18n.S("系统与 Edge 优化精简（预配置清理、按需提权与快照还原）", "System & Edge optimizer (presets, on-demand elevation & snapshot rollback)"), h.app.compiled.Tune, &h.modDraft.Tune},
		}
		installed := h.app.InstalledModules()
		seen := map[string]bool{}
		for i, b := range builtins {
			if i > 0 {
				ui.Divider(c)
			}
			seen[b.id] = true
			active := h.app.ModuleEnabled(b.mod)
			pureui.SettingRowTip(c, b.title, b.desc, pal, func() {
				switch {
				case !b.compiled:
					pureui.PillBadge(c, i18n.S("精简构建未包含", "Not in Core build"), pal.TextMuted, pal.ControlBg)
				case h.app.custom:
					if active {
						pureui.PillBadge(c, i18n.S("已启用", "Enabled"), pal.Success, pal.SuccessSoft)
					} else {
						pureui.PillBadge(c, i18n.S("未启用", "Disabled"), pal.TextMuted, pal.ControlBg)
					}
				case !installed.Enabled(b.mod):
					pureui.PillBadge(c, i18n.S("未安装", "Not Installed"), pal.TextMuted, pal.ControlBg)
				default:
					ui.Switch(c, b.draftPtr).Label(i18n.S("开关：启用 ", "Toggle: Enable ") + b.shortName)
				}
			})
		}
		for _, p := range h.app.snapshotPlugins() {
			info := p.Info()
			if seen[info.ID] {
				continue
			}
			ui.Divider(c)
			pureui.SettingRowTip(c, info.Name, info.Description, pal, func() {
				pureui.PillBadge(c, i18n.S("已启用", "Enabled"), pal.Success, pal.SuccessSoft)
			})
		}
	})
}

func (h *settingsView) draftUpdateConfig() config.UpdateConfig {
	cfg := h.hostDraft.Update
	cfg.Channel = updateChannelFromIndex(h.updateChannelIdx)
	cfg.CheckIntervalHours = updateIntervalFromIndex(h.updateIntervalIdx)
	return cfg
}

func (h *settingsView) renderUpdateCard(c *ui.Context, pal pureui.Palette) {
	var snap UpdateSnapshot
	if h.app.updater != nil {
		snap = h.app.updater.Snapshot()
	} else {
		snap = UpdateSnapshot{
			Status:         UpdateIdle,
			CurrentVersion: core.AppVersion,
		}
	}

	sub := i18n.F("当前版本 v%s · %s", "Current v%s · %s", core.ShortVersion(snap.CurrentVersion), UpdateChannelLabel(updateChannelFromIndex(h.updateChannelIdx)))
	if !snap.LastCheck.IsZero() {
		sub += i18n.S(" · 上次检查 ", " · Last checked ") + snap.LastCheck.Format("01-02 15:04")
	}

	pureui.SettingCard(c, i18n.S("软件更新", "Software Updates"), sub, pal, func() {
		badgeLabel := i18n.S("未检查", "Not Checked")
		badgeFg, badgeBg := pal.TextMuted, pal.ControlBg
		statusTitle := i18n.S("版本状态", "Version Status")
		statusDesc := ""
		switch snap.Status {
		case UpdateChecking:
			badgeLabel = i18n.S("检查中…", "Checking…")
			badgeFg, badgeBg = pal.Accent, pal.AccentSoft
			statusDesc = snap.Stage
		case UpdateUpToDate:
			badgeLabel = i18n.S("已是最新", "Up to Date")
			badgeFg, badgeBg = pal.Success, pal.SuccessSoft
			statusDesc = i18n.S("当前已是最新版本 v", "You are on the latest version v") + core.ShortVersion(snap.CurrentVersion)
		case UpdateAvailable:
			badgeLabel = i18n.S("有新版本", "Update Available")
			badgeFg, badgeBg = pal.Accent, pal.AccentSoft
			if snap.Release != nil {
				if snap.Release.Prerelease {
					badgeLabel = i18n.S("有测试版", "Beta Available")
					badgeFg, badgeBg = pal.Warning, pal.WarningSoft
					statusTitle = i18n.S("发现测试版 ", "New Beta ") + snap.Release.TagName
				} else {
					statusTitle = i18n.S("发现新版本 ", "New Version ") + snap.Release.TagName
				}
				if snap.Release.AssetSize > 0 {
					statusDesc = i18n.F("安装包：%s（%.1f MB）", "Package: %s (%.1f MB)", snap.Release.AssetName, float64(snap.Release.AssetSize)/(1024*1024))
				} else {
					statusDesc = i18n.S("安装包：", "Package: ") + snap.Release.AssetName
				}
			}
		case UpdateDownloading:
			badgeLabel = i18n.S("正在下载", "Downloading")
			badgeFg, badgeBg = pal.Accent, pal.AccentSoft
			if snap.Release != nil {
				statusTitle = i18n.S("正在下载 ", "Downloading ") + snap.Release.TagName
			}
			statusDesc = snap.Stage
		case UpdateReady:
			badgeLabel = i18n.S("待安装", "Ready")
			badgeFg, badgeBg = pal.Success, pal.SuccessSoft
			if snap.Release != nil {
				statusTitle = i18n.F("新版本 %s 已就绪", "Version %s Ready", snap.Release.TagName)
			}
		case UpdateInstalling:
			badgeLabel = i18n.S("正在安装…", "Installing…")
			badgeFg, badgeBg = pal.Accent, pal.AccentSoft
			statusDesc = snap.Stage
		case UpdateError:
			badgeLabel = i18n.S("检查异常", "Error")
			badgeFg, badgeBg = pal.Danger, pal.DangerSoft
			if snap.Err != "" {
				statusDesc = snap.Err
			} else {
				statusDesc = snap.Stage
			}
		}

		ui.Row(c).AlignItems(ui.Center).Gap(12).Padding(1, 0).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, statusTitle).FontSize(13).FontWeight(500).TextColor(pal.Text).ContentTransition(ui.ContentTransition{})
				if statusDesc != "" {
					ui.Text(c, statusDesc).FontSize(11).TextColor(pal.TextMuted).ContentTransition(ui.ContentTransition{})
				}
			})
			ui.Row(c).Padding(2, 8).Radius(999).Background(badgeBg).AlignItems(ui.Center).Shrink(0).
				Transition(hostHoverTransition).Children(func() {
				ui.Text(c, badgeLabel).FontSize(10).FontWeight(600).SingleLine().TextColor(badgeFg).
					ContentTransition(ui.ContentTransition{})
			})
		})

		if snap.Release != nil && strings.TrimSpace(snap.Release.Body) != "" &&
			(snap.Status == UpdateAvailable || snap.Status == UpdateDownloading || snap.Status == UpdateReady) {
			highlights, totalHighlights := summarizeUpdateNotes(snap.Release.Body, i18n.Current() == i18n.LangEN, 3)
			if len(highlights) > 0 {
				ui.Column(c.Key("update-notes-card")).FillWidth().Padding(10, 12).Gap(5).Radius(9).
					Background(pal.BgInset).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
					Transition(hostCardTransition).Children(func() {
					for _, item := range highlights {
						ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Start).Children(func() {
							ui.Box(c).Size(4, 4).Radius(2).Margin(6, 0, 0, 0).Background(pal.Accent).Shrink(0)
							ui.Text(c, item).FontSize(11.5).LineHeight(1.45).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
						})
					}
					if extra := totalHighlights - len(highlights); extra > 0 {
						ui.Text(c, i18n.F("另有 %d 项变更", "+%d more", extra)).
							FontSize(10.5).TextColor(pal.TextMuted).Padding(2, 0, 0, 11).
							Tooltip(i18n.S("点击查看详情打开完整更新说明", "Click View Details for full release notes"))
					}
				})
			}
		}

		if snap.Status == UpdateDownloading {
			pct := 0.0
			if snap.TotalBytes > 0 {
				pct = float64(snap.DoneBytes) / float64(snap.TotalBytes)
				if pct > 1 {
					pct = 1
				}
			}
			ui.Column(c.Key("update-progress-block")).Gap(6).FillWidth().Transition(hostCardTransition).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, snap.Stage).FontSize(11.5).FontWeight(500).TextColor(pal.Text).Grow(1).MinWidth(0).
						ContentTransition(ui.ContentTransition{})
					if snap.TotalBytes > 0 {
						ui.Text(c, fmt.Sprintf("%.1f MB / %.1f MB",
							float64(snap.DoneBytes)/(1024*1024),
							float64(snap.TotalBytes)/(1024*1024),
						)).FontSize(11).TextColor(pal.TextSecondary).Shrink(0)
					} else if snap.DoneBytes > 0 {
						ui.Text(c, fmt.Sprintf("%.1f MB", float64(snap.DoneBytes)/(1024*1024))).
							FontSize(11).TextColor(pal.TextSecondary).Shrink(0)
					}
				})
				ui.Progress(c, pct).FillWidth().Height(6).Radius(3)
			})
		}

		ui.Row(c).Gap(8).Wrap().Children(func() {
			switch snap.Status {
			case UpdateDownloading:
				pureui.IconButton(c, pureui.IconXCircle,
					i18n.S("取消下载", "Cancel Download"), i18n.S("取消下载", "Cancel download"),
					false, true, pal).OnClick(func() {
					h.app.CancelUpdateDownload()
				})
			case UpdateReady:
				ui.PrimaryButton(c, i18n.S("立即安装并重启", "Install & Restart")).OnClick(func() {
					if err := h.app.InstallUpdate(); err != nil {
						h.statusIsRecorded = false
						h.status = i18n.S("安装更新失败: ", "Failed to install update: ") + err.Error()
						h.invalidate()
					}
				})
				if snap.Release != nil && snap.Release.HTMLURL != "" {
					urlStr := snap.Release.HTMLURL
					pureui.IconButton(c, pureui.IconExternalLink,
						i18n.S("查看详情", "View Details"),
						i18n.S("打开 GitHub Release 完整更新说明", "Open full release notes on GitHub"),
						false, false, pal).OnClick(func() {
						if !h.app.headless {
							_ = mygo.Shell.OpenExternal(urlStr)
						}
					})
				}
			case UpdateAvailable:
				ui.PrimaryButton(c, i18n.S("下载更新", "Download Update")).OnClick(func() {
					h.app.DownloadUpdate()
				})
				if snap.Release != nil && snap.Release.TagName != "" {
					tag := snap.Release.TagName
					pureui.IconButton(c, pureui.IconEyeOff,
						i18n.S("忽略此版本", "Skip Version"),
						i18n.S("忽略此版本更新提示", "Skip prompt for this version"),
						false, false, pal).OnClick(func() {
						h.statusIsRecorded = false
						if err := h.app.SkipUpdateVersion(tag); err != nil {
							h.status = i18n.S("记录忽略版本失败: ", "Failed to skip version: ") + err.Error()
						} else {
							h.status = i18n.S("已忽略后台提示：", "Skipped background prompt for ") + tag
							h.hostOrig.Update.SkippedVersion = tag
							h.hostDraft.Update.SkippedVersion = tag
						}
						h.invalidate()
					})
				}
				if snap.Release != nil && snap.Release.HTMLURL != "" {
					urlStr := snap.Release.HTMLURL
					pureui.IconButton(c, pureui.IconExternalLink,
						i18n.S("查看详情", "View Details"),
						i18n.S("打开 GitHub Release 完整更新说明", "Open full release notes on GitHub"),
						false, false, pal).OnClick(func() {
						if !h.app.headless {
							_ = mygo.Shell.OpenExternal(urlStr)
						}
					})
				}
				pureui.IconButton(c, pureui.IconRefreshCw,
					i18n.S("重新检查", "Recheck"), i18n.S("重新检查更新", "Recheck for updates"),
					false, false, pal).OnClick(func() {
					h.app.CheckForUpdatesWithConfig(h.draftUpdateConfig(), true)
				})
			default:
				busy := snap.Status == UpdateChecking || snap.Status == UpdateInstalling
				ui.PrimaryButton(c, i18n.S("检查更新", "Check for Updates")).Disabled(busy).OnClick(func() {
					h.app.CheckForUpdatesWithConfig(h.draftUpdateConfig(), true)
				})
			}
		})

		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("自动检查更新", "Auto-Check Updates"), i18n.S("定期在后台静默检查 GitHub Releases 新版本（仅在有新版本时提醒）", "Silently check GitHub Releases on schedule and notify only when a new version appears"), pal, func() {
			ui.Switch(c, &h.hostDraft.Update.AutoCheck).Label(i18n.S("开关：自动检查更新", "Toggle: Auto-Check Updates"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("发现新版本后自动下载", "Auto-Download Updates"), i18n.S("在后台通过所选镜像提前下载并校验安装包，待您点击安装时一键升级", "Pre-download and verify installers in the background for one-click install"), pal, func() {
			ui.Switch(c, &h.hostDraft.Update.AutoDownload).Label(i18n.S("开关：自动下载更新", "Toggle: Auto-Download Updates"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("更新渠道", "Update Channel"), i18n.S("稳定版仅推送正式版本；测试版（Beta）可抢先体验新功能与性能优化", "Stable receives official releases only; Beta includes pre-releases for early testing"), pal, func() {
			seg := ui.Segmented(c, &h.updateChannelIdx, i18n.S("稳定版", "Stable"), i18n.S("测试版 (Beta)", "Beta")).Label(i18n.S("更新渠道", "Update Channel"))
			seg.Border(0, ui.Transparent)
			if seg.Changed() {
				h.hostDraft.Update.Channel = updateChannelFromIndex(h.updateChannelIdx)
			}
		})
		ui.Divider(c)
		opts := UpdateDownloadSourceLabels()
		curSourceLabel := UpdateSourceLabel(h.hostDraft.Update.DownloadSource)
		pureui.SettingRowTip(c, i18n.S("更新下载源", "Download Source"), i18n.S("推荐保持「自动优选」，依次尝试加速镜像与 GitHub 官方源", "Auto tries mirrors before official GitHub"), pal, func() {
			sel := ui.Select(c, &curSourceLabel, opts).Width(220).Label(i18n.S("更新下载源", "Download Source"))
			sel.Border(0, ui.Transparent)
			if sel.Changed() {
				h.hostDraft.Update.DownloadSource = UpdateSourceIDFromLabel(curSourceLabel)
			}
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("检查频率", "Check Interval"), "", pal, func() {
			seg := ui.Segmented(c, &h.updateIntervalIdx, i18n.S("6 小时", "6h"), i18n.S("每天", "Daily"), i18n.S("3 天", "3d"), i18n.S("每周", "Weekly")).Label(i18n.S("更新检查频率", "Update Check Interval"))
			seg.Border(0, ui.Transparent)
			if seg.Changed() {
				h.hostDraft.Update.CheckIntervalHours = updateIntervalFromIndex(h.updateIntervalIdx)
			}
		})
	})
}

func (h *settingsView) startRecording(id string) {
	if h.recorder != nil {
		h.stopRecorder()
	}
	h.app.SuspendHotkeys()
	rec, err := platform.StartHotkeyRecorder()
	if err != nil {
		h.app.ReloadHotkeys()
		h.statusIsRecorded = false
		h.status = i18n.S("无法录制: ", "Cannot start recorder: ") + err.Error()
		h.invalidate()
		return
	}
	h.recorder = rec
	h.recordingID = id
	h.recordingErr = ""
	h.app.SetGlobalHookSuppressed("host:hotkey-recorder", true)
	h.statusIsRecorded = false
	h.status = i18n.S("正在录制，请按下组合键（Esc 取消）", "Recording… press keys (Esc to cancel)")
	h.invalidate()
	go func() {
		for res := range rec.Results() {
			mygo.RunOnMain(func() {
				if h.recorder == rec {
					h.onRecording(res)
				}
			})
		}
		mygo.RunOnMain(func() {
			if h.recorder != rec {
				return
			}
			h.recorder = nil
			h.recordingID = ""
			h.recordingErr = ""
			h.app.SetGlobalHookSuppressed("host:hotkey-recorder", false)
			h.app.ReloadHotkeys()
			h.invalidate()
		})
	}()
}

func (h *settingsView) onRecording(res platform.HotkeyResult) {
	if h.closed || h.recordingID == "" {
		return
	}
	switch {
	case res.Canceled:
		h.statusIsRecorded = false
		h.status = i18n.S("已取消录制", "Recording canceled")
		h.recordingID = ""
		h.recordingErr = ""
	case res.Err != "":
		h.statusIsRecorded = false
		h.recordingErr = res.Err
		h.status = res.Err
	case !res.Gesture.Empty():
		for i := range h.hotkeys {
			if h.hotkeys[i].spec.ID == h.recordingID {
				h.hotkeys[i].draft = res.Gesture.String()
				break
			}
		}
		h.statusIsRecorded = true
		if core.RequiresTakeover(res.Gesture) && !h.hostDraft.Hotkeys.TakeoverWinKeys {
			h.hostDraft.Hotkeys.TakeoverWinKeys = true
			h.status = i18n.F("已录制: %s（已自动开启 Win 组合键接管，点击保存生效）", "Recorded: %s (Win hotkey takeover enabled; click Save)", res.Gesture.String())
		} else {
			h.status = i18n.F("已录制: %s（点击保存生效）", "Recorded: %s (click Save to apply)", res.Gesture.String())
		}
		h.recordingID = ""
		h.recordingErr = ""
	}
	if h.recordingID == "" {
		h.app.SetGlobalHookSuppressed("host:hotkey-recorder", false)
		h.app.ReloadHotkeys()
	}
	h.invalidate()
}

func (h *settingsView) stopRecorder() {
	if h.recorder != nil {
		rec := h.recorder
		h.recorder = nil
		h.recordingID = ""
		h.recordingErr = ""
		rec.Close()
		h.app.SetGlobalHookSuppressed("host:hotkey-recorder", false)
		h.app.ReloadHotkeys()
	}
}

func (h *settingsView) isDirty() bool {
	if h.hostDraft.Appearance.Theme != h.hostOrig.Appearance.Theme ||
		h.hostDraft.Appearance.Language != h.hostOrig.Appearance.Language ||
		h.hostDraft.Hotkeys.TakeoverWinKeys != h.hostOrig.Hotkeys.TakeoverWinKeys ||
		h.hostDraft.Advanced.RunOnStartup != h.hostOrig.Advanced.RunOnStartup ||
		h.hostDraft.Advanced.RunElevatedOnStartup != h.hostOrig.Advanced.RunElevatedOnStartup ||
		h.hostDraft.Advanced.VerboseLogging != h.hostOrig.Advanced.VerboseLogging ||
		h.hostDraft.Launcher.Enabled != h.hostOrig.Launcher.Enabled ||
		int(h.launcherMax) != h.hostOrig.Launcher.MaxResults ||
		h.hostDraft.Update.AutoCheck != h.hostOrig.Update.AutoCheck ||
		h.hostDraft.Update.AutoDownload != h.hostOrig.Update.AutoDownload ||
		h.hostDraft.Update.CheckIntervalHours != h.hostOrig.Update.CheckIntervalHours ||
		h.hostDraft.Update.Channel != h.hostOrig.Update.Channel ||
		h.hostDraft.Update.DownloadSource != h.hostOrig.Update.DownloadSource ||
		(!h.app.custom && h.modDraft != h.modOrig) {
		return true
	}
	for i := range h.hotkeys {
		if strings.TrimSpace(h.hotkeys[i].draft) != strings.TrimSpace(h.hotkeys[i].orig) {
			return true
		}
	}
	for _, sec := range h.sections {
		if sec.pluginView != nil && sec.pluginView.Dirty() {
			return true
		}
	}
	return false
}

func (h *settingsView) pluginActiveInDraft(pluginID string) bool {
	if pluginID == "" {
		return true
	}
	p := h.app.PluginByID(pluginID)
	if p == nil {
		return false
	}
	if h.app.custom {
		return true
	}
	mod := p.Info().ModuleID
	if mod == "" {
		return true
	}
	return h.modDraft.Enabled(mod)
}

func (h *settingsView) save(c *ui.Context) {
	h.saving = true
	defer func() { h.saving = false }()
	h.stopRecorder()
	h.statusIsRecorded = false
	prevLang := i18n.Current()

	modulesChanged := !h.app.custom && h.modDraft != h.modOrig
	if modulesChanged && h.app.InstalledModules().Any() && !h.modDraft.Any() {
		h.status = i18n.S("请至少保留一个已启用的功能组件", "Keep at least one module enabled")
		h.invalidate()
		return
	}

	normalizedHotkeys := make([]string, len(h.hotkeys))
	hasWinHotkey := false
	for i := range h.hotkeys {
		if !h.pluginActiveInDraft(h.hotkeys[i].pluginID) {
			normalizedHotkeys[i] = strings.TrimSpace(h.hotkeys[i].orig)
			continue
		}
		raw := strings.TrimSpace(h.hotkeys[i].draft)
		if raw == "" {
			normalizedHotkeys[i] = ""
			continue
		}
		g, err := core.ParseGesture(raw)
		if err != nil {
			h.status = i18n.S("热键无效: ", "Invalid shortcut: ") + err.Error()
			h.invalidate()
			return
		}
		if g.Modifiers == core.ModWin && g.Key == "L" {
			h.status = i18n.S("热键无效: Win+L 是系统锁屏，不能占用", "Invalid shortcut: Win+L is reserved by Windows Lock Screen")
			h.invalidate()
			return
		}
		if core.RequiresTakeover(g) {
			hasWinHotkey = true
		}
		normalizedHotkeys[i] = g.String()
	}

	for _, sec := range h.sections {
		if sec.pluginView != nil && h.pluginActiveInDraft(sec.pluginID) {
			if err := sec.pluginView.Validate(); err != nil {
				h.status = err.Error()
				h.invalidate()
				return
			}
		}
	}

	nextHost := h.app.HostConfig()
	nextHost.Appearance.Theme = themeKeyFromIndex(h.themeIdx)
	nextHost.Appearance.Language = langPrefFromIndex(h.langIdx)
	nextHost.Hotkeys.TakeoverWinKeys = h.hostDraft.Hotkeys.TakeoverWinKeys
	if hasWinHotkey && !h.hostOrig.Hotkeys.TakeoverWinKeys && !h.hostDraft.Hotkeys.TakeoverWinKeys {
		nextHost.Hotkeys.TakeoverWinKeys = true
	}
	nextHost.Advanced.RunOnStartup = h.hostDraft.Advanced.RunOnStartup
	nextHost.Advanced.RunElevatedOnStartup = h.hostDraft.Advanced.RunElevatedOnStartup
	nextHost.Advanced.VerboseLogging = h.hostDraft.Advanced.VerboseLogging
	nextHost.Launcher.Enabled = h.hostDraft.Launcher.Enabled
	nextHost.Launcher.MaxResults = int(h.launcherMax)
	nextHost.Update.AutoCheck = h.hostDraft.Update.AutoCheck
	nextHost.Update.AutoDownload = h.hostDraft.Update.AutoDownload
	nextHost.Update.CheckIntervalHours = updateIntervalFromIndex(h.updateIntervalIdx)
	nextChannel := updateChannelFromIndex(h.updateChannelIdx)
	channelChanged := nextChannel != h.hostOrig.Update.Channel
	nextHost.Update.Channel = nextChannel
	nextHost.Update.DownloadSource = h.hostDraft.Update.DownloadSource
	if !h.app.custom {
		installed := h.app.InstalledModules()
		for _, mod := range []core.ModuleID{core.ModuleCapture, core.ModuleRecord, core.ModuleHistory, core.ModuleViewer, core.ModuleVideo, core.ModuleZip, core.ModuleMonitor, core.ModuleFind, core.ModuleTune} {
			if installed.Enabled(mod) {
				nextHost.SetModuleDisabled(mod, !h.modDraft.Enabled(mod))
			}
		}
	}
	if err := h.app.SaveHostConfig(nextHost); err != nil {
		h.hostOrig = h.app.HostConfig()
		h.hostDraft.Advanced.RunElevatedOnStartup = h.hostOrig.Advanced.RunElevatedOnStartup
		h.status = i18n.S("保存失败: ", "Failed to save: ") + err.Error()
		h.invalidate()
		return
	}

	for i := range h.hotkeys {
		if h.hotkeys[i].pluginID != "" && h.app.PluginByID(h.hotkeys[i].pluginID) == nil {
			continue
		}
		var cur string
		if h.hotkeys[i].spec.CurrentGesture != nil {
			cur = strings.TrimSpace(h.hotkeys[i].spec.CurrentGesture())
		}
		if normalizedHotkeys[i] != cur && h.hotkeys[i].spec.SetGesture != nil {
			if err := h.hotkeys[i].spec.SetGesture(normalizedHotkeys[i]); err != nil {
				h.status = i18n.F("保存热键 %s 失败: %v", "Failed to save shortcut %s: %v", h.hotkeys[i].spec.Label, err)
				h.invalidate()
				return
			}
		}
		h.hotkeys[i].draft = normalizedHotkeys[i]
	}

	for _, sec := range h.sections {
		if sec.pluginView != nil && sec.pluginView.Dirty() {
			if sec.pluginID != "" && h.app.PluginByID(sec.pluginID) == nil {
				continue
			}
			if err := sec.pluginView.Save(); err != nil {
				h.status = i18n.F("保存 %s 设置失败: %v", "Failed to save %s settings: %v", sec.title, err)
				h.invalidate()
				return
			}
		}
	}

	h.app.ReloadHotkeys()
	h.app.RebuildTray()
	langChanged := i18n.Current() != prevLang
	if modulesChanged || langChanged {
		prevSection := h.section
		h.buildSections()
		h.selectSection(prevSection)
		if h.win != nil {
			h.win.SetTitle(i18n.S("PureUtils 设置", "PureUtils Settings"))
		}
	}
	h.loadFromHost()
	h.status = i18n.S("设置已保存", "Settings saved")
	if c != nil {
		c.Toast(h.status)
	}
	if channelChanged && !h.app.headless && h.app.updater != nil {
		h.app.CheckForUpdates(true)
	}
	h.invalidate()
}

func (h *settingsView) close() {
	h.stopRecorder()
	h.closed = true
	if h.win != nil {
		h.win.Close()
	}
}

func (h *settingsView) invalidate() {
	if h.win != nil {
		h.win.Invalidate()
	}
}

func langIndex(pref string) int {
	switch i18n.NormalizePref(pref) {
	case i18n.PrefZH:
		return 1
	case i18n.PrefEN:
		return 2
	default:
		return 0
	}
}

func langPrefFromIndex(idx int) string {
	switch idx {
	case 1:
		return i18n.PrefZH
	case 2:
		return i18n.PrefEN
	default:
		return i18n.PrefAuto
	}
}

func themeIndex(theme string) int {
	switch strings.ToLower(theme) {
	case "light":
		return 1
	case "dark":
		return 2
	default:
		return 0
	}
}

func themeKeyFromIndex(idx int) string {
	switch idx {
	case 1:
		return "light"
	case 2:
		return "dark"
	default:
		return "system"
	}
}

func clampInt(v, lo, hi int) int {
	if lo > hi {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func updateIntervalIndex(hours int) int {
	switch hours {
	case 6:
		return 0
	case 72:
		return 2
	case 168:
		return 3
	default:
		return 1
	}
}

func updateIntervalFromIndex(idx int) int {
	switch idx {
	case 0:
		return 6
	case 2:
		return 72
	case 3:
		return 168
	default:
		return 24
	}
}

func updateChannelIndex(ch string) int {
	if normalizeUpdateChannel(ch) == UpdateChannelBeta {
		return 1
	}
	return 0
}

func updateChannelFromIndex(idx int) string {
	if idx == 1 {
		return UpdateChannelBeta
	}
	return UpdateChannelStable
}

var (
	mdLinkPattern     = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	mdBoldLeadPattern = regexp.MustCompile(`^\*\*([^*]+)\*\*\s*[:：\-—]\s*(.+)$`)
	mdListLeadPattern = regexp.MustCompile(`^(?:[-*•]|\d+\.)\s+`)
)

// summarizeUpdateNotes extracts up to maxItems short, clean, single-language
// highlight lines from a GitHub Release markdown body, skipping alert callouts,
// HTML comments, and installer/checksum footers.
func summarizeUpdateNotes(body string, isEN bool, maxItems int) ([]string, int) {
	if maxItems <= 0 {
		maxItems = 3
	}
	normalized := strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "\n")
	if normalized == "" {
		return nil, 0
	}

	var zhItems, enItems []string
	inComment := false
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "<!--") {
			if !strings.Contains(line, "-->") {
				inComment = true
			}
			continue
		}
		if inComment {
			if strings.Contains(line, "-->") {
				inComment = false
			}
			continue
		}
		// Skip blockquote callouts ([!NOTE] / beta disclaimer), headings, and rules.
		if strings.HasPrefix(line, ">") || strings.HasPrefix(line, "#") || isMarkdownRule(line) {
			continue
		}
		// Skip installer asset / checksum / changelog footer lines.
		lower := strings.ToLower(line)
		if strings.Contains(lower, "sha-256") ||
			strings.Contains(lower, "setup.exe") ||
			strings.Contains(lower, "setup-full.exe") ||
			strings.Contains(lower, "**changelog**") ||
			strings.HasPrefix(lower, "changelog:") ||
			(strings.Contains(lower, "https://github.com/") && strings.Contains(lower, "/compare/")) {
			continue
		}

		if mdListLeadPattern.MatchString(line) {
			line = mdListLeadPattern.ReplaceAllString(line, "")
		}
		// Prefer the bold lead-in headline so each line stays short and scannable.
		if m := mdBoldLeadPattern.FindStringSubmatch(line); len(m) == 3 {
			line = m[1]
		}
		line = cleanMarkdownInline(line)
		if line == "" {
			continue
		}
		line = trimSummaryLine(line, 64)
		if containsHan(line) {
			zhItems = append(zhItems, line)
		} else {
			enItems = append(enItems, line)
		}
	}

	chosen := zhItems
	if isEN {
		if len(enItems) > 0 {
			chosen = enItems
		}
	} else if len(zhItems) == 0 {
		chosen = enItems
	}
	total := len(chosen)
	if total == 0 {
		return nil, 0
	}
	if total > maxItems {
		return chosen[:maxItems], total
	}
	return chosen, total
}

func isMarkdownRule(line string) bool {
	if len(line) < 3 {
		return false
	}
	ch := line[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	for i := 0; i < len(line); i++ {
		if line[i] != ch && line[i] != ' ' {
			return false
		}
	}
	return true
}

func cleanMarkdownInline(s string) string {
	s = mdLinkPattern.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "*", "")
	return strings.TrimSpace(s)
}

func trimSummaryLine(s string, maxRunes int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= maxRunes {
		return string(r)
	}
	return strings.TrimSpace(string(r[:maxRunes])) + "…"
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
