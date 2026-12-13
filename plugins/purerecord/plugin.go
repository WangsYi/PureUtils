//go:build windows

package purerecord

import (
	"context"
	"fmt"
	"image"
	"math"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purerecord/engine"
)

// PluginID is the stable identifier of the PureRecord plugin.
const PluginID = "purerecord"

// Plugin adapts PureRecord's region/window/fullscreen/game recording and WeChat
// auto-conversion pipeline to purekit.Plugin.
type Plugin struct {
	mu   sync.RWMutex
	host purekit.Host
	cfg  config.PureRecordConfig

	picker       *pickerSession
	pickerActive atomic.Bool

	session       *recordSession
	sessionActive atomic.Bool

	engDlMu       sync.Mutex
	engDlActive   bool
	engDlErr      string
	engDlCancel   context.CancelFunc
	engDlOnChange func()
}

// NewPlugin constructs an uninitialized PureRecord plugin instance.
func NewPlugin() *Plugin {
	return &Plugin{}
}

func (p *Plugin) ID() string { return PluginID }

func (p *Plugin) Info() purekit.PluginInfo {
	return purekit.PluginInfo{
		ID:          PluginID,
		Name:        i18n.S("PureRecord（测试）", "PureRecord (Beta)"),
		Description: i18n.S("区域/窗口/全屏/游戏轻量录屏、实时边框提示与微信一键直发", "Region/window/fullscreen/game recording, live border & WeChat export"),
		Version:     core.AppVersion,
		ModuleID:    core.ModuleRecord,
		Capabilities: []purekit.CapabilityDescriptor{
			{
				Name:        purekit.CapScreenRecord,
				Description: i18n.S("启动屏幕区域、窗口、全屏或游戏录制并按预设转换", "Start region, window, fullscreen, or game recording with preset conversion"),
			},
		},
	}
}

func (p *Plugin) Init(host purekit.Host) error {
	if host == nil {
		return fmt.Errorf("purerecord: nil host")
	}
	cfg := config.LoadPureRecord(host.Config(PluginID))
	engine.SetEnginePluginDir(host.Paths().PluginDir(PluginID))

	p.mu.Lock()
	p.host = host
	p.cfg = cfg
	p.mu.Unlock()

	if bus := host.Bus(); bus != nil {
		if err := bus.Register(purekit.CapScreenRecord, p.handleScreenRecord); err != nil {
			return fmt.Errorf("purerecord: register %s: %w", purekit.CapScreenRecord, err)
		}
	}
	return nil
}

func (p *Plugin) Start() error { return nil }

func (p *Plugin) Stop() error {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()

	if host != nil {
		host.SetGlobalHookSuppressed("purerecord:picker", false)
		host.SetGlobalHookSuppressed("purerecord:session", false)
		if bus := host.Bus(); bus != nil {
			bus.Unregister(purekit.CapScreenRecord)
		}
	}

	if !p.headless() {
		mygo.RunOnMain(func() {
			if p.picker != nil {
				p.picker.closeWindow()
			}
			if p.session != nil {
				p.session.cancel()
			}
		})
	} else {
		if p.picker != nil {
			p.picker.closeWindow()
		}
		if p.session != nil {
			p.session.cancel()
		}
	}
	engine.UnloadEngine()
	p.CancelEngineDownload()
	return nil
}

func (p *Plugin) headless() bool {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h == nil || h.Headless()
}

func (p *Plugin) notify(title, body string) {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h != nil {
		h.Notify(title, body)
	}
}

func (p *Plugin) notifyRich(n purekit.Notification) {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h != nil {
		purekit.NotifyRich(h, n)
	}
}

func (p *Plugin) notifyWindowClosed() {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h != nil {
		h.NotifyWindowClosed()
	}
}

// Config returns a copy of PureRecord's active configuration.
func (p *Plugin) Config() config.PureRecordConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cfg
}

// ApplyConfig normalizes, persists, and stores next.
func (p *Plugin) ApplyConfig(next config.PureRecordConfig) error {
	next.Normalize()
	p.mu.Lock()
	host := p.host
	p.cfg = next
	p.mu.Unlock()

	if host != nil {
		return config.SavePureRecord(host.Config(PluginID), next)
	}
	return nil
}

