//go:build windows

package purerecord

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	"pureutils/pkg/purekit/storage"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purerecord/engine"
)

type fakeClipboardIO struct {
	mu      sync.Mutex
	content *core.ClipboardContent
}

func (f *fakeClipboardIO) Read() (*core.ClipboardContent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.content == nil {
		return nil, nil
	}
	cp := *f.content
	cp.Files = append([]string(nil), f.content.Files...)
	return &cp, nil
}

func (f *fakeClipboardIO) ReadImagePNG() ([]byte, error) { return nil, nil }

func (f *fakeClipboardIO) Write(c *core.ClipboardContent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c == nil {
		f.content = nil
		return nil
	}
	cp := *c
	cp.Files = append([]string(nil), c.Files...)
	f.content = &cp
	return nil
}

type mockHost struct {
	paths    core.Paths
	cfgMgr   *config.Manager
	storeMgr *storage.Manager
	bus      *purekit.Bus
	clip     *clipboard.Manager
	hostCfg  config.HostConfig
	notices  []string
}

func newTestHost(t *testing.T) *mockHost {
	t.Helper()
	home := t.TempDir()
	paths := core.Paths{
		Home:     home,
		DB:       filepath.Join(home, "pureutils.db"),
		Settings: filepath.Join(home, "settings.json"),
		Images:   filepath.Join(home, "images"),
		Logs:     filepath.Join(home, "logs"),
	}
	cfgMgr, err := config.Open(paths.Settings)
	if err != nil {
		t.Fatal(err)
	}
	storeMgr, err := storage.NewManager(home)
	if err != nil {
		t.Fatal(err)
	}
	fio := &fakeClipboardIO{}
	return &mockHost{
		paths:    paths,
		cfgMgr:   cfgMgr,
		storeMgr: storeMgr,
		bus:      purekit.NewBus(),
		clip:     clipboard.NewManager(fio, nil, func() string { return "" }, clipboard.ManagerOptions{Debounce: 20 * time.Millisecond}),
		hostCfg:  config.DefaultHostConfig(),
	}
}

func (h *mockHost) Config(id string) config.Section            { return h.cfgMgr.Section(id) }
func (h *mockHost) HostConfig() config.HostConfig              { return h.hostCfg.Clone() }
func (h *mockHost) SaveHostConfig(c config.HostConfig) error { h.hostCfg = c.Clone(); return nil }
func (h *mockHost) Storage(id string) storage.PluginStorage    { return h.storeMgr.Plugin(id) }
func (h *mockHost) Clipboard() clipboard.Service               { return h.clip }
func (h *mockHost) Bus() *purekit.Bus                          { return h.bus }
func (h *mockHost) Log() *core.Logger                          { return nil }
func (h *mockHost) Notify(title, body string)                  { h.notices = append(h.notices, title+": "+body) }
func (h *mockHost) Headless() bool                             { return true }
func (h *mockHost) Paths() core.Paths                          { return h.paths }
func (h *mockHost) ModuleEnabled(id core.ModuleID) bool        { return true }
func (h *mockHost) ReloadHotkeys()                             {}
func (h *mockHost) RebuildTray()                               {}
func (h *mockHost) OpenSettings(string)                        {}
func (h *mockHost) ExecuteCommand(core.Command, ...string)     {}
func (h *mockHost) HotkeyError(core.Command) string            { return "" }
func (h *mockHost) SetGlobalHookSuppressed(string, bool)       {}
func (h *mockHost) IsGlobalHookSuppressed() bool               { return false }
func (h *mockHost) NotifyWindowClosed()                        {}

type fakeBackend struct{}

func (fakeBackend) Name() string        { return "fake-engine" }
func (fakeBackend) Available() bool     { return true }
func (fakeBackend) SupportsPause() bool { return true }
func (fakeBackend) SupportsAudio() bool { return true }
func (fakeBackend) Start(engine.CaptureRequest) (engine.LiveSession, error) {
	return nil, nil
}
func (fakeBackend) ProbeMedia(string) (engine.MediaInfo, error) {
	return engine.MediaInfo{
		Width: 1280, Height: 720, FPS: 30, DurationSec: 6,
		SizeBytes: 512, VideoCodec: "h264", PixFmt: "yuv420p",
		AudioCodec: "aac", HasAudio: true, FastStart: true,
	}, nil
}
func (fakeBackend) TranscodeMP4(_ context.Context, _, outPath string, _ engine.MP4TranscodePlan, _ bool) error {
	return os.WriteFile(outPath, []byte("mock-mp4"), 0o644)
}
func (fakeBackend) TranscodeGIF(_ context.Context, _, outPath string, _ engine.GIFTranscodePlan) error {
	return os.WriteFile(outPath, []byte("GIF89a-mock"), 0o644)
}

