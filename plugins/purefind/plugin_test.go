//go:build windows

package purefind

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/storage"
	"pureutils/plugins/purefind/engine"
	"pureutils/plugins/purefind/usn"
)

type mockFindHost struct {
	mu       sync.Mutex
	paths    core.Paths
	cfgMgr   *config.Manager
	storeMgr *storage.Manager
	bus      *purekit.Bus
	hostCfg  config.HostConfig
	clip     *mockClipService
	settings []string
	reloads  int
	rebuilds int
}

type mockClipService struct {
	mu    sync.Mutex
	texts []string
	files [][]string
}

func (m *mockClipService) Read() (*core.ClipboardContent, error)   { return nil, nil }
func (m *mockClipService) ReadImagePNG() ([]byte, error)           { return nil, nil }
func (m *mockClipService) WriteImage([]byte, string) error         { return nil }
func (m *mockClipService) SuppressSelfWrite(string, time.Duration) {}
func (m *mockClipService) Subscribe(func(clipboard.Event)) func()  { return func() {} }
func (m *mockClipService) SetTimings(time.Duration, time.Duration) {}
func (m *mockClipService) FlushPending()                           {}
func (m *mockClipService) Start() error                            { return nil }
func (m *mockClipService) Stop()                                   {}
func (m *mockClipService) Monitoring() bool                        { return false }
func (m *mockClipService) Close()                                  {}
func (m *mockClipService) WriteText(text string, source string) error {
	m.mu.Lock()
	m.texts = append(m.texts, text)
	m.mu.Unlock()
	return nil
}
func (m *mockClipService) WriteEphemeralText(text string, source string) error {
	return m.WriteText(text, source)
}
func (m *mockClipService) Write(content *core.ClipboardContent, _ clipboard.WriteOptions) error {
	m.mu.Lock()
	if content != nil && len(content.Files) > 0 {
		m.files = append(m.files, append([]string(nil), content.Files...))
	}
	m.mu.Unlock()
	return nil
}

func newTestFindHost(t *testing.T) *mockFindHost {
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
	return &mockFindHost{
		paths:    paths,
		cfgMgr:   cfgMgr,
		storeMgr: storeMgr,
		bus:      purekit.NewBus(),
		hostCfg:  cfgMgr.Host(),
		clip:     &mockClipService{},
	}
}

func (h *mockFindHost) Paths() core.Paths               { return h.paths }
func (h *mockFindHost) Bus() *purekit.Bus               { return h.bus }
func (h *mockFindHost) Config(id string) config.Section { return h.cfgMgr.Section(id) }
func (h *mockFindHost) Storage(id string) storage.PluginStorage {
	return h.storeMgr.Plugin(id)
}
func (h *mockFindHost) HostConfig() config.HostConfig {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hostCfg.Clone()
}
func (h *mockFindHost) SaveHostConfig(cfg config.HostConfig) error {
	h.mu.Lock()
	h.hostCfg = cfg.Clone()
	h.mu.Unlock()
	return h.cfgMgr.SaveHost(cfg)
}
func (h *mockFindHost) OpenSettings(section string) {
	h.mu.Lock()
	h.settings = append(h.settings, section)
	h.mu.Unlock()
}
func (h *mockFindHost) Clipboard() clipboard.Service           { return h.clip }
func (h *mockFindHost) Log() *core.Logger                      { return nil }
func (h *mockFindHost) Notify(string, string)                  {}
func (h *mockFindHost) NotifyWindowClosed()                    {}
func (h *mockFindHost) ReloadHotkeys()                         { h.reloads++ }
func (h *mockFindHost) RebuildTray()                           { h.rebuilds++ }
func (h *mockFindHost) Headless() bool                         { return true }
func (h *mockFindHost) ModuleEnabled(core.ModuleID) bool       { return true }
func (h *mockFindHost) ExecuteCommand(core.Command, ...string) {}
func (h *mockFindHost) HotkeyError(core.Command) string        { return "" }
func (h *mockFindHost) SetGlobalHookSuppressed(string, bool)   {}
func (h *mockFindHost) IsGlobalHookSuppressed() bool           { return false }
func (h *mockFindHost) InvalidateSettings()                    {}

type stubVolumeSource struct {
	vols []usn.VolumeInfo
	recs map[byte][]usn.Record
}

