//go:build windows

package puretune

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/storage"
	"pureutils/plugins/puretune/engine"
)

type mockTuneHost struct {
	mu       sync.Mutex
	paths    core.Paths
	cfgMgr   *config.Manager
	storeMgr *storage.Manager
	bus      *purekit.Bus
	hostCfg  config.HostConfig
	clip     *mockTuneClipService
}

type mockTuneClipService struct {
	mu    sync.Mutex
	texts []string
}

func (m *mockTuneClipService) Read() (*core.ClipboardContent, error)   { return nil, nil }
func (m *mockTuneClipService) ReadImagePNG() ([]byte, error)           { return nil, nil }
func (m *mockTuneClipService) WriteImage([]byte, string) error         { return nil }
func (m *mockTuneClipService) SuppressSelfWrite(string, time.Duration) {}
func (m *mockTuneClipService) Subscribe(func(clipboard.Event)) func()  { return func() {} }
func (m *mockTuneClipService) SetTimings(time.Duration, time.Duration) {}
func (m *mockTuneClipService) FlushPending()                           {}
func (m *mockTuneClipService) Start() error                            { return nil }
func (m *mockTuneClipService) Stop()                                   {}
func (m *mockTuneClipService) Monitoring() bool                        { return false }
func (m *mockTuneClipService) Close()                                  {}
func (m *mockTuneClipService) WriteText(text string, _ string) error {
	m.mu.Lock()
	m.texts = append(m.texts, text)
	m.mu.Unlock()
	return nil
}
func (m *mockTuneClipService) WriteEphemeralText(text string, src string) error {
	return m.WriteText(text, src)
}
func (m *mockTuneClipService) Write(_ *core.ClipboardContent, _ clipboard.WriteOptions) error {
	return nil
}