func TestPureRecordPluginWiringBusAndWeChatPipeline(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	if len(p.Features()) != 4 || len(p.Hotkeys()) != 3 || len(p.TrayItems()) != 4 || len(p.CLICommands()) != 4 {
		t.Fatalf("unexpected metadata counts: features=%d hotkeys=%d tray=%d cli=%d",
			len(p.Features()), len(p.Hotkeys()), len(p.TrayItems()), len(p.CLICommands()))
	}
	if !h.bus.Has(purekit.CapScreenRecord) {
		t.Fatal("expected CapScreenRecord registered on Bus")
	}

	// Verify border strip geometry never overlaps captured interior rect.
	r := core.RectI{X: 100, Y: 200, W: 800, H: 600}
	strips := computeBorderStrips(r, 3)
	if strips[0] != (core.RectI{X: 97, Y: 197, W: 806, H: 3}) ||
		strips[1] != (core.RectI{X: 97, Y: 800, W: 806, H: 3}) ||
		strips[2] != (core.RectI{X: 97, Y: 200, W: 3, H: 600}) ||
		strips[3] != (core.RectI{X: 900, Y: 200, W: 3, H: 600}) {
		t.Fatalf("unexpected border strips: %+v", strips)
	}

	// Trigger region recording via CapScreenRecord Bus contract -> WeChat export -> CF_HDROP clipboard.
	saveDir := t.TempDir()
	cfg := p.Config()
	cfg.SaveFolder = saveDir
	cfg.AutoCopyFile = true
	cfg.DefaultPreset = config.RecordPresetWeChatVideo24M
	if err := p.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}

	if err := purekit.CallScreenRecordRegion(context.Background(), h.bus, core.RectI{X: 10, Y: 20, W: 801, H: 601}); err != nil {
		t.Fatalf("CallScreenRecordRegion: %v", err)
	}
	if p.session == nil || !p.HasOpenWindows() {
		t.Fatal("expected active session after Bus call")
	}
	if p.session.rect.W != 800 || p.session.rect.H != 600 {
		t.Fatalf("expected even snapped dims, got %+v", p.session.rect)
	}
	p.session.backend = fakeBackend{}

	rawPath := filepath.Join(saveDir, "raw_bus.mp4")
	if err := os.WriteFile(rawPath, []byte("raw-video-stream"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := p.session.completeRawFile(context.Background(), rawPath, false)
	if err != nil {
		t.Fatalf("completeRawFile: %v", err)
	}
	if !res.CopiedToClipboard || res.OutputPath == "" {
		t.Fatalf("expected WeChat export copied to clipboard: %+v", res)
	}
	cur, err := h.clip.Read()
	if err != nil || cur == nil || len(cur.Files) != 1 || cur.Files[0] != res.OutputPath {
		t.Fatalf("clipboard CF_HDROP files = %+v (err=%v), want [%s]", cur, err, res.OutputPath)
	}
	p.session.cancel()
	if p.session != nil {
		t.Fatal("expected session cleared on cancel")
	}

	// Test window picker hit-testing and lock-to-session flow in headless mode.
	p.StartWindowRecord()
	if p.picker == nil || p.picker.mode != pickerModeWindow {
		t.Fatalf("expected window picker open")
	}
	p.picker.monitor = platform.Monitor{Bounds: core.RectI{X: 0, Y: 0, W: 1920, H: 1080}, Scale: 1}
	p.picker.windows = []platform.CapturableWindow{
		{HWND: 1234, PID: 5678, Title: "Target App", ExeName: "app", Bounds: core.RectI{X: 50, Y: 60, W: 901, H: 501}},
	}
	cw := p.picker.hitWindow(core.Point{X: 200, Y: 200})
	if cw == nil || cw.HWND != 1234 {
		t.Fatalf("expected hitWindow to match Target App, got %+v", cw)
	}
	p.picker.pickWindow(*cw)
	if p.picker != nil || p.session == nil || p.session.mode != engine.SourceWindow || p.session.targetHWND != 1234 || p.session.targetPID != 5678 {
		t.Fatalf("expected window picker to transition into SourceWindow session: picker=%v sess=%+v", p.picker, p.session)
	}
	if p.session.rect.W != 900 || p.session.rect.H != 500 {
		t.Fatalf("expected window dims snapped even: %+v", p.session.rect)
	}
	p.session.cancel()

	// Ensure image pkg import stays clean for synthetic UI check if needed
	_ = image.Rect(0, 0, 1, 1)
}

func TestPureRecordSettingsTabPersistence(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	tab := p.SettingsTab()
	if tab == nil || tab.ID != PluginID {
		t.Fatalf("unexpected SettingsTab: %+v", tab)
	}
	sv := tab.NewView(h)
	st := ui.NewTester(func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		ui.Column(c).Fill().Background(pal.Bg).Padding(16).Gap(12).Children(func() {
			sv.Render(c, pal)
		})
	}, 720, 1400)
	st.Frame()
	if !st.HasText("默认微信预置与导出路径") || !st.HasText("录制、音频与取景框行为") || !st.HasText("录屏转码原生引擎") || !st.HasText("测试") {
		t.Fatalf("PureRecord settings tab missing cards/beta badge: %v", st.Texts())
	}
	if err := st.Click("微信动图/表情 · ≤980KB"); err != nil {
		t.Fatalf("click WeChat GIF preset: %v", err)
	}
	st.Frame()
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after changing default preset")
	}
	if err := sv.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded := config.LoadPureRecord(h.Config(PluginID))
	if loaded.DefaultPreset != config.RecordPresetWeChatGIF1M {
		t.Fatalf("DefaultPreset = %q, want %q", loaded.DefaultPreset, config.RecordPresetWeChatGIF1M)
	}
	sv.ResetDefaults()
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after ResetDefaults")
	}
}

