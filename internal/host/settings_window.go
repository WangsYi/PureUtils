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
	settingsNavPill    struct{}
	settingsNavBg      struct{}
	settingsSearchSelBg struct{}
)

type settingsSearchEntry struct {
	ID           string
	SectionID    string
	SectionLabel string
	Title        string
	Subtitle     string
	Icon         *ui.SVG
	Keywords     []string
	ExpandTarget string
}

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
	case "pureedit":
		return i18n.S("文本编辑", "Editor")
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
	case "pureedit":
		return "PureEdit"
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

	searchQuery     string
	searchHandle    ui.Handle
	searchSel       int
	searchDismissed bool
	searchEntries   []settingsSearchEntry

	hotkeysExpanded        bool
	hotkeysToggled         bool
	updateSettingsExpanded bool
	updateSettingsToggled  bool
	modulesExpanded        bool
	modulesToggled         bool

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
		TitleBarHeight: 44,
		Content:        ui.View(h.view),
	})
	platform.ApplyWin10HiddenTitleBarFrameFix(platform.HWND(win.NativeHandle()))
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
		app:                    a,
		section:                "general",
		hotkeysExpanded:        true,
		updateSettingsExpanded: true,
		modulesExpanded:        true,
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
	h.buildSearchIndex()
}

type pluginSearchSpec struct {
	Keywords []string
}

var settingsPluginSearchTable = map[string]pluginSearchSpec{
	"pureshot":    {Keywords: []string{"pureshot", "screenshot", "capture", "pin", "ocr", "annotate", "scroll", "save", "folder", "截图", "贴图", "长截图", "标注", "保存目录"}},
	"purerecord":  {Keywords: []string{"purerecord", "record", "screen", "fps", "mp4", "gif", "audio", "mic", "wechat", "录屏", "录制", "帧率", "麦克风", "微信"}},
	"pureclip":    {Keywords: []string{"pureclip", "clipboard", "history", "paste", "image", "text", "favorite", "剪贴板", "历史", "粘贴", "图片", "文本", "收藏"}},
	"pureimage":   {Keywords: []string{"pureimage", "image", "viewer", "photo", "space", "preview", "raw", "heic", "avif", "看图", "图片", "空格预览", "相册", "缩略图"}},
	"purevideo":   {Keywords: []string{"purevideo", "video", "player", "mpv", "subtitle", "hardware", "decode", "视频", "播放器", "字幕", "硬解", "倍速"}},
	"purezip":     {Keywords: []string{"purezip", "zip", "archive", "extract", "compress", "7z", "rar", "context", "shell", "压缩", "解压", "归档", "右键菜单", "文件关联"}},
	"puremonitor": {Keywords: []string{"puremonitor", "monitor", "hardware", "cpu", "gpu", "ram", "fps", "hud", "taskbar", "temp", "硬件监控", "任务栏", "帧率", "温度", "内存"}},
	"purefind":    {Keywords: []string{"purefind", "find", "search", "file", "ntfs", "usn", "pinyin", "index", "文件搜索", "搜索", "全盘", "索引", "拼音"}},
	"puretune":    {Keywords: []string{"puretune", "tune", "optimizer", "edge", "policy", "cleanup", "snapshot", "rollback", "系统优化", "优化", "精简", "策略", "快照"}},
	"pureedit":    {Keywords: []string{"pureedit", "edit", "editor", "notepad", "markdown", "md", "text", "code", "diff", "syntax", "编辑器", "文本", "记事本", "代码", "对比", "高亮"}},
}

func settingsPluginSearchKeywords(id string) []string {
	return settingsPluginSearchTable[id].Keywords
}