func newTestTuneHost(t *testing.T) *mockTuneHost {
	t.Helper()
	home := t.TempDir()
	paths := core.Paths{
		Home:     home,
		DB:       filepath.Join(home, "pureutils.db"),
		Settings: filepath.Join(home, "settings.json"),
		Images:   filepath.Join(home, "images"),
		Logs:     filepath.Join(home, "logs"),
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfgMgr := config.Load(paths.Settings)
	storeMgr, err := storage.NewManager(home)
	if err != nil {
		t.Fatal(err)
	}
	return &mockTuneHost{
		paths:    paths,
		cfgMgr:   cfgMgr,
		storeMgr: storeMgr,
		bus:      purekit.NewBus(),
		hostCfg:  cfgMgr.Host(),
		clip:     &mockTuneClipService{},
	}
}

func (h *mockTuneHost) Paths() core.Paths               { return h.paths }
func (h *mockTuneHost) Bus() *purekit.Bus               { return h.bus }
func (h *mockTuneHost) Config(id string) config.Section { return h.cfgMgr.Section(id) }
func (h *mockTuneHost) Storage(id string) storage.PluginStorage {
	return h.storeMgr.Plugin(id)
}
func (h *mockTuneHost) HostConfig() config.HostConfig {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hostCfg.Clone()
}
func (h *mockTuneHost) SaveHostConfig(cfg config.HostConfig) error {
	h.mu.Lock()
	h.hostCfg = cfg.Clone()
	h.mu.Unlock()
	return h.cfgMgr.SaveHost(cfg)
}
func (h *mockTuneHost) OpenSettings(string)                  {}
func (h *mockTuneHost) Clipboard() clipboard.Service         { return h.clip }
func (h *mockTuneHost) Log() *core.Logger                    { return nil }
func (h *mockTuneHost) Notify(string, string)                {}
func (h *mockTuneHost) NotifyWindowClosed()                  {}
func (h *mockTuneHost) ReloadHotkeys()                       {}
func (h *mockTuneHost) RebuildTray()                         {}
func (h *mockTuneHost) Headless() bool                       { return true }
func (h *mockTuneHost) ModuleEnabled(core.ModuleID) bool     { return true }
func (h *mockTuneHost) ExecuteCommand(core.Command, ...string) {}
func (h *mockTuneHost) HotkeyError(core.Command) string      { return "" }
func (h *mockTuneHost) SetGlobalHookSuppressed(string, bool) {}
func (h *mockTuneHost) IsGlobalHookSuppressed() bool         { return false }
func (h *mockTuneHost) InvalidateSettings()                  {}

func newTestTunePlugin(t *testing.T, h *mockTuneHost) (*Plugin, *engine.MemoryRegStore) {
	t.Helper()
	store := engine.NewMemoryRegStore()
	p := NewPlugin()
	p.SetEngineOptionsForTest(engine.Options{
		SnapshotPath: filepath.Join(h.Paths().PluginDir(PluginID), "snapshot.json"),
		Store:        store,
		IsElevated:   func() bool { return true },
	})
	if err := p.Init(h); err != nil {
		t.Fatalf("Plugin.Init: %v", err)
	}
	return p, store
}

func TestPluginContractAndLifecycle(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestTuneHost(t)
	p, _ := newTestTunePlugin(t, h)

	if p.ID() != PluginID {
		t.Fatalf("ID = %q, want %q", p.ID(), PluginID)
	}
	info := p.Info()
	if info.ModuleID != core.ModuleTune || len(info.IconPNG) == 0 {
		t.Fatalf("unexpected PluginInfo: %+v", info)
	}
	if p.ShouldStayInTray() {
		t.Fatal("ShouldStayInTray should be false")
	}

	// Copy edge://policy places URL on host clipboard.
	if err := p.CopyEdgePolicyURL(); err != nil {
		t.Fatalf("CopyEdgePolicyURL: %v", err)
	}
	if len(h.clip.texts) != 1 || h.clip.texts[0] != "edge://policy" {
		t.Fatalf("clipboard texts = %v, want [edge://policy]", h.clip.texts)
	}

	// Hotkeys set/read round-trip.
	hks := p.Hotkeys()
	if len(hks) != 1 || hks[0].ID != "puretune.open" {
		t.Fatalf("unexpected hotkeys: %+v", hks)
	}
	if err := hks[0].SetGesture("Ctrl+Alt+T"); err != nil {
		t.Fatalf("SetGesture: %v", err)
	}
	if hks[0].CurrentGesture() != "Ctrl+Alt+T" {
		t.Fatalf("CurrentGesture = %q, want Ctrl+Alt+T", hks[0].CurrentGesture())
	}

	// Tray, Features, and Matchers.
	tray := p.TrayItems()
	if len(tray) != 1 || tray[0].ID != "puretune.open" || tray[0].Accelerator != "Ctrl+Alt+T" {
		t.Fatalf("unexpected tray items: %+v", tray)
	}
	feats := p.Features()
	if len(feats) != 1 || feats[0].Command != core.CmdOpenTune {
		t.Fatalf("unexpected features: %+v", feats)
	}
	m := p.Matchers()[0]
	for _, q := range []string{"edge", "tune", "优化"} {
		hits := m.Match(purekit.MatchContext{Query: q})
		if len(hits) == 0 || hits[0].FeatureID != "puretune.open" {
			t.Fatalf("expected matcher hit for %q, got %+v", q, hits)
		}
	}
	if hits := m.Match(purekit.MatchContext{Query: "unrelated-xyz"}); len(hits) != 0 {
		t.Fatalf("expected no match for unrelated query, got %+v", hits)
	}

	// CLI --tune opens headless window and Stop closes it cleanly.
	clis := p.CLICommands()
	if len(clis) != 1 || clis[0].Command != core.CmdOpenTune {
		t.Fatalf("unexpected CLI commands: %+v", clis)
	}
	clis[0].Execute(nil)
	if !p.HasOpenWindows() {
		t.Fatal("expected HasOpenWindows == true after CLI execute")
	}
	if err := p.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if p.HasOpenWindows() {
		t.Fatal("expected HasOpenWindows == false after Stop")
	}
}

func TestHeadlessWindowPresetApplyAndRestoreFlow(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestTuneHost(t)
	p, store := newTestTunePlugin(t, h)
	p.OpenWindow()
	v := p.view
	if v == nil {
		t.Fatal("expected view initialized")
	}

	tt := ui.NewTester(v.view, defaultTuneWinW, 1800)
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)

	// Select Deep Clean preset (all 25 policies) and click Apply.
	if err := tt.Click("Deep Clean"); err != nil {
		t.Fatalf("click Deep Clean: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Apply Optimizations"); err != nil {
		t.Fatalf("click Apply Optimizations: %v", err)
	}
	tt.Frame()

	if !v.showRestartHint {
		t.Fatal("expected Edge restart hint banner shown after applying policies")
	}
	if v.appliedCount() != 25 || p.Manager().SnapshotCount() != 25 {
		t.Fatalf("applied=%d snap=%d, want 25/25", v.appliedCount(), p.Manager().SnapshotCount())
	}

	// Single-item restore button should revert one tweak (24 left).
	if err := tt.Click("Restore item"); err != nil {
		t.Fatalf("click Restore item: %v", err)
	}
	tt.Frame()
	if v.appliedCount() != 24 || p.Manager().SnapshotCount() != 24 {
		t.Fatalf("after single restore applied=%d snap=%d, want 24/24", v.appliedCount(), p.Manager().SnapshotCount())
	}

	// Restore All -> opens AlertDialog -> click confirm "Restore".
	if err := tt.Click("Restore All"); err != nil {
		t.Fatalf("click Restore All: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Restore"); err != nil {
		t.Fatalf("confirm AlertDialog Restore: %v", err)
	}
	tt.Frame()

	if v.appliedCount() != 0 || p.Manager().SnapshotCount() != 0 {
		t.Fatalf("after Restore All applied=%d snap=%d, want 0/0", v.appliedCount(), p.Manager().SnapshotCount())
	}
	if store.HasKey(engine.HiveHKLM, engine.EdgePolicyKeyPath) {
		t.Fatal("expected empty Edge policy key deleted cleanly after Restore All")
	}
}