func TestPureRecordBarInteractionsAndMicaTheme(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	if w, h := computeDesiredBarDIPSize(recordStateReady, drawerNone, true, false, 0, false); w != recordBarReadyWidthDIP || h != recordBarReadyHeightDIP {
		t.Fatalf("ready size = %dx%d, want %dx%d", w, h, recordBarReadyWidthDIP, recordBarReadyHeightDIP)
	}
	if _, h := computeDesiredBarDIPSize(recordStateReady, drawerPresets, true, false, 0, false); h != recordBarPresetDrawerHeightDIP {
		t.Fatalf("preset drawer height = %d, want %d", h, recordBarPresetDrawerHeightDIP)
	}
	if w, h := computeDesiredBarDIPSize(recordStateRecording, drawerNone, true, false, 0, false); w != recordBarLiveWidthDIP || h != recordBarLiveHeightDIP {
		t.Fatalf("live bar size = %dx%d, want %dx%d", w, h, recordBarLiveWidthDIP, recordBarLiveHeightDIP)
	}

	s := newLayoutSession(p, recordStateReady, drawerNone)
	tt := ui.NewTester(s.view, recordBarReadyWidthDIP, recordBarPresetDrawerHeightDIP)
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	if !tt.HasText("测试") {
		t.Fatalf("expected beta badge on ready dock, got %v", tt.Texts())
	}

	// Toggle system audio, microphone, and cursor buttons while preset is MP4.
	if err := tt.Click("系统声音"); err != nil {
		t.Fatalf("click 系统声音: %v", err)
	}
	if err := tt.Click("麦克风"); err != nil {
		t.Fatalf("click 麦克风: %v", err)
	}
	if err := tt.Click("录制鼠标"); err != nil {
		t.Fatalf("click 录制鼠标: %v", err)
	}
	tt.Frame()
	if s.systemAudio || !s.micAudio || s.includeCursor {
		t.Fatalf("unexpected inline toggle states: sys=%v mic=%v cursor=%v", s.systemAudio, s.micAudio, s.includeCursor)
	}

	// Open preset drawer, verify choices, and pick WeChat GIF 1M.
	if err := tt.Click("选择导出预设"); err != nil {
		t.Fatalf("click 选择导出预设: %v", err)
	}
	tt.Frame()
	if s.drawer != drawerPresets {
		t.Fatalf("drawer = %v, want drawerPresets", s.drawer)
	}
	if err := tt.Click("微信动图/表情 · ≤980KB"); err != nil {
		t.Fatalf("click GIF preset: %v", err)
	}
	tt.Frame()
	if s.presetID != config.RecordPresetWeChatGIF1M || s.drawer != drawerNone {
		t.Fatalf("expected preset=%q & collapsed drawer, got preset=%q drawer=%v", config.RecordPresetWeChatGIF1M, s.presetID, s.drawer)
	}

	// Light Mica frame must also render cleanly.
	tt.SetDark(false)
	tt.Frame()
	if tt.Image() == nil {
		t.Fatal("expected non-nil rendered Light Mica bar image")
	}
}

type fakeLiveSession struct {
	mu           sync.Mutex
	rawPath      string
	started      bool
	paused       bool
	stopped      bool
	elapsedMs    int64
	bytesWritten int64
}

func (f *fakeLiveSession) Start() error {
	f.mu.Lock()
	f.started = true
	f.mu.Unlock()
	return nil
}

func (f *fakeLiveSession) SetPaused(p bool) error {
	f.mu.Lock()
	f.paused = p
	f.mu.Unlock()
	return nil
}

func (f *fakeLiveSession) Stop() error {
	f.mu.Lock()
	f.stopped = true
	path := f.rawPath
	f.mu.Unlock()
	if path != "" {
		return os.WriteFile(path, []byte("mock-raw-mp4"), 0o644)
	}
	return nil
}

func (f *fakeLiveSession) Stats() (engine.LiveStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return engine.LiveStats{
		ElapsedMs:     f.elapsedMs,
		BytesWritten:  f.bytesWritten,
		Active:        f.started && !f.stopped,
		Paused:        f.paused,
		CaptureMethod: "WGC",
	}, nil
}