func (s *stubVolumeSource) ListVolumes(context.Context) ([]usn.VolumeInfo, error) {
	return append([]usn.VolumeInfo(nil), s.vols...), nil
}

func (s *stubVolumeSource) EnumVolume(_ context.Context, letter byte, onBatch func([]usn.Record) error) (usn.VolumeInfo, error) {
	for _, v := range s.vols {
		if v.Letter == letter {
			if err := onBatch(s.recs[letter]); err != nil {
				return usn.VolumeInfo{}, err
			}
			return v, nil
		}
	}
	return usn.VolumeInfo{}, usn.ErrVolumeNotFound
}

func (s *stubVolumeSource) ReadUSN(_ context.Context, _ byte, _ uint64, startUsn int64, _ func([]usn.USNEvent) error) (int64, error) {
	return startUsn, nil
}

func newSeededTestPlugin(t *testing.T, h *mockFindHost) *Plugin {
	t.Helper()
	p := NewPlugin()
	src := &stubVolumeSource{
		vols: []usn.VolumeInfo{{Letter: 'D', Label: "Work", Serial: 101, JournalID: 8, NextUsn: 64, RootFRN: 5}},
		recs: map[byte][]usn.Record{
			'D': {
				{FRN: 10, ParentFRN: 5, Attrs: 0x10, Name: "Media"},
				{FRN: 11, ParentFRN: 10, Attrs: 0x20, Name: "截图合集.png"},
				{FRN: 12, ParentFRN: 10, Attrs: 0x20, Name: "demo_video.mp4"},
				{FRN: 13, ParentFRN: 10, Attrs: 0x20, Name: "release_bundle.zip"},
				{FRN: 14, ParentFRN: 5, Attrs: 0x20, Name: "shot_note_1.txt"},
				{FRN: 15, ParentFRN: 5, Attrs: 0x20, Name: "shot_note_2.txt"},
				{FRN: 16, ParentFRN: 5, Attrs: 0x20, Name: "shot_note_3.txt"},
				{FRN: 17, ParentFRN: 5, Attrs: 0x20, Name: "shot_note_4.txt"},
				{FRN: 18, ParentFRN: 5, Attrs: 0x20, Name: "shot_note_5.txt"},
				{FRN: 19, ParentFRN: 5, Attrs: 0x20, Name: "shot_note_6.txt"},
				{FRN: 20, ParentFRN: 5, Attrs: 0x20, Name: "shot_note_7.txt"},
			},
		},
	}
	p.SetEngineOptionsForTest(engine.Options{
		SourceOverride:          src,
		DisableDefaultUserRoots: true,
		EnableNTFS:              true,
		EnablePinyin:            true,
		USNPollInterval:         50 * time.Millisecond,
	})
	if err := p.Init(h); err != nil {
		t.Fatalf("p.Init: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("p.Start: %v", err)
	}
	t.Cleanup(func() { _ = p.Stop() })

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := p.Stats(); st.TotalFiles >= 9 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := p.Stats(); st.TotalFiles < 9 {
		t.Fatalf("seeded index incomplete: %+v", st)
	}
	return p
}

func TestPluginHotkeysTrayCLIBusRoutingAndLauncherMatcher(t *testing.T) {
	h := newTestFindHost(t)

	var imgOpened, imgQuickPreview, vidOpened, zipOpened string
	if err := h.bus.Register(purekit.CapImagePreview, func(_ context.Context, raw any) (any, error) {
		req := raw.(purekit.ImagePreviewRequest)
		switch req.Action {
		case "supported_exts":
			return purekit.ImagePreviewResponse{Extensions: []string{".png", ".jpg"}}, nil
		case "open_path":
			imgOpened = req.Path
		case "quick_preview_path":
			imgQuickPreview = req.Path
		}
		return purekit.ImagePreviewResponse{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.bus.Register(purekit.CapVideoPreview, func(_ context.Context, raw any) (any, error) {
		req := raw.(purekit.VideoPreviewRequest)
		switch req.Action {
		case "supported_exts":
			return purekit.VideoPreviewResponse{Extensions: []string{".mp4", ".mkv"}}, nil
		case "open_path":
			vidOpened = req.Path
		}
		return purekit.VideoPreviewResponse{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.bus.Register(purekit.CapArchiveOpen, func(_ context.Context, raw any) (any, error) {
		req := raw.(purekit.ArchiveOpenRequest)
		switch req.Action {
		case "supported_exts":
			return purekit.ArchiveOpenResponse{Extensions: []string{".zip", ".7z"}}, nil
		case "open_path":
			zipOpened = req.Path
		}
		return purekit.ArchiveOpenResponse{}, nil
	}); err != nil {
		t.Fatal(err)
	}

	p := newSeededTestPlugin(t, h)

	if p.ID() != PluginID || p.Info().ModuleID != core.ModuleFind || !p.ShouldStayInTray() {
		t.Fatalf("unexpected plugin metadata: %+v", p.Info())
	}

	// Dynamic hotkey reflects in both Features() and TrayItems().
	hks := p.Hotkeys()
	if len(hks) != 1 || hks[0].CurrentGesture() != "Alt+F" {
		t.Fatalf("unexpected Hotkeys: %+v", hks)
	}
	if err := hks[0].SetGesture("Ctrl+Alt+F"); err != nil {
		t.Fatalf("SetGesture: %v", err)
	}
	if got := p.Features()[0].Shortcut; got != "Ctrl+Alt+F" {
		t.Fatalf("Features()[0].Shortcut = %q, want Ctrl+Alt+F", got)
	}
	if got := p.TrayItems()[0].Accelerator; got != "Ctrl+Alt+F" {
		t.Fatalf("TrayItems()[0].Accelerator = %q, want Ctrl+Alt+F", got)
	}

	// SmartOpen + QuickPreview Bus routing.
	if err := p.SmartOpen(`D:\Media\截图合集.png`); err != nil {
		t.Fatal(err)
	}
	if err := p.QuickPreview(`D:\Media\截图合集.png`); err != nil {
		t.Fatal(err)
	}
	if err := p.SmartOpen(`D:\Media\demo_video.mp4`); err != nil {
		t.Fatal(err)
	}
	if err := p.SmartOpen(`D:\Media\release_bundle.zip`); err != nil {
		t.Fatal(err)
	}
	if imgOpened != `D:\Media\截图合集.png` || imgQuickPreview != `D:\Media\截图合集.png` ||
		vidOpened != `D:\Media\demo_video.mp4` || zipOpened != `D:\Media\release_bundle.zip` {
		t.Fatalf("bus routing mismatch: img=%q qp=%q vid=%q zip=%q", imgOpened, imgQuickPreview, vidOpened, zipOpened)
	}

	// Clipboard helpers.
	_ = p.CopyPathToClipboard(`D:\Media\截图合集.png`)
	_ = p.CopyFileToClipboard(`D:\Media\截图合集.png`)
	if len(h.clip.texts) != 1 || len(h.clip.files) != 1 {
		t.Fatalf("clipboard copy mismatch: texts=%v files=%v", h.clip.texts, h.clip.files)
	}

	// AsyncMatcher (`f ` prefix + "view all results" entry + PreScored=true).
	m, ok := p.Matchers()[0].(purekit.AsyncMatcher)
	if !ok {
		t.Fatal("expected findMatcher to implement purekit.AsyncMatcher")
	}
	hits := m.MatchAsync(context.Background(), purekit.MatchContext{Query: "f shot"})
	if len(hits) != 7 { // default LauncherMaxResults=6 + 1 "open_more" entry
		t.Fatalf("expected 6 hits + open_more = 7, got %d (%+v)", len(hits), hits)
	}
	if !hits[0].PreScored || hits[len(hits)-1].FeatureID != "purefind.open_more" || hits[len(hits)-1].Shortcut != "Ctrl+Alt+F" {
		t.Fatalf("unexpected last launcher item: %+v", hits[len(hits)-1])
	}
	actionIDs := make([]string, 0, len(hits[0].Actions))
	for _, act := range hits[0].Actions {
		if !act.Separator {
			actionIDs = append(actionIDs, act.ID)
		}
	}
	for _, wantID := range []string{"open", "reveal", "copy-path", "copy-file", "props"} {
		found := false
		for _, gotID := range actionIDs {
			if gotID == wantID {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("launcher file hit missing action %q; got %v", wantID, actionIDs)
		}
	}
	if len(hits[len(hits)-1].Actions) != 0 {
		t.Fatalf("expected open_more entry to have no file context actions, got %+v", hits[len(hits)-1].Actions)
	}
	for _, act := range hits[0].Actions {
		switch act.ID {
		case "copy-path":
			if err := act.Execute(context.Background()); err != nil {
				t.Fatalf("copy-path action failed: %v", err)
			}
		case "copy-file":
			if err := act.Execute(context.Background()); err != nil {
				t.Fatalf("copy-file action failed: %v", err)
			}
		}
	}
	if len(h.clip.texts) != 2 || len(h.clip.files) != 2 {
		t.Fatalf("expected launcher file actions to copy path & file, got texts=%v files=%v", h.clip.texts, h.clip.files)
	}

	// Empty query returns nil, and CLI --find opens search window pre-filled.
	if empty := m.MatchAsync(context.Background(), purekit.MatchContext{Query: ""}); len(empty) != 0 {
		t.Fatalf("expected empty matcher results for empty query, got %d", len(empty))
	}
	p.CLICommands()[0].Execute([]string{"jthj"})
	if !p.HasOpenWindows() || len(p.view.items) != 1 || p.view.items[0].Name != "截图合集.png" {
		t.Fatalf("CLI --find Pinyin search failed: open=%v items=%+v", p.HasOpenWindows(), p.view.items)
	}
}

func TestRunHelperCLIArgs(t *testing.T) {
	if handled, code := RunHelperCLI([]string{"--settings"}); handled || code != 0 {
		t.Fatalf("non-helper args = (%v, %d), want (false, 0)", handled, code)
	}
	if handled, code := RunHelperCLI([]string{"--find-helper"}); !handled || code != 2 {
		t.Fatalf("missing pipe = (%v, %d), want (true, 2)", handled, code)
	}
}

func TestToggleColumnSortTwiceAndMetaUpdateNoLoop(t *testing.T) {
	h := newTestFindHost(t)
	p := NewPlugin()
	recs := make([]usn.Record, 0, 250)
	for i := 0; i < 250; i++ {
		recs = append(recs, usn.Record{
			FRN:       uint64(100 + i),
			ParentFRN: 5,
			Attrs:     0x20,
			Name:      "note_" + string(rune('a'+(i%26))) + "_" + string(rune('0'+((i/26)%10))) + ".md",
		})
	}
	src := &stubVolumeSource{
		vols: []usn.VolumeInfo{{Letter: 'D', Label: "Work", Serial: 202, JournalID: 9, NextUsn: 64, RootFRN: 5}},
		recs: map[byte][]usn.Record{'D': recs},
	}
	p.SetEngineOptionsForTest(engine.Options{
		SourceOverride:          src,
		DisableDefaultUserRoots: true,
		EnableNTFS:              true,
		USNPollInterval:         50 * time.Millisecond,
	})
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p.Stats().TotalFiles >= 250 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	p.OpenSearch("*.md")
	v := p.view
	if v == nil || len(v.items) != 250 {
		t.Fatalf("expected 250 items, got %v", v)
	}

	// Simulate user clicking Name column header twice (ASC -> DESC).
	v.selected = 42
	v.toggleColumnSort(engine.SortName, false)
	if v.sortBy != engine.SortName || v.sortDesc || v.selected != 0 {
		t.Fatalf("first Name sort unexpected: sortBy=%d desc=%v selected=%d", v.sortBy, v.sortDesc, v.selected)
	}
	firstAsc := v.items[0].Name

	v.selected = 37
	v.toggleColumnSort(engine.SortName, false)
	if v.sortBy != engine.SortName || !v.sortDesc || v.selected != 0 {
		t.Fatalf("second Name sort unexpected: sortBy=%d desc=%v selected=%d", v.sortBy, v.sortDesc, v.selected)
	}
	firstDesc := v.items[0].Name
	if firstAsc >= firstDesc {
		t.Fatalf("expected ASC first (%q) < DESC first (%q)", firstAsc, firstDesc)
	}

	// onMetaUpdated must never re-run Search or mutate items.
	beforeSlicePtr := &v.items[0]
	p.onMetaUpdated()
	if &v.items[0] != beforeSlicePtr {
		t.Fatal("onMetaUpdated must only invalidate, never re-run Search")
	}
}