func (h *settingsView) buildSearchIndex() {
	genLabel := i18n.S("常规", "General")
	advLabel := i18n.S("高级", "Advanced")

	entries := []settingsSearchEntry{
		{
			ID:           "general.theme",
			SectionID:    "general",
			SectionLabel: genLabel,
			Title:        i18n.S("主题模式", "Theme"),
			Subtitle:     i18n.S("浅色、深色与跟随系统", "Light, Dark, and System"),
			Icon:         iconWinUIPalette,
			Keywords:     []string{"theme", "dark", "light", "system", "appearance", "mica", "color", "主题", "深色", "浅色", "外观", "跟随系统"},
		},
		{
			ID:           "general.language",
			SectionID:    "general",
			SectionLabel: genLabel,
			Title:        i18n.S("界面语言", "Language"),
			Subtitle:     i18n.S("自动、简体中文与 English", "Auto, Simplified Chinese, English"),
			Icon:         iconWinUIGlobe,
			Keywords:     []string{"language", "locale", "i18n", "chinese", "english", "语言", "界面语言", "中文", "英文"},
		},
		{
			ID:           "general.launcher",
			SectionID:    "general",
			SectionLabel: genLabel,
			Title:        i18n.S("快捷启动器", "Quick Launcher"),
			Subtitle:     i18n.S("启用启动器与最大结果数", "Enable launcher & max results"),
			Icon:         pureui.IconSearch,
			Keywords:     []string{"launcher", "quick", "spotlight", "search", "max results", "启动器", "快捷启动器", "结果数"},
		},
		{
			ID:           "general.hotkeys",
			SectionID:    "general",
			SectionLabel: genLabel,
			Title:        i18n.S("全局热键", "Global Hotkeys"),
			Subtitle:     i18n.S("自定义快捷键与 Win 组合键接管", "Customize shortcuts & Win key takeover"),
			Icon:         iconWinUIKeyboard,
			Keywords:     []string{"hotkey", "shortcut", "key", "binding", "win", "takeover", "热键", "快捷键", "全局热键", "组合键", "接管"},
			ExpandTarget: "hotkeys",
		},
		{
			ID:           "advanced.updates",
			SectionID:    "advanced",
			SectionLabel: advLabel,
			Title:        i18n.S("软件更新", "Software Updates"),
			Subtitle:     i18n.S("检查更新、渠道与下载镜像源", "Check updates, channel & mirrors"),
			Icon:         pureui.IconRefreshCw,
			Keywords:     []string{"update", "upgrade", "version", "beta", "stable", "channel", "mirror", "download", "interval", "更新", "升级", "版本", "软件更新", "测试版", "稳定版", "下载源", "镜像", "自动检查"},
			ExpandTarget: "updates",
		},
		{
			ID:           "advanced.startup",
			SectionID:    "advanced",
			SectionLabel: advLabel,
			Title:        i18n.S("开机自动启动", "Launch on Startup"),
			Subtitle:     i18n.S("登录时自启与管理员免 UAC 自启", "Start at logon & elevated logon"),
			Icon:         iconWinUIPower,
			Keywords:     []string{"startup", "boot", "autostart", "logon", "elevated", "uac", "开机", "自启", "启动", "管理员", "免uac"},
		},
		{
			ID:           "advanced.privilege",
			SectionID:    "advanced",
			SectionLabel: advLabel,
			Title:        i18n.S("当前运行权限", "Privilege Level"),
			Subtitle:     i18n.S("管理员权限与跨 UIPI 热键支持", "Admin mode & cross-UIPI hotkeys"),
			Icon:         pureui.IconShieldCheck,
			Keywords:     []string{"privilege", "admin", "administrator", "elevate", "uipi", "权限", "管理员", "提权"},
		},
		{
			ID:           "advanced.logs",
			SectionID:    "advanced",
			SectionLabel: advLabel,
			Title:        i18n.S("记录详细日志", "Verbose Logging"),
			Subtitle:     i18n.S("诊断上下文与每日日志文件", "Diagnostic context & daily logs"),
			Icon:         pureui.IconFileText,
			Keywords:     []string{"log", "logging", "verbose", "debug", "diagnostic", "日志", "详细日志", "调试"},
		},
		{
			ID:           "advanced.onboarding",
			SectionID:    "advanced",
			SectionLabel: advLabel,
			Title:        i18n.S("首次使用引导", "Setup Guide"),
			Subtitle:     i18n.S("重新打开初始化向导与组件检查", "Reopen setup wizard & checks"),
			Icon:         pureui.IconCompass,
			Keywords:     []string{"onboarding", "guide", "wizard", "setup", "引导", "向导", "初始化"},
		},
		{
			ID:           "advanced.data",
			SectionID:    "advanced",
			SectionLabel: advLabel,
			Title:        i18n.S("数据目录", "Data Folder"),
			Subtitle:     i18n.S("打开配置文件与数据存储位置", "Open config & data storage folder"),
			Icon:         pureui.IconFolder,
			Keywords:     []string{"data", "folder", "storage", "config", "path", "directory", "数据目录", "存储", "文件夹", "路径"},
		},
		{
			ID:           "advanced.modules",
			SectionID:    "advanced",
			SectionLabel: advLabel,
			Title:        i18n.S("已安装模块", "Installed Modules"),
			Subtitle:     i18n.S("实时开启或关闭功能插件", "Enable or disable modules live"),
			Icon:         pureui.IconPackage,
			Keywords:     []string{"module", "plugin", "component", "enable", "disable", "模块", "插件", "组件", "已安装模块"},
			ExpandTarget: "modules",
		},
	}

	// Index every registered hotkey for direct search.
	for _, hk := range h.hotkeys {
		entries = append(entries, settingsSearchEntry{
			ID:           "hotkey." + hk.spec.ID,
			SectionID:    "general",
			SectionLabel: genLabel,
			Title:        hk.spec.Label,
			Subtitle:     i18n.S("全局热键", "Global Hotkeys"),
			Icon:         iconWinUIKeyboard,
			Keywords:     []string{hk.spec.ID, hk.spec.Label, hk.orig, hk.spec.DefaultGesture, "hotkey", "shortcut", "热键", "快捷键"},
			ExpandTarget: "hotkeys",
		})
	}

	// Index every active plugin settings tab.
	for _, sec := range h.sections {
		if sec.tab == nil {
			continue
		}
		kw := append([]string{sec.id, sec.label, sec.title, sec.brand, sec.sub}, settingsPluginSearchKeywords(sec.id)...)
		icon := sec.icon
		if icon == nil {
			icon = pureui.IconSliders
		}
		sub := sec.brand
		if sub == "" {
			sub = sec.sub
		}
		entries = append(entries, settingsSearchEntry{
			ID:           "tab." + sec.id,
			SectionID:    sec.id,
			SectionLabel: sec.label,
			Title:        sec.title,
			Subtitle:     sub,
			Icon:         icon,
			Keywords:     kw,
		})
	}

	h.searchEntries = entries
}

func (h *settingsView) filteredSearchEntries() []settingsSearchEntry {
	q := strings.TrimSpace(h.searchQuery)
	if q == "" {
		return nil
	}
	type scored struct {
		entry settingsSearchEntry
		score int
		order int
	}
	var hits []scored
	for i, ent := range h.searchEntries {
		fields := make([]string, 0, len(ent.Keywords)+3)
		fields = append(fields, ent.Title, ent.SectionLabel)
		fields = append(fields, ent.Keywords...)
		s := scoreFeatureQuery(q, fields, ent.Subtitle, ent.SectionID)
		if s > 0 {
			hits = append(hits, scored{entry: ent, score: s, order: i})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].order < hits[j].order
	})
	const maxResults = 8
	if len(hits) > maxResults {
		hits = hits[:maxResults]
	}
	out := make([]settingsSearchEntry, len(hits))
	for i := range hits {
		out[i] = hits[i].entry
	}
	return out
}