func (f *fakeLiveSession) Close() {}

type fakeRecordingBackend struct {
	fakeBackend
	mu       sync.Mutex
	sessions []*fakeLiveSession
	requests []engine.CaptureRequest
}

func (b *fakeRecordingBackend) Start(req engine.CaptureRequest) (engine.LiveSession, error) {
	ls := &fakeLiveSession{
		rawPath:      req.OutputPath,
		bytesWritten: 128 * 1024,
	}
	b.mu.Lock()
	b.sessions = append(b.sessions, ls)
	b.requests = append(b.requests, req)
	b.mu.Unlock()
	return ls, nil
}

func TestPureRecordLiveTimerAdvancesAcrossRepeatRecordingsAndPause(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	cfg := p.Config()
	cfg.SaveFolder = t.TempDir()
	cfg.AutoCopyFile = false
	cfg.DefaultPreset = config.RecordPresetWeChatVideo24M
	if err := p.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}

	p.StartRegionRecordForRect(core.RectI{X: 0, Y: 0, W: 640, H: 480})
	s := p.session
	if s == nil {
		t.Fatal("expected active session")
	}
	rb := &fakeRecordingBackend{}
	s.backend = rb

	// 1st recording: even if fakeLiveSession reports ElapsedMs=0, wall-clock fallback & pollLoop must advance timer.
	s.startRecording()
	s.mu.Lock()
	st := s.state
	s.mu.Unlock()
	if st != recordStateRecording {
		t.Fatalf("state = %v, want recordStateRecording", st)
	}

	tt := ui.NewTester(s.view, recordBarLiveWidthDIP, recordBarLiveHeightDIP)
	tt.Frame()
	if !tt.HasText("00:00") {
		t.Fatalf("expected initial live bar timer 00:00, got %v", tt.Texts())
	}

	time.Sleep(650 * time.Millisecond)
	s.mu.Lock()
	e1 := s.stats.ElapsedMs
	s.recStartedAt = s.recStartedAt.Add(-900 * time.Millisecond)
	s.mu.Unlock()
	if e1 < 400 {
		t.Fatalf("expected 1st recording pollLoop ElapsedMs >= 400ms, got %dms", e1)
	}
	time.Sleep(320 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("00:01") {
		t.Fatalf("expected live bar timer to advance to 00:01, got %v", tt.Texts())
	}

	// Pause must freeze elapsed time; resume must continue advancing without counting paused time.
	s.togglePause()
	time.Sleep(300 * time.Millisecond)
	s.mu.Lock()
	st = s.state
	pausedElapsed := s.stats.ElapsedMs
	s.mu.Unlock()
	if st != recordStatePaused {
		t.Fatalf("state = %v, want recordStatePaused", st)
	}
	time.Sleep(350 * time.Millisecond)
	s.mu.Lock()
	pausedAfter := s.stats.ElapsedMs
	s.mu.Unlock()
	if pausedAfter != pausedElapsed {
		t.Fatalf("expected elapsed frozen while paused (%d -> %d)", pausedElapsed, pausedAfter)
	}

	s.togglePause()
	time.Sleep(350 * time.Millisecond)
	s.mu.Lock()
	st = s.state
	resumedElapsed := s.stats.ElapsedMs
	s.mu.Unlock()
	if st != recordStateRecording || resumedElapsed <= pausedElapsed {
		t.Fatalf("expected resumed elapsed > %d, got state=%v elapsed=%d", pausedElapsed, st, resumedElapsed)
	}

	// Stop -> "Record Again" -> 2nd recording on the same recordSession must also run pollLoop & advance timer.
	s.stopAndExport()
	s.mu.Lock()
	st = s.state
	res := s.exportRes
	s.mu.Unlock()
	if st != recordStateDone || res == nil {
		t.Fatalf("expected recordStateDone with exportRes after stopAndExport, got state=%v res=%+v", st, res)
	}

	s.mu.Lock()
	s.state = recordStateReady
	s.drawer = drawerNone
	s.exportRes = nil
	s.statusNote = ""
	s.stats = engine.LiveStats{}
	s.recStartedAt = time.Time{}
	s.recPausedAt = time.Time{}
	s.recPausedDur = 0
	s.mu.Unlock()

	s.startRecording()
	tt.Frame()
	if !tt.HasText("00:00") {
		t.Fatalf("expected 2nd recording timer reset to 00:00, got %v", tt.Texts())
	}

	time.Sleep(650 * time.Millisecond)
	s.mu.Lock()
	e2 := s.stats.ElapsedMs
	s.recStartedAt = s.recStartedAt.Add(-900 * time.Millisecond)
	s.mu.Unlock()
	if e2 < 400 {
		t.Fatalf("expected 2nd recording pollLoop ElapsedMs >= 400ms, got %dms", e2)
	}
	time.Sleep(320 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("00:01") {
		t.Fatalf("expected 2nd recording live bar timer to advance to 00:01, got %v", tt.Texts())
	}
	rb.mu.Lock()
	sessCount := len(rb.sessions)
	rb.mu.Unlock()
	if sessCount != 2 {
		t.Fatalf("expected 2 live sessions started, got %d", sessCount)
	}

	s.cancel()
}

func TestPureRecordLiveRequestFPSForGIFAndMP4Presets(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	cfg := p.Config()
	cfg.SaveFolder = t.TempDir()
	cfg.AutoCopyFile = false
	cfg.PreferHardwareEnc = true
	if err := p.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		presetID string
		wantFPS  int
		wantRaw  bool
		wantHW   bool
	}{
		{presetID: config.RecordPresetWeChatGIF1M, wantFPS: 12, wantRaw: true, wantHW: false},
		{presetID: config.RecordPresetWeChatGIF5M, wantFPS: 15, wantRaw: true, wantHW: false},
		{presetID: config.RecordPresetWeChatVideo24M, wantFPS: 30, wantRaw: false, wantHW: true},
	}

	for _, tc := range cases {
		p.StartRegionRecordForRect(core.RectI{X: 0, Y: 0, W: 640, H: 480})
		s := p.session
		if s == nil {
			t.Fatalf("preset %s: expected active session", tc.presetID)
		}
		rb := &fakeRecordingBackend{}
		s.backend = rb
		s.mu.Lock()
		s.presetID = tc.presetID
		s.mu.Unlock()

		s.startRecording()
		rb.mu.Lock()
		if len(rb.requests) != 1 {
			rb.mu.Unlock()
			s.cancel()
			t.Fatalf("preset %s: expected 1 Start request, got %d", tc.presetID, len(rb.requests))
		}
		req := rb.requests[0]
		rb.mu.Unlock()

		if req.FPS != tc.wantFPS || req.LosslessRaw != tc.wantRaw || req.PreferHardwareEnc != tc.wantHW {
			s.cancel()
			t.Fatalf("preset %s: got FPS=%d LosslessRaw=%v PreferHW=%v, want FPS=%d LosslessRaw=%v PreferHW=%v",
				tc.presetID, req.FPS, req.LosslessRaw, req.PreferHardwareEnc, tc.wantFPS, tc.wantRaw, tc.wantHW)
		}
		s.cancel()
	}
}

