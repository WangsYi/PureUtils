//go:build windows

package puretune

import (
	"context"
	_ "embed"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/puretune/engine"
)

// PluginID is the stable identifier of the PureTune optimizer plugin.
const PluginID = "puretune"

//go:embed tune.png
var tuneIconPNG []byte

// Plugin implements PureUtils' extensible Windows & Edge optimization module.
type Plugin struct {
	mu      sync.RWMutex
	host    purekit.Host
	cfg     config.PureTuneConfig
	mgr     *engine.Manager
	engOpts *engine.Options // optional override used in tests
}

// NewPlugin constructs an uninitialized PureTune plugin instance.
func NewPlugin() *Plugin {
	return &Plugin{}
}

func (p *Plugin) ID() string { return PluginID }

func (p *Plugin) Info() purekit.PluginInfo {
	return purekit.PluginInfo{
		ID:          PluginID,
		Name:        "PureTune",
		Description: i18n.S("系统与 Edge 优化，支持一键精简与快照还原", "System & Edge optimizer with snapshot rollback"),
		Version:     core.AppVersion,
		ModuleID:    core.ModuleTune,
		IconPNG:     tuneIconPNG,
	}
}

// SetEngineOptionsForTest injects an isolated engine.Options (e.g. MemoryRegStore and temp snapshot) before Init.
func (p *Plugin) SetEngineOptionsForTest(opts engine.Options) {
	p.mu.Lock()
	cp := opts
	p.engOpts = &cp
	p.mu.Unlock()
}

func (p *Plugin) Init(host purekit.Host) error {
	if host == nil {
		return errors.New("puretune: nil host")
	}
	cfg := config.LoadPureTune(host.Config(PluginID))

	p.mu.Lock()
	override := p.engOpts
	p.mu.Unlock()

	opts := engine.Options{
		SnapshotPath: filepath.Join(host.Paths().PluginDir(PluginID), "snapshot.json"),
	}
	if host.Headless() && override == nil {
		// Never touch live host registry during headless tests.
		opts.Store = engine.NewMemoryRegStore()
		opts.IsElevated = func() bool { return true }
	}
	if override != nil {
		if override.SnapshotPath != "" {
			opts.SnapshotPath = override.SnapshotPath
		}
		if override.Catalog != nil {
			opts.Catalog = override.Catalog
		}
		if override.Store != nil {
			opts.Store = override.Store
		}
		if override.IsElevated != nil {
			opts.IsElevated = override.IsElevated
		}
		if override.ElevatedRunner != nil {
			opts.ElevatedRunner = override.ElevatedRunner
		}
	}

	mgr, err := engine.NewManager(opts)
	if err != nil {
		return err
	}

	p.mu.Lock()
	p.host = host
	p.cfg = cfg
	p.mgr = mgr
	p.mu.Unlock()
	return nil
}

func (p *Plugin) Start() error { return nil }

func (p *Plugin) Stop() error { return nil }

// OpenWindow opens or focuses PureUtils Settings navigated directly to the PureTune tab.
func (p *Plugin) OpenWindow() {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h != nil {
		h.OpenSettings(PluginID)
	}
}

func (p *Plugin) headless() bool {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h == nil || h.Headless()
}

// Config returns a copy of the active PureTune configuration.
func (p *Plugin) Config() config.PureTuneConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cfg.Clone()
}

// ApplyConfig validates, normalizes, and persists next PureTune configuration.
func (p *Plugin) ApplyConfig(next config.PureTuneConfig) error {
	next.Normalize()
	p.mu.Lock()
	h := p.host
	p.cfg = next.Clone()
	p.mu.Unlock()
	if h != nil {
		return config.SavePureTune(h.Config(PluginID), next)
	}
	return nil
}

// Manager returns the underlying rule & snapshot engine Manager.
func (p *Plugin) Manager() *engine.Manager {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.mgr
}

// CopyEdgePolicyURL places "edge://policy" onto the clipboard.
func (p *Plugin) CopyEdgePolicyURL() error {
	const policyURL = "edge://policy"
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h != nil && h.Clipboard() != nil {
		return h.Clipboard().WriteText(policyURL, PluginID)
	}
	if !p.headless() {
		mygo.Clipboard.WriteText(policyURL)
	}
	return nil
}

func (p *Plugin) HasOpenWindows() bool { return false }

func (p *Plugin) ShouldStayInTray() bool       { return false }
func (p *Plugin) IsBusyForGlobalHooks() bool { return false }

func (p *Plugin) openTuneShortcut() string {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return ""
	}
	return strings.TrimSpace(h.HostConfig().Hotkeys.OpenTune)
}