func (h *settingsView) applySearchResult(entry settingsSearchEntry) {
	h.selectSection(entry.SectionID)
	switch entry.ExpandTarget {
	case "hotkeys":
		h.hotkeysExpanded = true
	case "updates":
		h.updateSettingsExpanded = true
	case "modules":
		h.modulesExpanded = true
	}
	h.searchQuery = ""
	h.searchSel = 0
	h.searchDismissed = false
	h.invalidate()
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
		h.renderTitleBar(c, pal)
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			h.sidebar(c, pal)
			h.contentPane(c, pal)
		})
	})
}

func (h *settingsView) renderTitleBar(c *ui.Context, pal pureui.Palette) {
	bar := c.TitleBar()
	tbH := bar.Height
	if tbH < 44 {
		tbH = 44
	}
	padLeft := bar.Left + 14
	if bar.Left <= 0 {
		padLeft = 14
	}
	padRight := bar.Right + 10
	if bar.Right <= 0 {
		padRight = 14
	}

	winW, _ := c.Size()
	if winW <= 0 {
		winW = 920
	}

	const desiredSearchW = float32(340)
	const searchH = float32(30)
	minLeft := padLeft + 148
	maxRight := winW - padRight
	searchW := desiredSearchW
	if avail := maxRight - minLeft; avail > 0 && avail < searchW {
		searchW = avail
		if searchW < 180 {
			searchW = 180
		}
	}
	searchLeft := (winW - searchW) / 2
	if searchLeft < minLeft {
		searchLeft = minLeft
	}
	if searchLeft+searchW > maxRight {
		searchLeft = maxRight - searchW
		if searchLeft < padLeft+8 {
			searchLeft = padLeft + 8
		}
	}
	searchTop := (tbH - searchH) / 2

	results := h.filteredSearchEntries()
	showDropdown := strings.TrimSpace(h.searchQuery) != "" && !h.searchDismissed

	if showDropdown {
		if c.Shortcut(0, ui.KeyEscape) {
			h.searchQuery = ""
			h.searchSel = 0
			h.searchDismissed = false
			h.invalidate()
		} else if len(results) > 0 {
			if c.Shortcut(0, ui.KeyDown) {
				h.searchSel = (h.searchSel + 1) % len(results)
				h.invalidate()
			} else if c.Shortcut(0, ui.KeyUp) {
				h.searchSel = (h.searchSel - 1 + len(results)) % len(results)
				h.invalidate()
			}
		}
	}

	var searchPillEl ui.Element
	ui.Box(c.Key("settings-titlebar")).Height(tbH).FillWidth().Shrink(0).DragWindow().Children(func() {
		// Left: subtle native Settings icon + title (matching Windows 11 Settings top-left).
		ui.Row(c).Absolute().Left(padLeft).Top(0).Bottom(0).AlignItems(ui.Center).Gap(8).PassThrough().Children(func() {
			ui.Icon(c, pureui.IconSettings).Size(14, 14).TextColor(pal.TextSecondary).Shrink(0)
			ui.Text(c, i18n.S("PureUtils 设置", "PureUtils Settings")).FontSize(12).FontWeight(500).
				SingleLine().TextColor(pal.Text).Shrink(0)
		})

		// Center: sleek WinUI 3 pill search bar ("查找设置" / "Find a setting").
		searchPillEl = ui.Row(c.Key("settings-search-pill")).Absolute().Left(searchLeft).Top(searchTop).
			Width(searchW).Height(searchH).Radius(16).Padding(0, 8, 0, 12).Gap(7).
			AlignItems(ui.Center).Transition(hostHoverTransition)

		focused := searchPillEl.Focused()
		searchPillEl.Background(winUISearchBg(pal, focused)).Border(1, winUISearchBorder(pal, focused))
		searchPillEl.Children(func() {
			ui.Icon(c, pureui.IconSearch).Size(13, 13).TextColor(pal.TextMuted).Shrink(0)
			field := ui.TextInputBase(c.Key("settings-search-input"), &h.searchQuery).
				Placeholder(i18n.S("查找设置", "Find a setting")).
				Label(i18n.S("查找设置", "Find a setting")).
				Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
				Grow(1).MinWidth(0).Bind(&h.searchHandle)
			if field.Changed() {
				h.searchDismissed = false
				h.searchSel = 0
			}
			if field.Submitted() {
				cur := h.filteredSearchEntries()
				if len(cur) > 0 {
					idx := clampInt(h.searchSel, 0, len(cur)-1)
					h.applySearchResult(cur[idx])
					return
				}
			}
			if h.searchQuery != "" {
				pureui.IconButton(c.Key("settings-search-clear"), pureui.IconClose,
					i18n.S("清空搜索", "Clear search"), i18n.S("清空搜索内容", "Clear search"),
					false, false, pal).Size(20, 20).Radius(10).Shrink(0).
					Transition(hostInlineFadeTransition).OnClick(func() {
					h.searchQuery = ""
					h.searchSel = 0
					h.searchDismissed = false
					h.invalidate()
				})
			}
		})
	})

	// Floating dropdown results overlay when query is active.
	if showDropdown {
		curResults := h.filteredSearchEntries()
		if len(curResults) > 0 {
			h.searchSel = clampInt(h.searchSel, 0, len(curResults)-1)
		} else {
			h.searchSel = 0
		}
		shadowCol := ui.RGBA(0, 0, 0, 0.34)
		if !pal.Dark {
			shadowCol = ui.RGBA(15, 23, 42, 0.14)
		}
		pillCol := winUIAccentPillColor(pal)

		ui.Overlay(c, func() {
			// Dismiss backdrop starts below titlebar so typing & clearing in the search pill stay unblocked.
			ui.ButtonBase(c.Key("settings-search-backdrop")).Absolute().Top(tbH).Left(0).Right(0).Bottom(0).
				Background(ui.Transparent).FocusRing(false).Label(i18n.S("关闭搜索结果", "Close search results")).
				OnClick(func() {
					h.searchDismissed = true
					h.invalidate()
				})

			ui.Column(c.Key("settings-search-dropdown")).Absolute().Left(searchLeft).Top(searchTop+searchH+4).
				Width(searchW).Padding(5).Gap(2).Radius(8).
				Background(pal.BgSolid).Border(1, winUIPopupBorder(pal)).
				Shadow(0, 12, 30, 0, shadowCol).Transition(hostPopoverTransition).Children(func() {
				if len(curResults) == 0 {
					ui.Box(c).FillWidth().Padding(14, 12).Center().Children(func() {
						ui.Text(c, i18n.S("未找到匹配设置项", "No matching settings")).
							FontSize(12).TextColor(pal.TextMuted)
					})
					return
				}
				for i, res := range curResults {
					i := i
					res := res
					selected := i == h.searchSel
					row := ui.ButtonBase(c.Key("search-res-"+res.ID)).FillWidth().Height(36).Radius(5).
						Label(res.Title).FocusRing(false).Transition(hostHoverTransition)
					if row.Hovered() {
						h.searchSel = i
						selected = true
					}
					row.Background(ui.Transparent)
					row.Children(func() {
						if selected {
							ui.Box(c.Key("settings-search-sel-bg")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
								Radius(5).Background(winUISelectionFill(pal)).PassThrough().
								Transition(ui.ElementTransition{Match: settingsSearchSelBg{}, Animation: &hostSelectionSpring})
						}
						ui.Row(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
							Padding(0, 10, 0, 7).Gap(9).AlignItems(ui.Center).PassThrough().Children(func() {
							ui.Box(c).Size(3, 16).Shrink(0).Center().Children(func() {
								if selected {
									ui.Box(c).Size(3, 16).Radius(1.5).Background(pillCol)
								}
							})
							icon := res.Icon
							if icon == nil {
								icon = pureui.IconSliders
							}
							ui.Icon(c, icon).Size(14, 14).TextColor(pal.TextSecondary).Shrink(0)
							ui.Text(c, res.Title).FontSize(12.5).FontWeight(500).SingleLine().
								TextColor(pal.Text).Grow(1).MinWidth(0)
							ui.Text(c, res.SectionLabel).FontSize(11).SingleLine().
								TextColor(pal.TextMuted).Shrink(0)
						})
					})
					row.OnClick(func() {
						h.applySearchResult(res)
					})
				}
			})
		})
	}
}

func (h *settingsView) sidebar(c *ui.Context, pal pureui.Palette) {
	pillCol := winUIAccentPillColor(pal)
	selFill := winUISelectionFill(pal)
	hoverFill := winUISelectionHoverFill(pal)
	pressedFill := winUISelectionPressedFill(pal)

	ui.Column(c).Width(204).FillHeight().Background(ui.Transparent).Children(func() {
		// Borderless brand header matching Windows 11 Settings top-left account header.
		ui.Row(c.Key("sidebar-brand")).FillWidth().Padding(8, 12, 12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(34, 34).Radius(17).Center().Shrink(0).Children(func() {
				if bmp := onboardingAppIconBitmap(); bmp != nil {
					ui.Image(c, bmp).Fit(ui.Contain).Size(32, 32)
				} else {
					ui.Icon(c, pureui.IconSettings).Size(20, 20).TextColor(pal.Accent)
				}
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, "PureUtils").FontSize(13.5).FontWeight(600).SingleLine().TextColor(pal.Text)
				ui.Text(c, "v"+core.ShortVersion(core.AppVersion)).FontSize(11).SingleLine().TextColor(pal.TextMuted)
			})
		})

		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c).Padding(2, 10, 14, 10).Gap(2).Children(func() {
				for i, sec := range h.sections {
					i := i
					sec := sec
					active := h.section == sec.id
					btn := ui.ButtonBase(c.Key(sec.id)).FillWidth().Height(36).Radius(5).
						Label(sec.label).FocusRing(false).Transition(hostHoverTransition)

					bg := ui.Transparent
					fg := pal.TextSecondary
					iconFg := pal.TextSecondary
					weight := 400
					switch {
					case active:
						fg = pal.Text
						iconFg = pal.Text
						weight = 600
					case btn.Pressed():
						bg = pressedFill
						fg = pal.Text
						iconFg = pal.Text
					case btn.Hovered():
						bg = hoverFill
						fg = pal.Text
						iconFg = pal.Text
					}
					btn.Background(bg)
					btn.Children(func() {
						if active {
							activeBg := selFill
							if btn.Pressed() {
								activeBg = pressedFill
							}
							// Official WinUI 3 NavigationViewItem: strictly 0px border, 0 InsetShadow.
							ui.Box(c.Key("nav-active-bg")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
								Radius(5).Background(activeBg).PassThrough().
								Transition(ui.ElementTransition{Match: settingsNavBg{}, Animation: &hostSelectionSpring})
						}
						ui.Row(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
							Padding(0, 12, 0, 8).Gap(10).AlignItems(ui.Center).PassThrough().Children(func() {
							ui.Box(c).Size(3, 16).Shrink(0).Center().Children(func() {
								if active {
									ui.Box(c.Key("nav-pill")).Size(3, 16).Radius(1.5).Background(pillCol).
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
	})
}

func (h *settingsView) contentPane(c *ui.Context, pal pureui.Palette) {
	sec := h.sections[clampInt(h.tab, 0, len(h.sections)-1)]
	ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(pal.Bg).Children(func() {
		ui.Column(c).Padding(10, 28, 10, 28).Gap(4).Children(func() {
			ui.Text(c, sec.title).FontSize(24).FontWeight(600).TextColor(pal.Text).
				ContentTransition(ui.ContentTransition{})
			if sec.sub != "" {
				ui.Text(c, sec.sub).FontSize(12).TextColor(pal.TextMuted).ContentTransition(ui.ContentTransition{})
			}
		})

		ui.Scroll(c).Grow(1).Children(func() {
			ui.Column(c.Key(sec.id)).Padding(4, 28, 24, 28).Gap(16).Transition(hostPageEnterTransition).Children(func() {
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
		barBg = winUICardBg(pal)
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
		Radius(8).AlignItems(ui.Center).Background(barBg).
		Border(1, winUIPopupBorder(pal)).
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
	// Appearance standalone WinUI 3 SettingsCards (8px vertical gap).
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		winUISettingsCard(c, "card-theme", pal, iconWinUIPalette, i18n.S("主题模式", "Theme"), "", "", func() {
			seg := ui.Segmented(c, &h.themeIdx, i18n.S("跟随系统", "System"), i18n.S("浅色", "Light"), i18n.S("深色", "Dark")).Label(i18n.S("主题", "Theme"))
			seg.Border(0, ui.Transparent)
			if seg.Changed() {
				h.hostDraft.Appearance.Theme = themeKeyFromIndex(h.themeIdx)
			}
		})
		winUISettingsCard(c, "card-lang", pal, iconWinUIGlobe, i18n.S("界面语言", "Language"), "", "", func() {
			seg := ui.Segmented(c, &h.langIdx, i18n.S("跟随系统", "Auto"), "简体中文", "English").Label(i18n.S("界面语言", "Language"))
			seg.Border(0, ui.Transparent)
			if seg.Changed() {
				h.hostDraft.Appearance.Language = langPrefFromIndex(h.langIdx)
			}
		})
	})

	// Collapsible WinUI 3 SettingsExpander for Global Hotkeys (expanded by default).
	hotkeySub := i18n.F("%d 项快捷键 · 点击按键芯片录制", "%d shortcuts · Click a key chip to record", len(h.hotkeys))
	winUISettingsExpander(
		c,
		"exp-hotkeys",
		pal,
		iconWinUIKeyboard,
		i18n.S("全局热键", "Global Hotkeys"),
		hotkeySub,
		i18n.S("冲突或无效热键会在对应行下方提示，保存后立即生效", "Conflicts or invalid shortcuts appear below each row and take effect on Save"),
		&h.hotkeysExpanded,
		h.hotkeysToggled,
		func() {
			h.hotkeysToggled = true
			h.invalidate()
		},
		func() {
			if len(h.hotkeys) == 0 {
				winUIExpanderDivider(c, pal)
				ui.Box(c).FillWidth().Padding(12, 16, 12, 46).Children(func() {
					ui.Text(c, i18n.S("当前没有启用提供全局热键的功能插件", "No enabled modules provide global hotkeys")).FontSize(12).TextColor(pal.TextMuted)
				})
				return
			}
			for i := range h.hotkeys {
				winUIExpanderDivider(c, pal)
				ui.Box(c).FillWidth().Padding(10, 18, 10, 48).Children(func() {
					h.hotkeyRow(c, i, pal)
				})
			}
			winUIExpanderRow(
				c,
				pal,
				i18n.S("接管系统 Win 组合键", "Take Over System Win Hotkeys"),
				"",
				i18n.S("当 Win+V、Win+Shift+S、Win+Space 等被系统占用时，自动通过底层键盘钩子接管并屏蔽开始菜单（不支持 Win+L）", "Intercept reserved Win shortcuts like Win+V or Win+Shift+S via low-level hook (Win+L excluded)"),
				func() {
					ui.Switch(c, &h.hostDraft.Hotkeys.TakeoverWinKeys).Label(i18n.S("开关：接管系统 Win 组合键", "Toggle: Take over system Win hotkeys"))
				},
			)
		},
	)

	// Quick Launcher section with standalone WinUI 3 SettingsCards.
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		winUISectionLabel(c, i18n.S("快捷启动器", "Quick Launcher"), quickLauncherCardTip(h.app.HostConfig().Launcher.Shortcut), pal)
		winUISettingsCard(c, "card-launcher-enable", pal, pureui.IconSearch, i18n.S("启用快捷启动器", "Enable Quick Launcher"), "", "", func() {
			ui.Switch(c, &h.hostDraft.Launcher.Enabled).Label(i18n.S("开关：启用快捷启动器", "Toggle: Enable Quick Launcher"))
		})
		winUISettingsCard(c, "card-launcher-max", pal, pureui.IconSliders, i18n.S("最多显示结果数", "Max Results"), "", "", func() {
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
					Size(26, 26).Radius(5).Shrink(0).Transition(hostInlineFadeTransition).
					OnClick(func() {
						entry.draft = spec.DefaultGesture
						h.invalidate()
					})
			}

			recLabel := i18n.S("录制", "Record ") + spec.Label
			if recording {
				recLabel = i18n.S("停止", "Stop ") + spec.Label
			}
			chip := ui.ButtonBase(c.Key("hk-"+spec.ID)).MinWidth(98).Height(28).Padding(0, 12).Gap(6).Radius(5).Center().Shrink(0).
				Label(recLabel).Tooltip(recTip).Transition(hostHoverTransition)

			chipBg := ui.Transparent
			chipBorder := winUICardBorder(pal)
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
			case val != "":
				chipBg = pal.ControlBg
				chipFg = pal.Text
				chipText = val
				chipWeight = 500
				if chip.Pressed() {
					chipBg = pal.CardActive
				} else if chip.Hovered() {
					chipBg = pal.CardHover
				}
			default:
				if chip.Pressed() {
					chipBg = pal.CardActive
					chipFg = pal.Text
				} else if chip.Hovered() {
					chipBg = pal.ControlBg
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
	// Top WinUI 3 Update Hero Header (borderless, matching Windows 11 Update hero) + collapsible Update Expander.
	h.renderUpdateSection(c, pal)

	// "More options" standalone WinUI 3 SettingsCards (8px vertical gap).
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		winUISectionLabel(c, i18n.S("更多选项", "More options"), "", pal)

		winUISettingsCard(c, "card-startup", pal, iconWinUIPower, i18n.S("开机自动启动", "Launch on Startup"), "", "", func() {
			ui.Switch(c, &h.hostDraft.Advanced.RunOnStartup).Label(i18n.S("开关：开机自动启动", "Toggle: Launch on Startup"))
		})

		winUISettingsCard(
			c,
			"card-startup-elevated",
			pal,
			pureui.IconShield,
			i18n.S("开机以管理员身份自启（免 UAC）", "Launch Elevated at Logon (No UAC)"),
			"",
			i18n.S("通过 Windows 计划任务在登录时以最高权限静默自启，避免每次弹窗且让全局热键在管理员窗口上也可生效", "Register a Windows logon scheduled task with highest privileges to avoid UAC prompts and keep global hotkeys active over elevated windows"),
			func() {
				sw := ui.Switch(c, &h.hostDraft.Advanced.RunElevatedOnStartup).Label(i18n.S("开关：开机以管理员身份自启", "Toggle: Launch Elevated on Startup"))
				if sw.Changed() && h.hostDraft.Advanced.RunElevatedOnStartup {
					h.hostDraft.Advanced.RunOnStartup = true
				}
			},
		)

		winUISettingsCard(
			c,
			"card-privilege",
			pal,
			pureui.IconShieldCheck,
			i18n.S("当前运行权限", "Privilege Level"),
			"",
			i18n.S("普通权限下，当焦点位于以管理员运行的程序（如 Argus / 任务管理器）上时，Windows 会拦截全局热键（UIPI）", "When running as a standard user, Windows UIPI blocks global hotkeys while an elevated window has focus"),
			func() {
				if h.app.IsElevated() {
					pureui.PillBadge(c, i18n.S("管理员权限", "Administrator"), pal.Success, pal.SuccessSoft)
				} else {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						pureui.PillBadge(c, i18n.S("普通权限", "Standard User"), pal.TextMuted, pal.ControlBg)
						elevBtn := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(5).Gap(5).AlignItems(ui.Center).
							Label(i18n.S("以管理员身份重启", "Restart as Admin")).
							Tooltip(i18n.S("以管理员身份重启 PureUtils", "Restart PureUtils with administrator privileges")).
							Transition(hostHoverTransition)
						elevBg := pal.ControlBg
						if elevBtn.Pressed() {
							elevBg = pal.CardActive
						} else if elevBtn.Hovered() {
							elevBg = pal.CardHover
						}
						elevBtn.Background(elevBg).Border(1, winUICardBorder(pal))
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

		winUISettingsCard(
			c,
			"card-verbose-log",
			pal,
			pureui.IconFileText,
			i18n.S("记录详细日志", "Verbose Logging"),
			"",
			i18n.S("写入更多调试上下文到每日日志文件以便排查问题", "Write detailed diagnostic context to daily log files"),
			func() {
				ui.Switch(c, &h.hostDraft.Advanced.VerboseLogging).Label(i18n.S("开关：记录详细日志", "Toggle: Verbose Logging"))
			},
		)

		winUISettingsCard(
			c,
			"card-onboarding",
			pal,
			pureui.IconCompass,
			i18n.S("首次使用引导", "Setup Guide"),
			"",
			i18n.S("重新打开首次使用向导，查看系统权限、可选组件下载状态以及右键/文件关联配置", "Reopen the guided setup wizard to review privileges, optional engines, and Explorer integration"),
			func() {
				pureui.IconButton(c, pureui.IconCompass,
					i18n.S("打开使用引导", "Open Setup Guide"),
					i18n.S("重新打开首次使用引导", "Reopen the setup guide"),
					false, false, pal).OnClick(func() {
					h.app.ShowOnboarding()
				})
			},
		)

		winUISettingsCard(
			c,
			"card-data-dir",
			pal,
			pureui.IconFolder,
			i18n.S("数据目录", "Data Folder"),
			h.app.Paths().Home,
			"",
			func() {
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
			},
		)
	})

	// Collapsible WinUI 3 SettingsExpander for Installed Modules (expanded by default).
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
		{"pureedit", "PureEdit", core.ModuleEdit, "PureEdit", i18n.S("轻量代码与 Markdown 编辑器（语法高亮、分栏/专注写作、草稿恢复与文本对比）", "Lightweight code & Markdown editor (highlighting, split/focus writing, session restore & diff)"), h.app.compiled.Edit, &h.modDraft.Edit},
	}
	installed := h.app.InstalledModules()
	enabledCount := 0
	for _, b := range builtins {
		if b.compiled && h.app.ModuleEnabled(b.mod) {
			enabledCount++
		}
	}
	modSub := i18n.F("已启用 %d / %d 个组件", "%d / %d modules active", enabledCount, len(builtins))

	winUISettingsExpander(
		c,
		"exp-modules",
		pal,
		pureui.IconPackage,
		i18n.S("已安装模块", "Installed Modules"),
		modSub,
		i18n.S("可实时开启或关闭已安装的组件，保存后立即生效（无需重启）；精简构建未包含的组件无法开启", "Enable or disable modules live without restarting; excluded modules in Core builds cannot be enabled"),
		&h.modulesExpanded,
		h.modulesToggled,
		func() {
			h.modulesToggled = true
			h.invalidate()
		},
		func() {
			seen := map[string]bool{}
			for _, b := range builtins {
				seen[b.id] = true
				active := h.app.ModuleEnabled(b.mod)
				b := b
				winUIExpanderRow(c, pal, b.title, "", b.desc, func() {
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
				winUIExpanderRow(c, pal, info.Name, "", info.Description, func() {
					pureui.PillBadge(c, i18n.S("已启用", "Enabled"), pal.Success, pal.SuccessSoft)
				})
			}
		},
	)
}

func (h *settingsView) draftUpdateConfig() config.UpdateConfig {
	cfg := h.hostDraft.Update
	cfg.Channel = updateChannelFromIndex(h.updateChannelIdx)
	cfg.CheckIntervalHours = updateIntervalFromIndex(h.updateIntervalIdx)
	return cfg
}

func (h *settingsView) renderUpdateSection(c *ui.Context, pal pureui.Palette) {
	var snap UpdateSnapshot
	if h.app.updater != nil {
		snap = h.app.updater.Snapshot()
	} else {
		snap = UpdateSnapshot{
			Status:         UpdateIdle,
			CurrentVersion: core.AppVersion,
		}
	}

	heroTitle := i18n.S("已是最新版本", "You're up to date")
	heroSub := i18n.F("当前版本 v%s · %s", "Current v%s · %s", core.ShortVersion(snap.CurrentVersion), UpdateChannelLabel(updateChannelFromIndex(h.updateChannelIdx)))
	if !snap.LastCheck.IsZero() {
		heroSub += i18n.S(" · 上次检查: ", " · Last checked: ") + snap.LastCheck.Format("01-02 15:04")
	}

	heroIconColor := pal.Accent
	badgeColor := ui.Transparent
	var badgeIcon *ui.SVG
	switch snap.Status {
	case UpdateIdle:
		heroTitle = i18n.S("检查软件更新", "Check for updates")
	case UpdateChecking:
		heroTitle = i18n.S("正在检查更新…", "Checking for updates…")
		if snap.Stage != "" {
			heroSub = snap.Stage
		}
	case UpdateUpToDate:
		heroTitle = i18n.S("已是最新版本", "You're up to date")
		badgeColor = pal.Success
		badgeIcon = pureui.IconCheck
	case UpdateAvailable:
		badgeColor = pal.Warning
		badgeIcon = pureui.IconAlertCircle
		if snap.Release != nil {
			if snap.Release.Prerelease {
				heroTitle = i18n.S("发现测试版 ", "New Beta ") + snap.Release.TagName
			} else {
				heroTitle = i18n.S("发现新版本 ", "New Version ") + snap.Release.TagName
			}
			if snap.Release.AssetSize > 0 {
				heroSub = i18n.F("安装包：%s（%.1f MB）", "Package: %s (%.1f MB)", snap.Release.AssetName, float64(snap.Release.AssetSize)/(1024*1024))
			} else if snap.Release.AssetName != "" {
				heroSub = i18n.S("安装包：", "Package: ") + snap.Release.AssetName
			}
		} else {
			heroTitle = i18n.S("可供安装的更新", "Updates available")
		}
	case UpdateDownloading:
		if snap.Release != nil {
			heroTitle = i18n.S("正在下载 ", "Downloading ") + snap.Release.TagName
		} else {
			heroTitle = i18n.S("正在下载更新…", "Downloading update…")
		}
		if snap.Stage != "" {
			heroSub = snap.Stage
		}
	case UpdateReady:
		badgeColor = pal.Success
		badgeIcon = pureui.IconCheck
		if snap.Release != nil {
			heroTitle = i18n.F("新版本 %s 已就绪", "Version %s Ready", snap.Release.TagName)
		} else {
			heroTitle = i18n.S("更新已就绪", "Update ready to install")
		}
	case UpdateInstalling:
		heroTitle = i18n.S("正在安装更新…", "Installing update…")
		if snap.Stage != "" {
			heroSub = snap.Stage
		}
	case UpdateError:
		heroIconColor = pal.Danger
		badgeColor = pal.Danger
		badgeIcon = pureui.IconXCircle
		heroTitle = i18n.S("检查更新异常", "Update check failed")
		if snap.Err != "" {
			heroSub = snap.Err
		} else if snap.Stage != "" {
			heroSub = snap.Stage
		}
	}

	// Top WinUI 3 Update Hero Header: ZERO outer card border, large 44px status icon + title/sub + primary CTA on right.
	ui.Column(c.Key("update-hero")).FillWidth().Gap(10).Padding(4, 2, 6, 2).Children(func() {
		ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
			// Large 44px WinUI 3 update icon with corner status badge (matches Windows 11 Update hero).
			ui.Box(c).Size(44, 44).Shrink(0).Center().Children(func() {
				ui.Icon(c, pureui.IconRefreshCw).Size(36, 36).TextColor(heroIconColor)
				if badgeIcon != nil {
					ui.Box(c).Absolute().Right(0).Bottom(0).Size(18, 18).Radius(9).
						Background(badgeColor).Center().Children(func() {
						ui.Icon(c, badgeIcon).Size(11, 11).TextColor(pal.AccentText)
					})
				}
			})

			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, heroTitle).FontSize(17).FontWeight(600).TextColor(pal.Text).
					ContentTransition(ui.ContentTransition{})
				ui.Text(c, heroSub).FontSize(11.5).TextColor(pal.TextMuted).
					ContentTransition(ui.ContentTransition{})
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				switch snap.Status {
				case UpdateDownloading:
					pureui.IconButton(c, pureui.IconXCircle,
						i18n.S("取消下载", "Cancel Download"), i18n.S("取消下载", "Cancel download"),
						false, true, pal).OnClick(func() {
						h.app.CancelUpdateDownload()
					})
				case UpdateReady:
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
					ui.PrimaryButton(c, i18n.S("立即安装并重启", "Install & Restart")).OnClick(func() {
						if err := h.app.InstallUpdate(); err != nil {
							h.statusIsRecorded = false
							h.status = i18n.S("安装更新失败: ", "Failed to install update: ") + err.Error()
							h.invalidate()
						}
					})
				case UpdateAvailable:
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
					ui.PrimaryButton(c, i18n.S("下载更新", "Download Update")).OnClick(func() {
						h.app.DownloadUpdate()
					})
				default:
					busy := snap.Status == UpdateChecking || snap.Status == UpdateInstalling
					ui.PrimaryButton(c, i18n.S("检查更新", "Check for Updates")).Disabled(busy).OnClick(func() {
						h.app.CheckForUpdatesWithConfig(h.draftUpdateConfig(), true)
					})
				}
			})
		})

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
				ui.Progress(c, pct).FillWidth().Height(5).Radius(2.5)
			})
		}
	})

	// Collapsible Update Highlights & Settings SettingsExpander (matches Figure 2's expander).
	var highlights []string
	var totalHighlights int
	if snap.Release != nil && strings.TrimSpace(snap.Release.Body) != "" &&
		(snap.Status == UpdateAvailable || snap.Status == UpdateDownloading || snap.Status == UpdateReady) {
		highlights, totalHighlights = summarizeUpdateNotes(snap.Release.Body, i18n.Current() == i18n.LangEN, 3)
	}
	expSub := i18n.S("更新渠道、自动检查与下载源设置", "Channel, auto-check, and download mirror settings")
	if len(highlights) > 0 && snap.Release != nil {
		expSub = i18n.F("%s 更新摘要与更新选项", "%s release highlights & update options", snap.Release.TagName)
	}

	winUISettingsExpander(
		c,
		"exp-updates",
		pal,
		pureui.IconDownload,
		i18n.S("软件更新", "Software Updates"),
		expSub,
		"",
		&h.updateSettingsExpanded,
		h.updateSettingsToggled,
		func() {
			h.updateSettingsToggled = true
			h.invalidate()
		},
		func() {
			if len(highlights) > 0 {
				winUIExpanderDivider(c, pal)
				ui.Column(c.Key("update-notes-card")).FillWidth().Padding(10, 16, 10, 46).Gap(5).
					Transition(hostCardTransition).Children(func() {
					for _, item := range highlights {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
							ui.Box(c).Size(4, 4).Radius(2).Margin(6, 0, 0, 0).Background(pal.Accent).Shrink(0)
							ui.Text(c, item).FontSize(12).LineHeight(1.45).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
						})
					}
					if extra := totalHighlights - len(highlights); extra > 0 {
						ui.Text(c, i18n.F("另有 %d 项变更", "+%d more", extra)).
							FontSize(11).TextColor(pal.TextMuted).Padding(2, 0, 0, 12).
							Tooltip(i18n.S("点击查看详情打开完整更新说明", "Click View Details for full release notes"))
					}
				})
			}

			winUIExpanderRow(
				c,
				pal,
				i18n.S("自动检查更新", "Auto-Check Updates"),
				"",
				i18n.S("定期在后台静默检查 GitHub Releases 新版本（仅在有新版本时提醒）", "Silently check GitHub Releases on schedule and notify only when a new version appears"),
				func() {
					ui.Switch(c, &h.hostDraft.Update.AutoCheck).Label(i18n.S("开关：自动检查更新", "Toggle: Auto-Check Updates"))
				},
			)
			winUIExpanderRow(
				c,
				pal,
				i18n.S("发现新版本后自动下载", "Auto-Download Updates"),
				"",
				i18n.S("在后台通过所选镜像提前下载并校验安装包，待您点击安装时一键升级", "Pre-download and verify installers in the background for one-click install"),
				func() {
					ui.Switch(c, &h.hostDraft.Update.AutoDownload).Label(i18n.S("开关：自动下载更新", "Toggle: Auto-Download Updates"))
				},
			)
			winUIExpanderRow(
				c,
				pal,
				i18n.S("更新渠道", "Update Channel"),
				"",
				i18n.S("稳定版仅推送正式版本；测试版（Beta）可抢先体验新功能与性能优化", "Stable receives official releases only; Beta includes pre-releases for early testing"),
				func() {
					seg := ui.Segmented(c, &h.updateChannelIdx, i18n.S("稳定版", "Stable"), i18n.S("测试版 (Beta)", "Beta")).Label(i18n.S("更新渠道", "Update Channel"))
					seg.Border(0, ui.Transparent)
					if seg.Changed() {
						h.hostDraft.Update.Channel = updateChannelFromIndex(h.updateChannelIdx)
					}
				},
			)
			opts := UpdateDownloadSourceLabels()
			curSourceLabel := UpdateSourceLabel(h.hostDraft.Update.DownloadSource)
			winUIExpanderRow(
				c,
				pal,
				i18n.S("更新下载源", "Download Source"),
				"",
				i18n.S("推荐保持「自动优选」，依次尝试加速镜像与 GitHub 官方源", "Auto tries mirrors before official GitHub"),
				func() {
					sel := ui.Select(c, &curSourceLabel, opts).Width(220).Label(i18n.S("更新下载源", "Download Source"))
					sel.Border(0, ui.Transparent)
					if sel.Changed() {
						h.hostDraft.Update.DownloadSource = UpdateSourceIDFromLabel(curSourceLabel)
					}
				},
			)
			winUIExpanderRow(
				c,
				pal,
				i18n.S("检查频率", "Check Interval"),
				"",
				"",
				func() {
					seg := ui.Segmented(c, &h.updateIntervalIdx, i18n.S("6 小时", "6h"), i18n.S("每天", "Daily"), i18n.S("3 天", "3d"), i18n.S("每周", "Weekly")).Label(i18n.S("更新检查频率", "Update Check Interval"))
					seg.Border(0, ui.Transparent)
					if seg.Changed() {
						h.hostDraft.Update.CheckIntervalHours = updateIntervalFromIndex(h.updateIntervalIdx)
					}
				},
			)
		},
	)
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
		for _, mod := range []core.ModuleID{core.ModuleCapture, core.ModuleRecord, core.ModuleHistory, core.ModuleViewer, core.ModuleVideo, core.ModuleZip, core.ModuleMonitor, core.ModuleFind, core.ModuleTune, core.ModuleEdit} {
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