func TestPureRecordLiveBarNeedsRepaint(t *testing.T) {
	var key liveBarPaintKey
	var need bool

	key, need = liveBarNeedsRepaint(key, engine.LiveStats{ElapsedMs: 250, BytesWritten: 1024, FramesEncoded: 7, CaptureMethod: "WGC"}, false)
	if !need {
		t.Fatal("expected initial liveBarNeedsRepaint to return true")
	}

	// Sub-second updates even with changed frame count or byte count should not trigger Mica repaint.
	for _, elapsed := range []int64{500, 750, 950} {
		key, need = liveBarNeedsRepaint(key, engine.LiveStats{ElapsedMs: elapsed, BytesWritten: elapsed * 100, FramesEncoded: elapsed / 30, CaptureMethod: "WGC"}, false)
		if need {
			t.Fatalf("elapsed=%dms: expected false on sub-second update", elapsed)
		}
	}

	// Whole-second tick should repaint.
	key, need = liveBarNeedsRepaint(key, engine.LiveStats{ElapsedMs: 1000, BytesWritten: 100000, FramesEncoded: 30, CaptureMethod: "WGC"}, false)
	if !need {
		t.Fatal("expected true when elapsed second changes")
	}

	// CaptureMethod change should repaint even within the same second.
	key, need = liveBarNeedsRepaint(key, engine.LiveStats{ElapsedMs: 1200, BytesWritten: 100000, FramesEncoded: 35, CaptureMethod: "GDI"}, false)
	if !need {
		t.Fatal("expected true when CaptureMethod changes")
	}

	// Pause state change should repaint immediately within the same second.
	_, need = liveBarNeedsRepaint(key, engine.LiveStats{ElapsedMs: 1250, BytesWritten: 100000, FramesEncoded: 35, CaptureMethod: "GDI"}, true)
	if !need {
		t.Fatal("expected true when paused toggles")
	}
}