func (p *Plugin) Features() []purekit.Feature {
	return []purekit.Feature{
		{
			ID:       "puretune.open",
			PluginID: PluginID,
			Title:    i18n.S("PureTune 系统与 Edge 优化", "PureTune Optimizer"),
			Subtitle: i18n.S("清理 Edge 侧边栏、推广与遥测，支持一键还原", "Clean Edge sidebar, promos & telemetry with one-click rollback"),
			Keywords: []string{
				"tune", "puretune", "edge", "optimize", "cleanup", "debloat", "sidebar", "copilot", "telemetry", "policy",
				"优化", "系统优化", "清理", "精简", "去广告", "还原", "侧边栏", "遥测", "启动增强",
			},
			Command:  core.CmdOpenTune,
			Shortcut: p.openTuneShortcut(),
			Badge:    "PureTune",
			Icon:     pureui.IconSliders,
			Run: func(context.Context, purekit.ActionInput) error {
				p.OpenWindow()
				return nil
			},
		},
	}
}

func (p *Plugin) Matchers() []purekit.Matcher {
	return []purekit.Matcher{&tuneMatcher{plugin: p}}
}

func (p *Plugin) SettingsTab() *purekit.SettingsTab {
	return &purekit.SettingsTab{
		ID:       PluginID,
		Title:    i18n.S("PureTune · 系统优化", "PureTune · Optimizer"),
		Subtitle: "",
		Icon:     pureui.IconSliders,
		Order:    80,
		NewView: func(host purekit.Host) purekit.SettingsTabView {
			return newSettingsTabView(p, host)
		},
	}
}

func (p *Plugin) Hotkeys() []purekit.HotkeySpec {
	return []purekit.HotkeySpec{
		{
			ID:             "puretune.open",
			Command:        core.CmdOpenTune,
			Label:          i18n.S("打开 PureTune 优化", "Open PureTune Optimizer"),
			DefaultGesture: "",
			CurrentGesture: func() string { return p.openTuneShortcut() },
			SetGesture: func(g string) error {
				p.mu.RLock()
				h := p.host
				p.mu.RUnlock()
				if h == nil {
					return nil
				}
				hc := h.HostConfig()
				hc.Hotkeys.OpenTune = strings.TrimSpace(g)
				return h.SaveHostConfig(hc)
			},
			Callback: func() { p.OpenWindow() },
		},
	}
}

func (p *Plugin) TrayItems() []purekit.TrayItemSpec {
	return []purekit.TrayItemSpec{
		{
			ID:          "puretune.open",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("PureTune 系统优化", "PureTune Optimizer"),
			Accelerator: p.openTuneShortcut(),
			Command:     core.CmdOpenTune,
			OnClick:     func() { p.OpenWindow() },
		},
	}
}

func (p *Plugin) CLICommands() []purekit.CLICommandSpec {
	return []purekit.CLICommandSpec{
		{
			Command:    core.CmdOpenTune,
			Aliases:    []string{"--tune"},
			TakesPaths: false,
			Execute: func([]string) {
				p.OpenWindow()
			},
		},
	}
}

// RunHelperCLI dispatches `--tune-apply` elevated helper invocations inside worker processes.
func RunHelperCLI(args []string) (bool, int) {
	return engine.RunHelperCLI(args)
}

type tuneMatcher struct {
	plugin *Plugin
}

func (m *tuneMatcher) ID() string    { return "puretune.launcher" }
func (m *tuneMatcher) Title() string { return "PureTune" }

func (m *tuneMatcher) Match(mc purekit.MatchContext) []purekit.MatchResult {
	q := strings.ToLower(strings.TrimSpace(mc.Query))
	if q == "" {
		return nil
	}
	hit := false
	for _, kw := range []string{"edge", "tune", "debloat", "clean", "优化", "清理", "精简", "侧边栏"} {
		if strings.Contains(q, kw) || strings.Contains(kw, q) {
			hit = true
			break
		}
	}
	if !hit {
		return nil
	}
	score := 760
	for _, kw := range []string{"edge", "tune", "puretune", "优化"} {
		if q == kw {
			score = 980
			break
		}
	}
	return []purekit.MatchResult{
		{
			FeatureID: "puretune.open",
			PluginID:  PluginID,
			Title:     i18n.S("Edge 清理与系统优化", "Edge Cleanup & Optimizer"),
			Subtitle:  i18n.S("通过组策略清理 Edge 冗余功能并支持一键还原", "Clean Edge features via Group Policy with one-click rollback"),
			Score:     score,
			PreScored: true,
			Badge:     "PureTune",
			Shortcut:  m.plugin.openTuneShortcut(),
			Icon:      pureui.IconSliders,
			Execute: func(context.Context) error {
				m.plugin.OpenWindow()
				return nil
			},
		},
	}
}