func (p *Plugin) handleScreenRecord(_ context.Context, raw any) (any, error) {
	req, ok := raw.(purekit.ScreenRecordRequest)
	if !ok {
		return nil, fmt.Errorf("purerecord: unexpected %s request %T", purekit.CapScreenRecord, raw)
	}
	run := func(fn func()) {
		if p.headless() {
			fn()
			return
		}
		mygo.RunOnMain(fn)
	}
	switch req.Action {
	case "region":
		run(p.StartRegionRecord)
		return nil, nil
	case "region_rect":
		if req.Rect.W < 16 || req.Rect.H < 16 {
			return nil, fmt.Errorf("purerecord: invalid region rect %+v", req.Rect)
		}
		r := req.Rect
		run(func() { p.StartRegionRecordForRect(r) })
		return nil, nil
	case "window":
		run(p.StartWindowRecord)
		return nil, nil
	case "screen":
		run(p.StartFullscreenRecord)
		return nil, nil
	case "game":
		run(p.StartGameRecord)
		return nil, nil
	default:
		return nil, fmt.Errorf("purerecord: unknown action %q", req.Action)
	}
}

func (p *Plugin) HasOpenWindows() bool {
	return p.picker != nil || p.session != nil
}

func (p *Plugin) ShouldStayInTray() bool { return true }

func (p *Plugin) IsBusyForGlobalHooks() bool {
	return p.pickerActive.Load() || p.sessionActive.Load()
}

func (p *Plugin) Features() []purekit.Feature {
	var rKey, wKey, sKey string
	if p.host != nil {
		hk := p.host.HostConfig().Hotkeys
		rKey = hk.RecordRegion
		wKey = hk.RecordWindow
		sKey = hk.RecordScreen
	}
	badge := i18n.S("PureRecord · 测试", "PureRecord · Beta")
	return []purekit.Feature{
		{
			ID:       "purerecord.region",
			PluginID: PluginID,
			Title:    i18n.S("区域录屏（测试）", "Region Recording (Beta)"),
			Subtitle: i18n.S("拖拽框选屏幕区域录制，自动转为微信视频/动图并复制文件", "Drag a screen region to record and auto-export for WeChat"),
			Keywords: []string{"record", "region", "video", "gif", "wechat", "录屏", "区域录屏", "微信", "测试", "beta"},
			Command:  core.CmdRecordRegion,
			Shortcut: rKey,
			Badge:    badge,
			Icon:     pureui.IconVideoRec,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.StartRegionRecord()
				return nil
			},
		},
		{
			ID:       "purerecord.window",
			PluginID: PluginID,
			Title:    i18n.S("窗口录屏（测试）", "Window Recording (Beta)"),
			Subtitle: i18n.S("鼠标悬停高亮任意窗口，单击锁定句柄防遮挡录制", "Hover any window and click to lock WGC capture"),
			Keywords: []string{"window", "record", "hwnd", "窗口录屏", "录制窗口", "测试", "beta"},
			Command:  core.CmdRecordWindow,
			Shortcut: wKey,
			Badge:    badge,
			Icon:     pureui.IconVideoRec,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.StartWindowRecord()
				return nil
			},
		},
		{
			ID:       "purerecord.screen",
			PluginID: PluginID,
			Title:    i18n.S("全屏录屏（测试）", "Fullscreen Recording (Beta)"),
			Subtitle: i18n.S("录制光标所在显示器全屏并按微信预设导出", "Record active monitor and export with WeChat presets"),
			Keywords: []string{"screen", "monitor", "record", "全屏录屏", "整屏录制", "测试", "beta"},
			Command:  core.CmdRecordScreen,
			Shortcut: sKey,
			Badge:    badge,
			Icon:     pureui.IconVideoRec,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.StartFullscreenRecord()
				return nil
			},
		},
		{
			ID:       "purerecord.game",
			PluginID: PluginID,
			Title:    i18n.S("游戏录屏（测试）", "Game Recording (Beta)"),
			Subtitle: i18n.S("选择全屏/无边框游戏零注入录制，支持仅录游戏音频", "Zero-injection game recording with process audio isolation"),
			Keywords: []string{"game", "fps", "record", "游戏录屏", "游戏录制", "测试", "beta"},
			Command:  core.CmdRecordGame,
			Badge:    badge,
			Icon:     pureui.IconVideoRec,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.StartGameRecord()
				return nil
			},
		},
	}
}

func (p *Plugin) Matchers() []purekit.Matcher { return nil }

func (p *Plugin) Hotkeys() []purekit.HotkeySpec {
	return []purekit.HotkeySpec{
		{
			ID:             "purerecord.region",
			Command:        core.CmdRecordRegion,
			Label:          i18n.S("区域录屏（测试）", "Region Recording (Beta)"),
			DefaultGesture: "",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.RecordRegion
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.RecordRegion = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.StartRegionRecord,
		},
		{
			ID:             "purerecord.window",
			Command:        core.CmdRecordWindow,
			Label:          i18n.S("窗口录屏（测试）", "Window Recording (Beta)"),
			DefaultGesture: "",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.RecordWindow
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.RecordWindow = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.StartWindowRecord,
		},
		{
			ID:             "purerecord.screen",
			Command:        core.CmdRecordScreen,
			Label:          i18n.S("全屏录屏（测试）", "Screen Recording (Beta)"),
			DefaultGesture: "",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.RecordScreen
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.RecordScreen = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.StartFullscreenRecord,
		},
	}
}