func TestPureRecordPickerDimmedBackdropAndLoggerNilSafe(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 640; x++ {
			frame.SetRGBA(x, y, color.RGBA{R: 200, G: 160, B: 120, A: 255})
		}
	}
	monRect := core.RectI{X: 0, Y: 0, W: 640, H: 480}
	ps := &pickerSession{
		frame:    frame,
		monitor:  platform.Monitor{Bounds: monRect, Work: monRect, Scale: 1, Primary: true},
		monitors: []platform.Monitor{{Bounds: monRect, Work: monRect, Scale: 1, Primary: true}},
		backdrop: ui.NewBitmap(frame),
		cursor:   core.Point{X: 320, Y: 240},
		mode:     pickerModeRegion,
		dragging: true,
		dragStart: core.Point{X: 100, Y: 80},
		dragCurrent: core.Point{X: 360, Y: 280},
		contentW: 640,
		contentH: 480,
	}
	defer func() {
		if ps.backdrop != nil {
			ps.backdrop.ReleasePixels()
		}
		if ps.dimmedBackdrop != nil {
			ps.dimmedBackdrop.ReleasePixels()
		}
	}()

	dimBmp := ps.ensureDimmedBackdrop()
	if dimBmp == nil {
		t.Fatal("expected non-nil dimmedBackdrop")
	}
	bw, bh := dimBmp.Size()
	if bw != 640 || bh != 480 {
		t.Fatalf("dimmedBackdrop size = %dx%d, want 640x480", bw, bh)
	}

	tt := ui.NewTester(ps.view, 640, 480)
	for _, vibrant := range []bool{true, false} {
		for _, dark := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			tt.SetDark(dark)
			tt.Frame()
			tt.Advance(500 * time.Millisecond)
			if tt.Image() == nil {
				t.Fatalf("expected non-nil picker frame for vibrant=%v dark=%v", vibrant, dark)
			}
		}
	}

	// Nil-safe logging when host/logger is absent.
	(&recordSession{}).logInfof("nil-safe check %d", 1)
	(&recordSession{plugin: NewPlugin()}).logInfof("nil-host check %d", 2)
}

func TestPureRecordBorderHitTestDragAndPillGeometry(t *testing.T) {
	rect := core.RectI{X: 100, Y: 100, W: 400, H: 300}
	bounds := core.RectI{X: 0, Y: 0, W: 1920, H: 1080}

	// Hit-testing on top drag pill, corners, midpoints, and edges.
	if h := hitTestBorderHandle(rect, 4, 250, 80); h != borderHandleMove {
		t.Fatalf("pill hit = %v, want borderHandleMove", h)
	}
	if h := hitTestBorderHandle(rect, 0, 100, 95); h != borderHandleNW {
		t.Fatalf("top-left corner hit = %v, want borderHandleNW", h)
	}
	if h := hitTestBorderHandle(rect, 0, 500, 95); h != borderHandleNE {
		t.Fatalf("top-right corner hit = %v, want borderHandleNE", h)
	}
	if h := hitTestBorderHandle(rect, 0, 300, 95); h != borderHandleN {
		t.Fatalf("top-mid hit = %v, want borderHandleN", h)
	}
	if h := hitTestBorderHandle(rect, 0, 200, 95); h != borderHandleMove {
		t.Fatalf("top edge between NW and N hit = %v, want borderHandleMove", h)
	}
	if h := hitTestBorderHandle(rect, 1, 100, 404); h != borderHandleSW {
		t.Fatalf("bottom-left corner hit = %v, want borderHandleSW", h)
	}
	if h := hitTestBorderHandle(rect, 1, 500, 404); h != borderHandleSE {
		t.Fatalf("bottom-right corner hit = %v, want borderHandleSE", h)
	}
	if h := hitTestBorderHandle(rect, 1, 300, 404); h != borderHandleS {
		t.Fatalf("bottom-mid hit = %v, want borderHandleS", h)
	}
	if h := hitTestBorderHandle(rect, 1, 200, 404); h != borderHandleMove {
		t.Fatalf("bottom edge hit = %v, want borderHandleMove", h)
	}
	if h := hitTestBorderHandle(rect, 2, 95, 250); h != borderHandleW {
		t.Fatalf("left-mid hit = %v, want borderHandleW", h)
	}
	if h := hitTestBorderHandle(rect, 2, 95, 170); h != borderHandleMove {
		t.Fatalf("left edge hit = %v, want borderHandleMove", h)
	}
	if h := hitTestBorderHandle(rect, 3, 504, 250); h != borderHandleE {
		t.Fatalf("right-mid hit = %v, want borderHandleE", h)
	}
	if h := hitTestBorderHandle(rect, 3, 504, 330); h != borderHandleMove {
		t.Fatalf("right edge hit = %v, want borderHandleMove", h)
	}

	// Narrow rect (<120px side) omits midpoint handles in favor of move.
	narrow := core.RectI{X: 100, Y: 100, W: 80, H: 80}
	if h := hitTestBorderHandle(narrow, 0, 140, 95); h != borderHandleMove {
		t.Fatalf("narrow top-mid hit = %v, want borderHandleMove", h)
	}
	if h := hitTestBorderHandle(narrow, 2, 95, 140); h != borderHandleMove {
		t.Fatalf("narrow left-mid hit = %v, want borderHandleMove", h)
	}

	// Move preserves dimensions and clamps cleanly to desktop bounds.
	moved := applyBorderDrag(rect, borderHandleMove, 3000, -500, bounds)
	if moved != (core.RectI{X: 1520, Y: 0, W: 400, H: 300}) {
		t.Fatalf("clamped move = %+v, want {X:1520 Y:0 W:400 H:300}", moved)
	}

	// All 8 resize handles: verify even-pixel snap, min 64px clamp, and stationary opposite edge.
	nw := applyBorderDrag(rect, borderHandleNW, 15, 9, bounds)
	if nw.X+nw.W != rect.X+rect.W || nw.Y+nw.H != rect.Y+rect.H || nw.W%2 != 0 || nw.H%2 != 0 || nw.W != 384 || nw.H != 290 {
		t.Fatalf("NW resize = %+v", nw)
	}
	n := applyBorderDrag(rect, borderHandleN, 0, 290, bounds)
	if n.Y+n.H != rect.Y+rect.H || n.H != borderMinRegionSidePx || n.W != rect.W {
		t.Fatalf("N min-clamp resize = %+v", n)
	}
	ne := applyBorderDrag(rect, borderHandleNE, 11, -10, bounds)
	if ne.X != rect.X || ne.Y+ne.H != rect.Y+rect.H || ne.W != 410 || ne.H != 310 {
		t.Fatalf("NE resize = %+v", ne)
	}
	e := applyBorderDrag(rect, borderHandleE, -500, 0, bounds)
	if e.X != rect.X || e.W != borderMinRegionSidePx || e.H != rect.H {
		t.Fatalf("E min-clamp resize = %+v", e)
	}
	se := applyBorderDrag(rect, borderHandleSE, 21, 13, bounds)
	if se.X != rect.X || se.Y != rect.Y || se.W != 420 || se.H != 312 {
		t.Fatalf("SE resize = %+v", se)
	}
	s := applyBorderDrag(rect, borderHandleS, 0, -500, bounds)
	if s.Y != rect.Y || s.H != borderMinRegionSidePx || s.W != rect.W {
		t.Fatalf("S min-clamp resize = %+v", s)
	}
	sw := applyBorderDrag(rect, borderHandleSW, -20, 15, bounds)
	if sw.X+sw.W != rect.X+rect.W || sw.Y != rect.Y || sw.W != 420 || sw.H != 314 {
		t.Fatalf("SW resize = %+v", sw)
	}
	w := applyBorderDrag(rect, borderHandleW, 999, 0, bounds)
	if w.X+w.W != rect.X+rect.W || w.W != borderMinRegionSidePx || w.H != rect.H {
		t.Fatalf("W min-clamp resize = %+v", w)
	}

	// Drag pill placement: normal top, top-edge flip to bottom, horizontal clamp.
	topPill := computeDragPillRect(rect, bounds, 160, 26)
	if topPill != (core.RectI{X: 220, Y: 70, W: 160, H: 26}) {
		t.Fatalf("topPill = %+v", topPill)
	}
	flipPill := computeDragPillRect(core.RectI{X: 0, Y: 10, W: 300, H: 200}, bounds, 160, 26)
	if flipPill != (core.RectI{X: 70, Y: 214, W: 160, H: 26}) {
		t.Fatalf("flipPill = %+v", flipPill)
	}
	rightClampPill := computeDragPillRect(core.RectI{X: 1850, Y: 200, W: 70, H: 100}, bounds, 160, 26)
	if rightClampPill.X != 1756 {
		t.Fatalf("rightClampPill = %+v, want X=1756", rightClampPill)
	}
}