func (p *Plugin) TrayItems() []purekit.TrayItemSpec {
	var rKey, wKey, sKey string
	if p.host != nil {
		hk := p.host.HostConfig().Hotkeys
		rKey = hk.RecordRegion
		wKey = hk.RecordWindow
		sKey = hk.RecordScreen
	}
	return []purekit.TrayItemSpec{
		{
			ID:          "purerecord.region",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("区域录屏（测试）", "Region Record (Beta)"),
			Accelerator: rKey,
			Command:     core.CmdRecordRegion,
			OnClick:     p.StartRegionRecord,
		},
		{
			ID:          "purerecord.window",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("窗口录屏（测试）", "Window Record (Beta)"),
			Accelerator: wKey,
			Command:     core.CmdRecordWindow,
			OnClick:     p.StartWindowRecord,
		},
		{
			ID:          "purerecord.screen",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("全屏录屏（测试）", "Screen Record (Beta)"),
			Accelerator: sKey,
			Command:     core.CmdRecordScreen,
			OnClick:     p.StartFullscreenRecord,
		},
		{
			ID:      "purerecord.game",
			Section: purekit.TraySectionPrimary,
			Kind:    purekit.TrayItemAction,
			Label:   i18n.S("游戏录屏（测试）", "Game Record (Beta)"),
			Command: core.CmdRecordGame,
			OnClick: p.StartGameRecord,
		},
	}
}

func (p *Plugin) CLICommands() []purekit.CLICommandSpec {
	return []purekit.CLICommandSpec{
		{Command: core.CmdRecordRegion, Execute: func([]string) { p.StartRegionRecord() }},
		{Command: core.CmdRecordWindow, Execute: func([]string) { p.StartWindowRecord() }},
		{Command: core.CmdRecordScreen, Execute: func([]string) { p.StartFullscreenRecord() }},
		{Command: core.CmdRecordGame, Execute: func([]string) { p.StartGameRecord() }},
	}
}

func (p *Plugin) SettingsTab() *purekit.SettingsTab {
	return &purekit.SettingsTab{
		ID:       PluginID,
		Title:    i18n.S("PureRecord · 录屏（测试）", "PureRecord · Record (Beta)"),
		Subtitle: "",
		Icon:     pureui.IconVideoRec,
		Order:    15,
		NewView: func(host purekit.Host) purekit.SettingsTabView {
			return newSettingsTabView(p, host)
		},
	}
}

func applyDarkHUDTheme(c *ui.Context) pureui.Palette {
	pal := pureui.PaletteFor(true)
	base := ui.DarkTheme()
	t := *base
	t.Dark = true
	t.Background = pal.Bg
	t.Surface = pal.CardBg
	t.SurfaceHover = pal.CardHover
	t.SurfacePressed = pal.CardActive
	t.Border = pal.Border
	t.Text = pal.Text
	t.TextMuted = pal.TextMuted
	t.Accent = pal.Accent
	t.AccentHover = pal.AccentHover
	t.AccentPressed = pal.AccentPressed
	t.AccentText = pal.AccentText
	t.Radius = 8
	t.Spacing = 4
	c.SetTheme(&t)
	return pal
}

func unionMonitorBounds(monitors []platform.Monitor) core.RectI {
	var out core.RectI
	for _, m := range monitors {
		if m.Bounds.Empty() {
			continue
		}
		if out.Empty() {
			out = m.Bounds
			continue
		}
		x0 := min(out.X, m.Bounds.X)
		y0 := min(out.Y, m.Bounds.Y)
		x1 := max(out.X+out.W, m.Bounds.X+m.Bounds.W)
		y1 := max(out.Y+out.H, m.Bounds.Y+m.Bounds.H)
		out = core.RectI{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	}
	return out
}

func pickActiveMonitor(monitors []platform.Monitor, p core.Point, hasCursor bool) platform.Monitor {
	if hasCursor {
		pt := image.Pt(int(math.Round(p.X)), int(math.Round(p.Y)))
		for _, m := range monitors {
			if m.Bounds.Contains(pt) {
				return m
			}
		}
	}
	for _, m := range monitors {
		if m.Primary {
			return m
		}
	}
	return monitors[0]
}

func clampf(v, lo, hi float32) float32 {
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

func minf(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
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