func TestPureRecordSessionBorderDragUpdatesRecordingRectAndPreparingCTA(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	cfg := p.Config()
	cfg.SaveFolder = t.TempDir()
	cfg.AutoCopyFile = false
	if err := p.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}

	p.StartRegionRecordForRect(core.RectI{X: 100, Y: 100, W: 640, H: 480})
	s := p.session
	if s == nil {
		t.Fatal("expected active session")
	}
	rb := &fakeRecordingBackend{}
	s.backend = rb

	// Drag/resize border while ready must update session rect & source chip dimensions.
	moved := core.RectI{X: 240, Y: 180, W: 720, H: 420}
	s.onBorderRectChanged(moved, true)
	s.onBorderRectChanged(moved, false)
	s.mu.Lock()
	gotRect := s.rect
	s.mu.Unlock()
	if gotRect != moved {
		t.Fatalf("rect after onBorderRectChanged = %+v, want %+v", gotRect, moved)
	}

	// Arrow-key nudge in ready state updates region origin while keeping size.
	s.nudgeRegion(10, -20)
	s.mu.Lock()
	nudgedRect := s.rect
	s.mu.Unlock()
	if nudgedRect.W != 720 || nudgedRect.H != 420 {
		t.Fatalf("expected nudgeRegion to preserve dims, got %+v", nudgedRect)
	}

	// Start recording must use the updated rect and ignore further border drag callbacks.
	s.startRecording()
	rb.mu.Lock()
	if len(rb.requests) != 1 || rb.requests[0].Rect != nudgedRect {
		rb.mu.Unlock()
		t.Fatalf("backend Start rect = %+v, want %+v", rb.requests, nudgedRect)
	}
	rb.mu.Unlock()

	s.onBorderRectChanged(core.RectI{X: 0, Y: 0, W: 320, H: 240}, false)
	s.mu.Lock()
	lockedRect := s.rect
	s.mu.Unlock()
	if lockedRect != nudgedRect {
		t.Fatalf("expected border drag ignored during recording, got %+v", lockedRect)
	}
	s.cancel()

	// Verify Preparing CTA renders cleanly in ZH and EN (zero Han characters) across Mica/fallback.
	sPrep := newLayoutSession(p, recordStateReady, drawerNone)
	sPrep.backend = nil
	sPrep.engineProbing = true
	sPrep.engineLikely = true

	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)
	ttZH := ui.NewTester(sPrep.view, recordBarReadyWidthDIP, recordBarReadyHeightDIP)
	for _, vibrant := range []bool{true, false} {
		for _, dark := range []bool{true, false} {
			ttZH.SetVibrancy(vibrant)
			ttZH.SetDark(dark)
			ttZH.Frame()
			ttZH.Advance(500 * time.Millisecond)
			if !ttZH.HasText("准备中…") {
				t.Fatalf("ZH vibrant=%v dark=%v: expected 准备中…, got %v", vibrant, dark, ttZH.Texts())
			}
			if ttZH.Image() == nil {
				t.Fatalf("ZH vibrant=%v dark=%v: nil image", vibrant, dark)
			}
		}
	}

	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)
	ttEN := ui.NewTester(sPrep.view, recordBarReadyWidthDIP, recordBarReadyHeightDIP)
	for _, vibrant := range []bool{true, false} {
		for _, dark := range []bool{true, false} {
			ttEN.SetVibrancy(vibrant)
			ttEN.SetDark(dark)
			ttEN.Frame()
			ttEN.Advance(500 * time.Millisecond)
			if !ttEN.HasText("Loading…") {
				t.Fatalf("EN vibrant=%v dark=%v: expected Loading…, got %v", vibrant, dark, ttEN.Texts())
			}
			for _, txt := range ttEN.Texts() {
				for _, r := range txt {
					if unicode.Is(unicode.Han, r) {
						t.Fatalf("EN vibrant=%v dark=%v: unexpected Han text %q", vibrant, dark, txt)
					}
				}
			}
			if ttEN.Image() == nil {
				t.Fatalf("EN vibrant=%v dark=%v: nil image", vibrant, dark)
			}
		}
	}
}

func TestPickerSessionRemoteDesktopOptimizations(t *testing.T) {
	restoreRDP := platform.SetRemoteSessionForTest(func() bool { return true })
	defer restoreRDP()

	frame := image.NewRGBA(image.Rect(0, 0, 320, 200))
	winA := platform.CapturableWindow{HWND: 101, Title: "WinA", Bounds: core.RectI{X: 10, Y: 10, W: 120, H: 120}}
	winB := platform.CapturableWindow{HWND: 202, Title: "WinB", Bounds: core.RectI{X: 160, Y: 10, W: 120, H: 120}}
	s := &pickerSession{
		frame:    frame,
		backdrop: ui.NewBitmap(frame),
		monitor:  platform.Monitor{Bounds: core.RectI{W: 320, H: 200}, Scale: 1},
		contentW: 320,
		contentH: 200,
		mode:     pickerModeRegion,
		windows:  []platform.CapturableWindow{winA, winB},
		cursor:   core.Point{X: 30, Y: 40},
	}
	s.hoveredWindow = s.hitWindow(s.cursor)

	// Hover inside same window must not trigger repaints over RDP.
	if s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 40, Y: 50}) {
		t.Fatal("picker hover inside same window in RDP should not request repaint")
	}
	// Moving into another window triggers a repaint.
	if !s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 180, Y: 50}) {
		t.Fatal("picker hover entering a different window in RDP should request repaint")
	}

	// Dragging coalesces rapid moves inside rdpPickerMoveFrameInterval.
	if !s.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 20, Y: 20}) {
		t.Fatal("picker pointer down should paint immediately")
	}
	if s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 120, Y: 110}) {
		t.Fatal("immediate picker drag move inside interval should coalesce")
	}
	if s.dragCurrent.X != 120 || s.dragCurrent.Y != 110 {
		t.Fatalf("picker dragCurrent = %+v, want (120,110)", s.dragCurrent)
	}
	s.remoteMoveMu.Lock()
	s.remoteLastPaintAt = time.Now().Add(-2 * rdpPickerMoveFrameInterval)
	s.remoteMoveMu.Unlock()
	if !s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 150, Y: 120}) {
		t.Fatal("picker drag move after interval should paint")
	}

	// Render check across Dark/Light & vibrancy modes.
	tt := ui.NewTester(s.view, 320, 200)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			if tt.Image() == nil {
				t.Fatalf("vibrant=%v dark=%v returned nil image", vibrant, dark)
			}
		}
	}
}
