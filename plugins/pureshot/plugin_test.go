package pureshot

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"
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
	"pureutils/pkg/purekit/storage"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/pureshot/annotate"
	"pureutils/plugins/pureshot/ocr"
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
	c := *f.content
	c.Files = append([]string(nil), f.content.Files...)
	c.ImagePNG = append([]byte(nil), f.content.ImagePNG...)
	c.Formats = append([]string(nil), f.content.Formats...)
	return &c, nil
}

func (f *fakeClipboardIO) ReadImagePNG() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.content == nil {
		return nil, nil
	}
	return append([]byte(nil), f.content.ImagePNG...), nil
}

func (f *fakeClipboardIO) Write(c *core.ClipboardContent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c == nil {
		f.content = nil
		return nil
	}
	cp := *c
	cp.Files = append([]string(nil), c.Files...)
	cp.ImagePNG = append([]byte(nil), c.ImagePNG...)
	cp.Formats = append([]string(nil), c.Formats...)
	f.content = &cp
	return nil
}

type mockHost struct {
	paths      core.Paths
	cfgMgr     *config.Manager
	storeMgr   *storage.Manager
	bus        *purekit.Bus
	clip       *clipboard.Manager
	io         *fakeClipboardIO
	hostCfg    config.HostConfig
	notices    []string
	rebuilds   int
	suppressed map[string]bool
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
		paths:      paths,
		cfgMgr:     cfgMgr,
		storeMgr:   storeMgr,
		bus:        purekit.NewBus(),
		io:         fio,
		clip:       clipboard.NewManager(fio, nil, func() string { return "" }, clipboard.ManagerOptions{Debounce: 20 * time.Millisecond}),
		hostCfg:    config.DefaultHostConfig(),
		suppressed: map[string]bool{},
	}
}

func (h *mockHost) Config(id string) config.Section          { return h.cfgMgr.Section(id) }
func (h *mockHost) HostConfig() config.HostConfig            { return h.hostCfg.Clone() }
func (h *mockHost) SaveHostConfig(c config.HostConfig) error { h.hostCfg = c.Clone(); return nil }
func (h *mockHost) Storage(id string) storage.PluginStorage  { return h.storeMgr.Plugin(id) }
func (h *mockHost) Clipboard() clipboard.Service             { return h.clip }
func (h *mockHost) Bus() *purekit.Bus                        { return h.bus }
func (h *mockHost) Log() *core.Logger                        { return nil }
func (h *mockHost) Notify(title, body string)                { h.notices = append(h.notices, title+": "+body) }
func (h *mockHost) Headless() bool                           { return true }
func (h *mockHost) Paths() core.Paths                        { return h.paths }
func (h *mockHost) ModuleEnabled(id core.ModuleID) bool      { return true }
func (h *mockHost) ReloadHotkeys()                           {}
func (h *mockHost) RebuildTray()                             { h.rebuilds++ }
func (h *mockHost) OpenSettings(string)                      {}
func (h *mockHost) ExecuteCommand(core.Command, ...string)   {}
func (h *mockHost) HotkeyError(core.Command) string          { return "" }
func (h *mockHost) SetGlobalHookSuppressed(src string, on bool) {
	if on {
		h.suppressed[src] = true
	} else {
		delete(h.suppressed, src)
	}
}
func (h *mockHost) IsGlobalHookSuppressed() bool { return len(h.suppressed) > 0 }
func (h *mockHost) NotifyWindowClosed()          {}

func encodeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPureShotCaptureAndEphemeralColorWithoutPureClip(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = p.Stop() }()

	var events []clipboard.Event
	unsub := h.clip.Subscribe(func(ev clipboard.Event) {
		events = append(events, ev)
	})
	defer unsub()

	frame := image.NewRGBA(image.Rect(0, 0, 100, 80))
	doc := annotate.NewDocument(40, 30)
	res, err := p.Capture().Complete(frame, image.Rect(10, 10, 50, 40), doc, "copy")
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if !res.Copied || res.Width != 40 || res.Height != 30 {
		t.Fatalf("unexpected ShotResult: %+v", res)
	}
	if len(events) != 1 || !events[0].SelfWrite || events[0].Source != PluginID || events[0].Ephemeral {
		t.Fatalf("expected pureshot self-write event, got %+v", events)
	}
	cur, err := h.clip.Read()
	if err != nil || cur == nil || !bytes.Equal(cur.ImagePNG, res.PNG) {
		t.Fatalf("clipboard did not receive screenshot PNG")
	}
	shots, err := p.Repo().RecentShots(10)
	if err != nil || len(shots) != 1 || shots[0].Width != 40 {
		t.Fatalf("expected 1 row in shots.db, got %+v (err=%v)", shots, err)
	}

	// Magnifier color copy uses WriteEphemeralText: writes clipboard without emitting history event.
	sess := &captureSession{plugin: p, magnifierColor: color.RGBA{R: 0x12, G: 0xAB, B: 0xEF, A: 0xFF}}
	sess.copyMagnifierColor()
	if len(events) != 1 {
		t.Fatalf("expected ephemeral magnifier copy NOT to emit subscriber event; got %d events", len(events))
	}
	cur, _ = h.clip.Read()
	if cur == nil || cur.Text != "#12ABEF" {
		t.Fatalf("expected #12ABEF in clipboard, got %+v", cur)
	}
}

func TestPureShotPinClipboardFallbackWithoutPureClip(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	if h.bus.Has(purekit.CapClipboardHistory) {
		t.Fatal("expected no CapClipboardHistory in standalone PureShot test")
	}

	_ = h.io.Write(&core.ClipboardContent{Text: "fallback pin text"})
	p.PinClipboardSync()
	if p.PinnedCount() != 1 || len(p.PinnedRecords()) != 1 || p.PinnedRecords()[0].Text != "fallback pin text" {
		t.Fatalf("F3 text fallback failed: count=%d recs=%+v notices=%v", p.PinnedCount(), p.PinnedRecords(), h.notices)
	}

	_ = h.io.Write(&core.ClipboardContent{ImagePNG: encodeTestPNG(t, 24, 18, color.RGBA{R: 200, A: 255})})
	p.PinClipboardSync()
	if p.PinnedCount() != 2 || !p.PinnedRecords()[1].IsImage || p.PinnedRecords()[1].Width != 24 {
		t.Fatalf("F3 image fallback failed: count=%d recs=%+v", p.PinnedCount(), p.PinnedRecords())
	}
}

func TestPureShotPinClipboardSequentialViaHistoryBus(t *testing.T) {
	h := newTestHost(t)

	var onChangedFn func()
	entries := []purekit.HistoryEntry{
		{ID: 20, Kind: core.KindText, Preview: "newest item"},
		{ID: 10, Kind: core.KindText, Preview: "older item"},
	}
	contents := map[int64]*core.ClipboardContent{
		20: {Text: "newest item"},
		10: {Text: "older item"},
	}
	_ = h.bus.Register(purekit.CapClipboardHistory, func(_ context.Context, raw any) (any, error) {
		req := raw.(purekit.ClipboardHistoryRequest)
		switch req.Action {
		case "subscribe_changed":
			onChangedFn = req.OnChanged
			return purekit.ClipboardHistoryResponse{Active: true, Monitoring: true, Unsubscribe: func() {}}, nil
		case "flush":
			return purekit.ClipboardHistoryResponse{Active: true, Monitoring: true}, nil
		case "list_recent":
			return purekit.ClipboardHistoryResponse{Active: true, Monitoring: true, Entries: entries}, nil
		case "load_content":
			return purekit.ClipboardHistoryResponse{Active: true, Monitoring: true, Content: contents[req.EntryID]}, nil
		default:
			return purekit.ClipboardHistoryResponse{Active: true, Monitoring: true}, nil
		}
	})

	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// 1st F3 -> newest (cascade 0)
	p.PinClipboardSync()
	// 2nd F3 -> older (cascade 1)
	p.PinClipboardSync()
	// 3rd F3 -> exhausted notification
	p.PinClipboardSync()

	recs := p.PinnedRecords()
	if len(recs) != 2 || recs[0].Text != "newest item" || recs[0].Cascade != 0 || recs[1].Text != "older item" || recs[1].Cascade != 1 {
		t.Fatalf("unexpected sequential pins: %+v", recs)
	}
	if len(h.notices) == 0 {
		t.Fatal("expected exhaustion notice on 3rd F3")
	}

	// Simulate history change -> resets queue so next F3 starts from newest again.
	if onChangedFn == nil {
		t.Fatal("expected PureShot to subscribe to history changes")
	}
	onChangedFn()
	p.PinClipboardSync()
	recs = p.PinnedRecords()
	if len(recs) != 3 || recs[2].Text != "newest item" {
		t.Fatalf("expected reset pin sequence after history change: %+v", recs)
	}
}

func TestPureShotTrayCheckboxesAndCapImagePin(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// 0 pins: both toggle checkboxes disabled & unchecked
	items := p.TrayItems()
	if len(items) != 7 {
		t.Fatalf("expected 7 tray items, got %d", len(items))
	}
	if items[2].ID != "pureshot.scroll" {
		t.Fatalf("unexpected scroll tray item: %+v", items[2])
	}
	if items[3].ID != "pureshot.ocr" || items[3].Command != core.CmdCaptureOCR {
		t.Fatalf("unexpected ocr tray item: %+v", items[3])
	}
	if items[5].Label != "显示贴图" || !items[5].Disabled || items[5].Checked {
		t.Fatalf("unexpected show_pins with 0 pins: %+v", items[5])
	}
	if items[6].Label != "贴图鼠标穿透" || !items[6].Disabled || items[6].Checked {
		t.Fatalf("unexpected passthrough_pins with 0 pins: %+v", items[6])
	}

	// Pin text & image via Bus
	if err := purekit.CallImagePinText(context.Background(), h.bus, "pin via bus", 0); err != nil {
		t.Fatalf("CallImagePinText: %v", err)
	}
	if err := purekit.CallImagePinImage(context.Background(), h.bus, image.NewRGBA(image.Rect(0, 0, 20, 12)), 1); err != nil {
		t.Fatalf("CallImagePinImage: %v", err)
	}

	items = p.TrayItems()
	if items[5].Label != "显示贴图 (2)" || items[5].Disabled || !items[5].Checked {
		t.Fatalf("unexpected show_pins with 2 pins: %+v", items[5])
	}
	if items[6].Disabled || items[6].Checked {
		t.Fatalf("unexpected passthrough_pins with 2 interactive pins: %+v", items[6])
	}

	p.SetPinsPassthrough(true)
	items = p.TrayItems()
	if !items[6].Checked {
		t.Fatalf("expected passthrough checkbox checked: %+v", items[6])
	}

	p.TogglePins()
	items = p.TrayItems()
	if items[5].Checked {
		t.Fatalf("expected show_pins unchecked after TogglePins: %+v", items[5])
	}
}

func TestPureShotSettingsTabPersistence(t *testing.T) {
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
	}, 720, 2400)
	st.Frame()
	if !st.HasText("默认操作与文件保存") || !st.HasText("滚动长截图") || !st.HasText("文字识别 (OCR)") || !st.HasText("悬浮贴图设置") {
		t.Fatalf("PureShot settings tab missing cards: %v", st.Texts())
	}
	if err := st.Click("保存到文件"); err != nil {
		t.Fatalf("click default action segment: %v", err)
	}
	if err := st.Click("直接复制文本"); err != nil {
		t.Fatalf("click ocr action segment: %v", err)
	}
	st.Frame()
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after changing default action")
	}
	if err := sv.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded := config.LoadPureShot(h.Config(PluginID))
	if loaded.Capture.DefaultAction != config.CaptureActionSave || loaded.OCR.AfterRecognize != config.OCRActionCopy {
		t.Fatalf("DefaultAction=%q OCR.AfterRecognize=%q", loaded.Capture.DefaultAction, loaded.OCR.AfterRecognize)
	}
	sv.ResetDefaults()
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after ResetDefaults")
	}
}

func TestPureShotCrossMonitorSelectionAndHUDClamping(t *testing.T) {
	restoreRDP := platform.SetRemoteSessionForTest(func() bool { return false })
	defer restoreRDP()

	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = p.Stop() }()

	mLeft := platform.Monitor{Bounds: core.RectI{X: -1920, Y: 0, W: 1920, H: 1080}, Scale: 1}
	mRight := platform.Monitor{Bounds: core.RectI{X: 0, Y: 0, W: 2560, H: 1440}, Scale: 1, Primary: true}
	virtual := core.RectI{X: -1920, Y: 0, W: 4480, H: 1440}

	frame := image.NewRGBA(image.Rect(0, 0, virtual.W, virtual.H))
	blue := color.RGBA{R: 10, G: 80, B: 220, A: 255}
	green := color.RGBA{R: 20, G: 190, B: 90, A: 255}
	for y := 0; y < virtual.H; y++ {
		for x := 0; x < virtual.W; x++ {
			if x < mLeft.Bounds.W {
				frame.SetRGBA(x, y, blue)
			} else {
				frame.SetRGBA(x, y, green)
			}
		}
	}

	sess := &captureSession{
		plugin:     p,
		frame:      frame,
		monitor:    platform.Monitor{Bounds: virtual, Scale: 1},
		monitors:   []platform.Monitor{mLeft, mRight},
		tool:       annotate.ToolRect,
		color:      core.DefaultStrokeColor,
		thickness:  4,
		contentW:   float64(virtual.W),
		contentH:   float64(virtual.H),
		shotBitmap: ui.NewBitmap(frame),
		magnifier:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 120, 120))),
	}

	// 1. Magnifier must read left monitor blue color at negative physical coordinates.
	sess.updateMagnifier(core.Point{X: -500, Y: 300})
	if sess.magnifierColor != blue {
		t.Fatalf("magnifierColor at (-500,300) = %+v, want %+v", sess.magnifierColor, blue)
	}

	// 2. Monitor bezel snapX near X=0 must snap to X=0.
	if got := sess.snapX(3); got != 0 {
		t.Fatalf("snapX(3) = %.1f, want 0", got)
	}

	// 3. Cross-monitor drag selection from X=-400 to X=600 must succeed and bake accurately.
	sess.pressRaw = core.Point{X: -400, Y: 200}
	sess.dragStart = core.Point{X: -400, Y: 200}
	sess.dragCurrent = core.Point{X: 600, Y: 900}
	sess.finalizeSelection(core.Point{X: 600, Y: 900})
	wantSel := core.RectI{X: -400, Y: 200, W: 1000, H: 700}
	if sess.selection != wantSel {
		t.Fatalf("cross-monitor selection = %+v, want %+v", sess.selection, wantSel)
	}
	sess.finish("copy")
	cur, err := h.clip.Read()
	if err != nil || cur == nil || len(cur.ImagePNG) == 0 {
		t.Fatalf("expected baked cross-monitor PNG in clipboard, err=%v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(cur.ImagePNG))
	if err != nil {
		t.Fatalf("decode cross-monitor PNG: %v", err)
	}
	if decoded.Bounds().Dx() != 1000 || decoded.Bounds().Dy() != 700 {
		t.Fatalf("decoded size = %v, want 1000x700", decoded.Bounds())
	}
	if got := color.RGBAModel.Convert(decoded.At(100, 100)).(color.RGBA); got != blue {
		t.Fatalf("left side pixel = %+v, want %+v", got, blue)
	}
	if got := color.RGBAModel.Convert(decoded.At(600, 100)).(color.RGBA); got != green {
		t.Fatalf("right side pixel = %+v, want %+v", got, green)
	}

	// 4. Toolbar near bottom of shorter left monitor (H=1080) must clamp above 1080 and stay inside [0..1920].
	sess.selection = core.RectI{X: -1200, Y: 900, W: 800, H: 160}
	left, top := sess.toolbarPosition(500, 92)
	if left < 0 || left+500 > float32(mLeft.Bounds.W) {
		t.Fatalf("toolbar left=%.1f out of left monitor [0..%d]", left, mLeft.Bounds.W)
	}
	if top < 12 || top+92 > float32(mLeft.Bounds.H-12) {
		t.Fatalf("toolbar top=%.1f escaped shorter left monitor dead-zone (H=%d)", top, mLeft.Bounds.H)
	}
}

func TestHeadlessScrollingCapturePipeline(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// Verify pureshot.scroll feature, tray item, hotkey spec, and CLI command registration.
	foundFeature, foundTray, foundHotkey, foundCLI := false, false, false, false
	for _, f := range p.Features() {
		if f.ID == "pureshot.scroll" && f.Command == core.CmdCaptureScroll {
			foundFeature = true
		}
	}
	for _, ti := range p.TrayItems() {
		if ti.ID == "pureshot.scroll" && ti.Command == core.CmdCaptureScroll {
			foundTray = true
		}
	}
	for _, hk := range p.Hotkeys() {
		if hk.ID == "pureshot.scroll" && hk.Command == core.CmdCaptureScroll {
			foundHotkey = true
		}
	}
	for _, cmd := range p.CLICommands() {
		if cmd.Command == core.CmdCaptureScroll {
			foundCLI = true
		}
	}
	if !foundFeature || !foundTray || !foundHotkey || !foundCLI {
		t.Fatalf("scroll wiring incomplete: feature=%v tray=%v hotkey=%v cli=%v", foundFeature, foundTray, foundHotkey, foundCLI)
	}

	// Headless scroll session ingestion and copy-to-clipboard completion.
	rect := core.RectI{X: 0, Y: 0, W: 320, H: 400}
	p.StartScrollCaptureForRect(rect)
	if p.scrollSess == nil || !p.HasOpenWindows() {
		t.Fatal("expected headless scrollSess to be active")
	}

	makeSlice := func(offset int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 320, 400))
		for y := 0; y < 400; y++ {
			row := offset + y
			band := row / 24
			for x := 0; x < 320; x++ {
				r := uint8(240)
				g := uint8(242)
				b := uint8(248)
				if band%2 == 1 {
					r, g, b = 228, 232, 240
				}
				if x >= 20 && x < 60+((band*43)%210) && row%24 >= 5 && row%24 <= 18 {
					r = uint8(40 + (band*31)%160)
					g = uint8(90 + (band*47)%140)
					b = uint8(160 + (band*23)%80)
				}
				img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
			}
		}
		return img
	}

	p.scrollSess.ingestFrame(makeSlice(0))
	p.scrollSess.ingestFrame(makeSlice(140))
	p.scrollSess.ingestFrame(makeSlice(280))
	if h := p.scrollSess.totalH; h != 680 {
		t.Fatalf("stitched scroll height = %d, want 680", h)
	}

	p.scrollSess.finish("copy")
	cur, err := h.clip.Read()
	if err != nil || cur == nil || len(cur.ImagePNG) == 0 {
		t.Fatalf("expected stitched PNG in clipboard, err=%v", err)
	}
	dec, err := png.Decode(bytes.NewReader(cur.ImagePNG))
	if err != nil {
		t.Fatalf("decode stitched PNG: %v", err)
	}
	if dec.Bounds().Dx() != 320 || dec.Bounds().Dy() != 680 {
		t.Fatalf("decoded stitched PNG bounds = %v, want 320x680", dec.Bounds())
	}
}

func TestScrollSessionConcurrentIngestAndFinishNoRace(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	rect := core.RectI{X: 0, Y: 0, W: 280, H: 360}
	p.StartScrollCaptureForRect(rect)
	sess := p.scrollSess
	if sess == nil {
		t.Fatal("expected headless scrollSess")
	}

	makeSlice := func(offset int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 280, 360))
		for y := 0; y < 360; y++ {
			row := offset + y
			band := row / 20
			for x := 0; x < 280; x++ {
				r, g, b := uint8(244), uint8(246), uint8(250)
				if x >= 24 && x < 80+((band*37)%160) && row%20 >= 4 && row%20 <= 14 {
					r, g, b = uint8(30+(band*41)%150), uint8(70+(band*29)%150), uint8(140+(band*53)%90)
				}
				img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
			}
		}
		return img
	}

	sess.ingestFrame(makeSlice(0))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= 12; i++ {
			sess.ingestFrame(makeSlice(i * 40))
			time.Sleep(time.Millisecond)
		}
	}()
	time.Sleep(4 * time.Millisecond)
	sess.finish("copy")
	wg.Wait()

	cur, err := h.clip.Read()
	if err != nil || cur == nil || len(cur.ImagePNG) == 0 {
		t.Fatalf("expected valid PNG in clipboard after concurrent finish, err=%v", err)
	}
	dec, err := png.Decode(bytes.NewReader(cur.ImagePNG))
	if err != nil {
		t.Fatalf("decode concurrent scroll PNG: %v", err)
	}
	if dec.Bounds().Dx() != rect.W || dec.Bounds().Dy() < rect.H {
		t.Fatalf("unexpected concurrent scroll PNG dimensions: %v", dec.Bounds())
	}
}

func TestPureShotOverlayDelegatesRecordViaBus(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	for _, f := range p.Features() {
		if f.Command == core.CmdRecordRegion || f.Command == core.CmdRecordScreen || f.Command == core.CmdRecordGame || f.Command == core.CmdRecordWindow {
			t.Fatalf("PureShot must not own recording feature %q", f.ID)
		}
	}
	if p.canScreenRecord() {
		t.Fatal("expected canScreenRecord()=false before CapScreenRecord is registered")
	}

	// Tiny selection without capability does nothing.
	tinySess := &captureSession{
		plugin:    p,
		selection: core.RectI{X: 10, Y: 20, W: 32, H: 32},
	}
	tinySess.startRecordFromSelection()

	var gotReq purekit.ScreenRecordRequest
	called := 0
	if err := h.bus.Register(purekit.CapScreenRecord, func(_ context.Context, payload any) (any, error) {
		called++
		req, ok := payload.(purekit.ScreenRecordRequest)
		if !ok {
			return nil, fmt.Errorf("unexpected payload type %T", payload)
		}
		gotReq = req
		return struct{}{}, nil
	}); err != nil {
		t.Fatalf("Register CapScreenRecord: %v", err)
	}
	if !p.canScreenRecord() {
		t.Fatal("expected canScreenRecord()=true after CapScreenRecord is registered")
	}

	// Under 64x64 shows status and refuses dispatch.
	smallSess := &captureSession{
		plugin:    p,
		selection: core.RectI{X: 10, Y: 20, W: 48, H: 48},
	}
	smallSess.startRecordFromSelection()
	if called != 0 || smallSess.status == "" {
		t.Fatalf("expected small selection rejected without Bus call: called=%d status=%q", called, smallSess.status)
	}

	wantRect := core.RectI{X: 100, Y: 120, W: 640, H: 480}
	sess := &captureSession{
		plugin:    p,
		selection: wantRect,
	}
	sess.startRecordFromSelection()
	if called != 1 {
		t.Fatalf("expected 1 Bus call, got %d", called)
	}
	if gotReq.Action != "region_rect" || gotReq.Rect != wantRect {
		t.Fatalf("got Bus request %+v, want action=region_rect rect=%+v", gotReq, wantRect)
	}
}

func TestCaptureSessionMagnifierCaching(t *testing.T) {
	restoreRDP := platform.SetRemoteSessionForTest(func() bool { return false })
	defer restoreRDP()

	p := NewPlugin()
	cfg := config.DefaultPureShotConfig()
	cfg.Capture.ShowMagnifier = true
	_ = p.ApplyConfig(cfg)

	frame := image.NewRGBA(image.Rect(0, 0, 64, 64))
	frame.SetRGBA(10, 12, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	magBuf := image.NewRGBA(image.Rect(0, 0, 120, 120))
	s := &captureSession{
		plugin:       p,
		frame:        frame,
		monitor:      platform.Monitor{Bounds: core.RectI{W: 64, H: 64}},
		magnifier:    ui.NewBitmap(magBuf),
		magnifierBuf: magBuf,
		magnifierPX:  math.MinInt,
		magnifierPY:  math.MinInt,
	}

	s.updateMagnifier(core.Point{X: 10.2, Y: 12.1})
	if s.magnifierPX != 10 || s.magnifierPY != 12 {
		t.Fatalf("cached pos = (%d,%d), want (10,12)", s.magnifierPX, s.magnifierPY)
	}
	if s.magnifierColor != (color.RGBA{R: 200, G: 100, B: 50, A: 255}) {
		t.Fatalf("magnifierColor = %+v", s.magnifierColor)
	}

	// Same rounded pixel should short-circuit without overwriting magnifierColor.
	frame.SetRGBA(10, 12, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	s.updateMagnifier(core.Point{X: 10.4, Y: 11.8})
	if s.magnifierColor != (color.RGBA{R: 200, G: 100, B: 50, A: 255}) {
		t.Fatalf("expected same-pixel update to short-circuit, got %+v", s.magnifierColor)
	}

	s.mode = modeAnnotate
	if s.magnifierVisible() {
		t.Fatal("magnifier should be hidden during modeAnnotate")
	}
	s.resetSelection()
	if s.magnifierPX != math.MinInt || s.magnifierPY != math.MinInt {
		t.Fatalf("resetSelection should invalidate magnifier cache")
	}
}

func TestShotMatcherDoesNotDecodeOnMatch(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// Even with dummy invalid bytes, Match should inspect only extension + os.Stat without decoding.
	dummyPNG := filepath.Join(t.TempDir(), "large-photo.png")
	if err := os.WriteFile(dummyPNG, []byte("not-decoded-during-match"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := shotMatcher{plugin: p}
	res := m.Match(purekit.MatchContext{SelectedFiles: []string{dummyPNG}})
	if len(res) != 1 || res[0].FeatureID != "pureshot.pin_file" {
		t.Fatalf("expected pureshot.pin_file match without decoding, got %+v", res)
	}
	// Non-image file should not match.
	txt := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(txt, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if resTxt := m.Match(purekit.MatchContext{SelectedFiles: []string{txt}}); len(resTxt) != 0 {
		t.Fatalf("expected no match for .txt, got %+v", resTxt)
	}
}

func TestCaptureSessionMagnifierHiddenAfterSelectionAndDirectLoop(t *testing.T) {
	restoreRDP := platform.SetRemoteSessionForTest(func() bool { return false })
	defer restoreRDP()

	p := NewPlugin()
	cfg := config.DefaultPureShotConfig()
	cfg.Capture.ShowMagnifier = true
	_ = p.ApplyConfig(cfg)

	frame := image.NewRGBA(image.Rect(0, 0, 64, 64))
	frame.SetRGBA(0, 0, color.RGBA{R: 11, G: 22, B: 33, A: 255})
	frame.SetRGBA(20, 22, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	frame.SetRGBA(21, 22, color.RGBA{R: 200, G: 210, B: 220, A: 255})
	magBuf := image.NewRGBA(image.Rect(0, 0, 120, 120))
	s := &captureSession{
		plugin:       p,
		frame:        frame,
		monitor:      platform.Monitor{Bounds: core.RectI{W: 64, H: 64}},
		magnifier:    ui.NewBitmap(magBuf),
		magnifierBuf: magBuf,
		magnifierPX:  math.MinInt,
		magnifierPY:  math.MinInt,
	}

	if !s.magnifierVisible() {
		t.Fatal("magnifier should be visible while hovering with no selection")
	}
	// Center cell for dx,dy=59: 59*31/120 = 15 => sx=cx, sy=cy.
	s.updateMagnifier(core.Point{X: 20, Y: 22})
	if got := magBuf.RGBAAt(59, 59); got != (color.RGBA{R: 12, G: 34, B: 56, A: 255}) {
		t.Fatalf("center magnifier pixel = %+v, want {12 34 56 255}", got)
	}
	// Next source pixel to the right: sx=cx+1 when dx*31/120 == 16 (dx=62 -> 62*31/120=16).
	if got := magBuf.RGBAAt(62, 59); got != (color.RGBA{R: 200, G: 210, B: 220, A: 255}) {
		t.Fatalf("right neighbor magnifier pixel = %+v, want {200 210 220 255}", got)
	}

	// Edge clamping at (0,0): out-of-bounds pixels clear to zero while center hits (0,0).
	s.updateMagnifier(core.Point{X: 0, Y: 0})
	if got := magBuf.RGBAAt(0, 0); got != (color.RGBA{}) {
		t.Fatalf("out-of-bounds edge magnifier pixel = %+v, want zero", got)
	}
	if got := magBuf.RGBAAt(59, 59); got != (color.RGBA{R: 11, G: 22, B: 33, A: 255}) {
		t.Fatalf("edge-centered magnifier pixel = %+v, want {11 22 33 255}", got)
	}

	// Once selection is finished (modeNone + hasSelection), magnifier hides to skip tracking work.
	s.selection = core.RectI{X: 10, Y: 10, W: 40, H: 30}
	s.mode = modeNone
	if s.magnifierVisible() {
		t.Fatal("magnifier should be hidden when selection already exists in modeNone")
	}
	s.mode = modeResize
	if !s.magnifierVisible() {
		t.Fatal("magnifier should reappear during modeResize")
	}
}

func TestCaptureSessionRemoteDesktopOptimizations(t *testing.T) {
	restoreRDP := platform.SetRemoteSessionForTest(func() bool { return true })
	defer restoreRDP()

	p := NewPlugin()
	cfg := config.DefaultPureShotConfig()
	cfg.Capture.ShowMagnifier = true
	cfg.Capture.SnapToWindows = true
	_ = p.ApplyConfig(cfg)

	frame := image.NewRGBA(image.Rect(0, 0, 320, 200))
	frame.SetRGBA(30, 40, color.RGBA{R: 12, G: 180, B: 90, A: 255})
	winA := core.RectI{X: 10, Y: 10, W: 120, H: 120}
	winB := core.RectI{X: 160, Y: 10, W: 120, H: 120}
	s := &captureSession{
		plugin:      p,
		frame:       frame,
		monitor:     platform.Monitor{Bounds: core.RectI{W: 320, H: 200}, Scale: 1},
		contentW:    320,
		contentH:    200,
		shotBitmap:  ui.NewBitmap(frame),
		magnifierPX: math.MinInt,
		magnifierPY: math.MinInt,
		windows:     []core.RectI{winA, winB},
		cursor:      core.Point{X: 30, Y: 40},
	}
	s.hoveredWindow = s.hitWindow(s.cursor)

	// 1. Live magnifier is suppressed in RDP until explicit color picker (I) is enabled.
	if s.magnifierVisible() {
		t.Fatal("automatic magnifier should be suppressed in RDP mode")
	}
	s.toggleColorPicker()
	if !s.magnifierVisible() {
		t.Fatal("explicit color picker should show magnifier even in RDP mode")
	}
	if s.magnifier == nil {
		t.Fatal("toggleColorPicker should lazily allocate magnifier bitmap")
	}
	if s.magnifierColor != (color.RGBA{R: 12, G: 180, B: 90, A: 255}) {
		t.Fatalf("magnifierColor = %+v, want {12 180 90 255}", s.magnifierColor)
	}
	s.toggleColorPicker()
	if s.magnifierVisible() {
		t.Fatal("magnifier should hide again when color picker is turned off in RDP")
	}

	// 2. Hover moves within the same window trigger zero repaints in RDP.
	if s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 35, Y: 45}) {
		t.Fatal("hover move within same window in RDP should not request repaint")
	}
	// Moving into a different window triggers a repaint.
	if !s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 180, Y: 45}) {
		t.Fatal("hover move entering a new window in RDP should request repaint")
	}

	// 3. Dragging coalesces high-frequency moves while keeping selection state up to date.
	if !s.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 20, Y: 20}) {
		t.Fatal("pointer down should paint immediately")
	}
	if s.mode != modeSelect {
		t.Fatalf("mode = %v, want modeSelect", s.mode)
	}
	// Immediate move within rdpMoveFrameInterval is coalesced (returns false) yet updates dragCurrent.
	if s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 110, Y: 90}) {
		t.Fatal("immediate drag move inside rdpMoveFrameInterval should coalesce")
	}
	if s.dragCurrent.X != 110 || s.dragCurrent.Y != 90 {
		t.Fatalf("dragCurrent = %+v, want (110,90)", s.dragCurrent)
	}
	// After interval elapses, next move paints immediately.
	s.remoteMoveMu.Lock()
	s.remoteLastPaintAt = time.Now().Add(-2 * rdpMoveFrameInterval)
	s.remoteMoveMu.Unlock()
	if !s.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 140, Y: 110}) {
		t.Fatal("drag move after rdpMoveFrameInterval should paint")
	}
	if !s.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, X: 140, Y: 110}) {
		t.Fatal("pointer up should finalize and paint immediately")
	}
	if !s.hasSelection() {
		t.Fatal("expected finalized selection after pointer up")
	}

	// 4. Verify RDP reduced-effect rendering across Dark/Light & vibrancy modes.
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

func TestCaptureSessionEnsureDimmedBitmapAndReducedRender(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	const w, hPx = 800, 600
	frame := image.NewRGBA(image.Rect(0, 0, w, hPx))
	for i := 0; i < len(frame.Pix); i += 4 {
		frame.Pix[i] = 200
		frame.Pix[i+1] = 210
		frame.Pix[i+2] = 220
		frame.Pix[i+3] = 255
	}
	magBuf := image.NewRGBA(image.Rect(0, 0, 120, 120))
	sess := &captureSession{
		plugin:        p,
		frame:         frame,
		monitor:       platform.Monitor{Bounds: core.RectI{W: w, H: hPx}},
		contentW:      w,
		contentH:      hPx,
		hoveredWindow: core.RectI{X: 100, Y: 100, W: 220, H: 160},
		cursor:        core.Point{X: 210, Y: 180},
		tool:          annotate.ToolRect,
		color:         core.DefaultStrokeColor,
		thickness:     4,
		shotBitmap:    ui.NewBitmap(frame),
		magnifier:     ui.NewBitmap(magBuf),
		magnifierBuf:  magBuf,
		magnifierPX:   math.MinInt,
		magnifierPY:   math.MinInt,
	}
	sess.magnifier.Pixelated()

	// Parallel threshold path: verify caching & dimensions.
	dim1 := sess.ensureDimmedBitmap()
	dim2 := sess.ensureDimmedBitmap()
	if dim1 == nil || dim1 != dim2 {
		t.Fatalf("expected cached non-nil dimmedBitmap, got %v / %v", dim1, dim2)
	}
	if dw, dh := dim1.Size(); dw != w || dh != hPx {
		t.Fatalf("dimmedBitmap size = (%d,%d), want (%d,%d)", dw, dh, w, hPx)
	}

	// Render idle hover mode (reticle + cutout + magnifier).
	tt := ui.NewTester(sess.view, w, hPx)
	tt.SetVibrancy(false)
	tt.SetDark(true)
	tt.Frame()
	hoverImg := tt.Image()
	if hoverImg == nil || hoverImg.Bounds().Dx() != w {
		t.Fatalf("invalid hover render image: %v", hoverImg)
	}
	insideHover := hoverImg.RGBAAt(150, 140)
	outsideHover := hoverImg.RGBAAt(20, 20)
	if insideHover.R <= 160 || outsideHover.R >= 120 {
		t.Fatalf("hover cutout contrast failed: inside=%+v outside=%+v", insideHover, outsideHover)
	}

	// Select region -> magnifier hides, bright cutout & toolbar render cleanly.
	sess.selection = core.RectI{X: 140, Y: 110, W: 440, H: 260}
	sess.mode = modeNone
	if sess.magnifierVisible() {
		t.Fatal("expected magnifier hidden once selection is complete")
	}
	tt.SetDark(false)
	tt.Frame()
	selImg := tt.Image()
	insideSel := selImg.RGBAAt(260, 200)
	outsideSel := selImg.RGBAAt(20, 20)
	if insideSel.R <= 160 || outsideSel.R >= 120 {
		t.Fatalf("selection cutout contrast failed: inside=%+v outside=%+v", insideSel, outsideSel)
	}
	if !tt.HasText(i18n.S("完成", "Done")) {
		t.Fatalf("expected capture toolbar Done button rendered")
	}

	// Also exercise >=1M pixel parallel blend path on ensureDimmedBitmap.
	bigFrame := image.NewRGBA(image.Rect(0, 0, 1280, 900))
	for i := 0; i < len(bigFrame.Pix); i += 4 {
		bigFrame.Pix[i], bigFrame.Pix[i+1], bigFrame.Pix[i+2], bigFrame.Pix[i+3] = 200, 210, 220, 255
	}
	bigSess := &captureSession{frame: bigFrame}
	if bigDim := bigSess.ensureDimmedBitmap(); bigDim == nil {
		t.Fatal("expected large parallel ensureDimmedBitmap to succeed")
	}
}

func TestScrollSessionCloseReleasesBuffersSafely(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	rect := core.RectI{X: 0, Y: 0, W: 160, H: 200}
	p.StartScrollCaptureForRect(rect)
	sess := p.scrollSess
	if sess == nil {
		t.Fatal("expected active headless scrollSess")
	}

	frame := image.NewRGBA(image.Rect(0, 0, rect.W, rect.H))
	sess.ingestFrame(frame)
	if sess.stitcher == nil || sess.thumbBitmap == nil {
		t.Fatalf("expected non-nil stitcher and thumbBitmap before close")
	}

	sess.closeWindow()
	if p.HasOpenWindows() {
		t.Fatal("expected HasOpenWindows()=false after scroll closeWindow")
	}
	if sess.stitcher != nil || sess.pendingThumb != nil || sess.thumbBitmap != nil {
		t.Fatalf("expected scrollSession buffers released on close: stitcher=%v pending=%v thumb=%v",
			sess.stitcher, sess.pendingThumb, sess.thumbBitmap)
	}

	// Late ingest / finish calls after closeWindow must be safe no-ops without panicking.
	res := sess.ingestFrameWithResult(frame)
	if res.TotalHeight != 0 || res.DeltaY != 0 {
		t.Fatalf("expected zero StepResult after closeWindow, got %+v", res)
	}
	sess.finish("copy")
}

type fakeOCRBackend struct {
	id        string
	label     string
	available bool
	lines     []ocr.Line
	err       error
}

func (f *fakeOCRBackend) ID() string      { return f.id }
func (f *fakeOCRBackend) Label() string   { return f.label }
func (f *fakeOCRBackend) Available() bool { return f.available }
func (f *fakeOCRBackend) Recognize(_ context.Context, _ *image.RGBA, _ ocr.Options) (*ocr.Result, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &ocr.Result{
		EngineID:    f.id,
		EngineLabel: f.label,
		Language:    "zh-Hans-CN",
		Lines:       f.lines,
		ElapsedMs:   12,
	}, nil
}

func TestHeadlessOCRWiringBusAndActions(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// 1. Verify pureshot.ocr Feature, TrayItem, HotkeySpec, CLI Command wiring.
	foundFeature, foundTray, foundHotkey, foundCLI := false, false, false, false
	for _, f := range p.Features() {
		if f.ID == "pureshot.ocr" && f.Command == core.CmdCaptureOCR {
			foundFeature = true
		}
	}
	for _, ti := range p.TrayItems() {
		if ti.ID == "pureshot.ocr" && ti.Command == core.CmdCaptureOCR {
			foundTray = true
		}
	}
	for _, hk := range p.Hotkeys() {
		if hk.ID == "pureshot.ocr" && hk.Command == core.CmdCaptureOCR {
			foundHotkey = true
		}
	}
	for _, cmd := range p.CLICommands() {
		if cmd.Command == core.CmdCaptureOCR {
			foundCLI = true
		}
	}
	if !foundFeature || !foundTray || !foundHotkey || !foundCLI {
		t.Fatalf("ocr wiring incomplete: feature=%v tray=%v hotkey=%v cli=%v", foundFeature, foundTray, foundHotkey, foundCLI)
	}

	winStub := &fakeOCRBackend{
		id:        ocr.EngineWindows,
		label:     "Windows OCR",
		available: true,
		lines: []ocr.Line{
			{Text: "First Line", Box: ocr.Box{X: 10, Y: 10, W: 90, H: 18}},
			{Text: "Second Line", Box: ocr.Box{X: 10, Y: 34, W: 96, H: 18}},
		},
	}
	enhStub := &fakeOCRBackend{
		id:        ocr.EngineEnhanced,
		label:     ocr.NativeModelName,
		available: false,
	}
	p.ocrSvc = ocr.NewServiceWithBackends(t.TempDir(), winStub, enhStub)

	img := image.NewRGBA(image.Rect(0, 0, 120, 64))

	// 2. CapImageOCR Bus recognize call.
	busRes, err := purekit.CallImageOCRRecognize(context.Background(), h.bus, img, config.OCREngineAuto)
	if err != nil {
		t.Fatalf("CallImageOCRRecognize: %v", err)
	}
	if busRes.EngineID != ocr.EngineWindows || busRes.Text != "First Line\nSecond Line" || len(busRes.Lines) != 2 {
		t.Fatalf("unexpected CallImageOCRRecognize result: %+v", busRes)
	}

	// 3. StartOCRForImage in window mode opens headless ocrWin and sets recognized text.
	p.StartOCRForImage(img)
	if p.ocrWin == nil || !p.HasOpenWindows() {
		t.Fatal("expected active headless ocrWin")
	}
	if p.ocrWin.text != "First Line\nSecond Line" {
		t.Fatalf("ocrWin.text = %q", p.ocrWin.text)
	}
	p.ocrWin.toggleMergeLines()
	if p.ocrWin.text != "First Line Second Line" {
		t.Fatalf("ocrWin merged text = %q", p.ocrWin.text)
	}
	p.ocrWin.closeWindow()
	if p.HasOpenWindows() {
		t.Fatal("expected HasOpenWindows()=false after ocrWin closeWindow")
	}

	// 4. StartOCRForImage in copy mode copies directly to clipboard.
	cfg := p.Config()
	cfg.OCR.AfterRecognize = config.OCRActionCopy
	cfg.OCR.MergeLines = false
	if err := p.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}
	p.StartOCRForImage(img)
	copied, err := h.io.Read()
	if err != nil || copied == nil || copied.Text != "First Line\nSecond Line" {
		t.Fatalf("clipboard copy mode got %+v, err=%v", copied, err)
	}
}

func TestPinHUDOCRButtonAndTextPinExclusion(t *testing.T) {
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

	winStub := &fakeOCRBackend{
		id:        ocr.EngineWindows,
		label:     "Windows OCR",
		available: true,
		lines: []ocr.Line{
			{Text: "Pinned OCR Line", Box: ocr.Box{X: 8, Y: 8, W: 140, H: 20}},
		},
	}
	enhStub := &fakeOCRBackend{
		id:        ocr.EngineEnhanced,
		label:     ocr.NativeModelName,
		available: false,
	}
	p.ocrSvc = ocr.NewServiceWithBackends(t.TempDir(), winStub, enhStub)

	img := image.NewRGBA(image.Rect(0, 0, 200, 120))
	imgPin := &pinWindow{
		plugin:      p,
		img:         img,
		natW:        200,
		natH:        120,
		width:       200,
		height:      120,
		scale:       1,
		opacity:     1.0,
		alwaysOnTop: true,
	}
	if !imgPin.canOCR() {
		t.Fatal("expected canOCR()=true for image pin")
	}
	wantImageDelta := pinHUDOCRWidthDelta + pinHUDQRWidthDelta + pinHUDEyedropperWidthDelta
	if w, hPx := imgPin.hudSize(); w != pinHUDStandardWidth+wantImageDelta || hPx != pinHUDHeight {
		t.Fatalf("unexpected opaque image pin hudSize: (%d, %d)", w, hPx)
	}

	imgPin.opacity = 0.85
	hw, hh := imgPin.hudSize()
	if hw != pinHUDOpacityWidth+wantImageDelta || hh != pinHUDHeight {
		t.Fatalf("unexpected translucent image pin hudSize: (%d, %d)", hw, hh)
	}

	// EN HUD renders Extract Text within bounds and triggers OCR window.
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)
	tt := ui.NewTester(imgPin.hudView, hw, hh)
	tt.SetDark(true)
	tt.Frame()
	for _, label := range []string{"Extract Text", "Scan QR Code", "Color Picker"} {
		btnRect, found := tt.Find(label)
		if !found {
			t.Fatalf("expected %q button in image pin HUD, texts=%v", label, tt.Texts())
		}
		if btnRect.X < 0 || btnRect.X+btnRect.W > float32(hw) {
			t.Fatalf("%q button out of HUD bounds [0, %d]: %+v", label, hw, btnRect)
		}
	}
	if err := tt.Click("Extract Text"); err != nil {
		t.Fatalf("failed to click Extract Text in image pin HUD: %v", err)
	}
	tt.Frame()
	if p.ocrWin == nil || p.ocrWin.text != "Pinned OCR Line" {
		t.Fatalf("expected OCR window with recognized text, got ocrWin=%+v", p.ocrWin)
	}
	p.ocrWin.closeWindow()

	// Copy-after-OCR preference also applies when invoked from the pin HUD button.
	cfg := p.Config()
	cfg.OCR.AfterRecognize = config.OCRActionCopy
	if err := p.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Extract Text"); err != nil {
		t.Fatalf("failed to click Extract Text in copy mode: %v", err)
	}
	tt.Frame()
	copied, err := h.io.Read()
	if err != nil || copied == nil || copied.Text != "Pinned OCR Line" {
		t.Fatalf("expected clipboard text from pin HUD OCR click, got %+v, err=%v", copied, err)
	}

	// ZH HUD renders localized label.
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)
	tt.Frame()
	if _, ok := tt.Find("提取文字"); !ok {
		t.Fatalf("expected 提取文字 button in ZH image pin HUD, texts=%v", tt.Texts())
	}

	// Text pins must exclude OCR button and preserve standard HUD width.
	textPin := &pinWindow{
		plugin:      p,
		text:        "hello",
		baseW:       180,
		baseH:       64,
		zoom:        1.0,
		width:       180,
		height:      64,
		scale:       1,
		opacity:     1.0,
		alwaysOnTop: true,
	}
	if textPin.canOCR() {
		t.Fatal("expected canOCR()=false for text pin")
	}
	tw, th := textPin.hudSize()
	if tw != pinHUDStandardWidth || th != pinHUDHeight {
		t.Fatalf("unexpected opaque text pin hudSize: (%d, %d)", tw, th)
	}
	textPin.opacity = 0.85
	twOpacity, _ := textPin.hudSize()
	if twOpacity != pinHUDOpacityWidth {
		t.Fatalf("unexpected translucent text pin hudSize: %d", twOpacity)
	}
	ttt := ui.NewTester(textPin.hudView, twOpacity, th)
	ttt.SetDark(true)
	ttt.Frame()
	if _, ok := ttt.Find("提取文字"); ok {
		t.Fatal("did not expect 提取文字 button in ZH text pin HUD")
	}
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)
	ttt.Frame()
	if _, ok := ttt.Find("Extract Text"); ok {
		t.Fatal("did not expect Extract Text button in EN text pin HUD")
	}
}

func TestImagePinUnlimitedZoomAndViewportPan(t *testing.T) {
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

	tall := image.NewRGBA(image.Rect(0, 0, 800, 6000))
	pin := &pinWindow{
		plugin:       p,
		img:          tall,
		bitmap:       ui.NewBitmap(tall),
		zoom:         0.15,
		natW:         800,
		natH:         6000,
		width:        120,
		height:       900,
		scale:        1,
		opacity:      0.9,
		alwaysOnTop:  true,
		maxViewportW: 1200,
		maxViewportH: 900,
	}
	if pin.canPan() {
		t.Fatal("initial fitted tall pin should not require panning")
	}
	if pct := pin.zoomPercent(); pct != 15 {
		t.Fatalf("initial zoomPercent = %d, want 15", pct)
	}

	// Zoom to 100% (factor = 1 / 0.15) via zoomByAt around center: window widens to 800, height stays 900, panY centers.
	pin.zoomByAt(1.0/0.15, 60, 450)
	if pct := pin.zoomPercent(); pct != 100 {
		t.Fatalf("at 100%% zoomPercent = %d, want 100", pct)
	}
	if pin.width != 800 || pin.height != 900 {
		t.Fatalf("at 100%% window size = %dx%d, want 800x900", pin.width, pin.height)
	}
	if !pin.canPan() {
		t.Fatal("expected canPan()=true at 100%% for 800x6000 image in 800x900 viewport")
	}
	src100, dst100 := pin.imageDrawRects(ui.Rect{W: float32(pin.width), H: float32(pin.height)})
	if math.Abs(float64(dst100.W/src100.W)-float64(dst100.H/src100.H)) > 1e-3 {
		t.Fatalf("100%% draw aspect mismatch: src=%+v dst=%+v", src100, dst100)
	}

	// Zoom repeatedly past 500% and 2500% with zero upper cap using InputScroll & InputZoom.
	for range 30 {
		pin.handleInput(ui.InputEvent{Kind: ui.InputScroll, X: 400, Y: 450, DY: -120})
	}
	pin.handleInput(ui.InputEvent{Kind: ui.InputZoom, X: 600, Y: 450, Scale: 2.0})
	if pct := pin.zoomPercent(); pct < 2000 {
		t.Fatalf("expected unlimited zoom >= 2000%%, got %d%%", pct)
	}
	if pin.width != 1200 || pin.height != 900 {
		t.Fatalf("window must stay bounded to viewport 1200x900 at high zoom, got %dx%d", pin.width, pin.height)
	}
	srcHi, dstHi := pin.imageDrawRects(ui.Rect{W: float32(pin.width), H: float32(pin.height)})
	if math.Abs(float64(dstHi.W/srcHi.W)-float64(dstHi.H/srcHi.H)) > 1e-3 {
		t.Fatalf("high-zoom draw aspect mismatch: src=%+v dst=%+v", srcHi, dstHi)
	}

	// Verify dynamic HUD expansion handles wide "2500% · 90%" badge cleanly in UI tester.
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)
	hiW, hiH := pin.hudSize()
	if hiW <= pinHUDOpacityWidth+pinHUDOCRWidthDelta {
		t.Fatalf("expected expanded HUD width for high-zoom badge %q, got %d", pin.hudBadgeText(), hiW)
	}
	hudT := ui.NewTester(pin.hudView, hiW, hiH)
	hudT.SetDark(true)
	hudT.Frame()
	if rect, ok := hudT.Find("Extract Text"); !ok || rect.X+rect.W > float32(hiW) {
		t.Fatalf("Extract Text clipped at high zoom: ok=%v rect=%+v hiW=%d", ok, rect, hiW)
	}

	// Pan via left-drag, Shift+Scroll (including Windows Shift+wheel DX mapping), and keyboard shortcuts.
	_, scaledH := pin.scaledImageSize()
	maxPanY := scaledH - float64(pin.height)
	pin.panBy(0, -1e9) // reset to top
	if pin.panY != 0 {
		t.Fatalf("expected panY=0 after clamping to top, got %v", pin.panY)
	}
	if !pin.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 200, Y: 400}) || !pin.panning {
		t.Fatal("expected left-down on pannable pin to start panning")
	}
	pin.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 140, Y: 250})
	if pin.panY <= 0 || pin.panX <= 0 {
		t.Fatalf("expected positive panX/panY after dragging toward bottom-right content, got (%v, %v)", pin.panX, pin.panY)
	}
	pin.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, X: 140, Y: 250})
	if pin.panning {
		t.Fatal("expected panning=false after pointer up")
	}

	prevY := pin.panY
	pin.handleInput(ui.InputEvent{Kind: ui.InputScroll, Mods: ui.Shift, X: 200, Y: 200, DY: 100})
	if pin.panY <= prevY {
		t.Fatalf("expected Shift+Scroll DY>0 to pan down: before=%v after=%v", prevY, pin.panY)
	}

	// Render pin view in tester and exercise keyboard pan shortcuts.
	vt := ui.NewTester(pin.view, pin.width, pin.height)
	vt.SetDark(true)
	vt.Frame()
	vt.Key(0, ui.KeyEnd)
	if math.Abs(pin.panY-maxPanY) > 1 {
		t.Fatalf("KeyEnd panY = %v, want %v", pin.panY, maxPanY)
	}
	vt.Key(0, ui.KeyHome)
	if pin.panY != 0 {
		t.Fatalf("KeyHome panY = %v, want 0", pin.panY)
	}
	vt.Key(0, ui.KeyPageDown)
	if pin.panY <= 0 {
		t.Fatalf("KeyPageDown panY = %v, want > 0", pin.panY)
	}
	vt.Key(0, ui.KeyDown)
	afterDown := pin.panY
	if afterDown <= 0 {
		t.Fatalf("KeyDown panY = %v, want > 0", afterDown)
	}

	// Shift+horizontal wheel maps to vertical pan when width fits viewport (at 100% width=800 <= 1200).
	pin.actualSize()
	if pin.zoomPercent() != 100 || pin.width != 800 || pin.height != 900 || pin.panY != 0 {
		t.Fatalf("actualSize() state unexpected: zoom=%d%% size=%dx%d panY=%v", pin.zoomPercent(), pin.width, pin.height, pin.panY)
	}
	pin.handleInput(ui.InputEvent{Kind: ui.InputScroll, Mods: ui.Shift, X: 200, Y: 200, DX: 80, DY: 0})
	if pin.panY <= 0 {
		t.Fatalf("expected Shift+horizontal scroll to pan vertically when width fits, panY=%v", pin.panY)
	}

	// Fit to screen restores non-panning overview fit.
	pin.fitToScreen()
	if pin.canPan() || pin.panX != 0 || pin.panY != 0 || pin.width > 1200 || pin.height > 900 {
		t.Fatalf("fitToScreen() failed to restore non-panning fit: canPan=%v pan=(%v,%v) size=%dx%d", pin.canPan(), pin.panX, pin.panY, pin.width, pin.height)
	}
}

func TestPinZoomSmoothSymmetricSnapAndZeroDrift(t *testing.T) {
	// 1. Standard wheel notch (120) is gentle and symmetric: +10% in, exact inverse out.
	in := pinWheelZoomFactor(-120)
	out := pinWheelZoomFactor(120)
	if math.Abs(in-1.10) > 1e-6 || math.Abs(in*out-1.0) > 1e-9 {
		t.Fatalf("unexpected wheel factors: in=%.6f out=%.6f in*out=%.9f", in, out, in*out)
	}

	// 2. Magnetic snap stops cleanly at 100% when crossing or landing nearby.
	if got := snapPinZoom(1.07, 1.07*out); got != 1.0 {
		t.Fatalf("crossing 100%% down gave %v, want 1.0", got)
	}
	if got := snapPinZoom(0.93, 0.93*in); got != 1.0 {
		t.Fatalf("crossing 100%% up gave %v, want 1.0", got)
	}
	if got := snapPinZoom(1.20, 1.03); got != 1.0 {
		t.Fatalf("near 100%% gave %v, want 1.0", got)
	}
	if got := snapPinZoom(1.0, in); math.Abs(got-1.10) > 1e-6 {
		t.Fatalf("leaving 100%% must not re-snap: got %v", got)
	}

	// 3. Zooming in against the bottom-right work-area edge and back out restores exact origin (zero ratchet drift).
	wa := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080}
	ix, iy := 1500.0, 760.0
	w, h := 400, 300
	var rect mygo.Rectangle
	for range 8 {
		nw := int(math.Round(float64(w) * in))
		nh := int(math.Round(float64(h) * in))
		ix, iy, rect = computePinZoomBounds(ix, iy, w, h, nw, nh, float64(w)/2, float64(h)/2, wa)
		w, h = nw, nh
	}
	if rect.X+rect.Width > wa.X+wa.Width || rect.Y+rect.Height > wa.Y+wa.Height {
		t.Fatalf("zoomed rect escaped work area: %+v", rect)
	}
	for range 8 {
		nw := int(math.Round(float64(w) * out))
		nh := int(math.Round(float64(h) * out))
		ix, iy, rect = computePinZoomBounds(ix, iy, w, h, nw, nh, float64(w)/2, float64(h)/2, wa)
		w, h = nw, nh
	}
	if math.Abs(ix-1500.0) > 2 || math.Abs(iy-760.0) > 2 {
		t.Fatalf("pin position drifted after zoom in/out: got ideal=(%.2f, %.2f) rect=%+v, want ~(1500, 760)", ix, iy, rect)
	}
}

func TestPinSmoothZoomAnimationSettling(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	pin := &pinWindow{
		plugin:       p,
		img:          img,
		bitmap:       ui.NewBitmap(img),
		zoom:         1.0,
		targetZoom:   1.0,
		displayZoom:  1.0,
		natW:         800,
		natH:         600,
		width:        400,
		height:       300,
		scale:        1,
		opacity:      1.0,
		alwaysOnTop:  true,
		maxViewportW: 400,
		maxViewportH: 300,
	}

	tt := ui.NewTester(pin.view, 400, 300)
	tt.SetVibrancy(true)
	tt.SetDark(true)
	tt.Frame()

	// Trigger zoom with an off-center cursor coordinate (260, 180) and verify
	// it stays strictly center-anchored (matching Microsoft Photos & PureImage).
	pin.zoomByAt(2.0, 260, 180)
	if math.Abs(pin.targetZoom-2.0) > 1e-6 {
		t.Fatalf("targetZoom = %v, want 2.0", pin.targetZoom)
	}
	if math.Abs(pin.zoomAnchorX-200) > 1e-6 || math.Abs(pin.zoomAnchorY-150) > 1e-6 {
		t.Fatalf("expected center anchor (200,150), got (%.2f,%.2f)", pin.zoomAnchorX, pin.zoomAnchorY)
	}
	// At zoom=2.0 on 800x600 in 400x300 viewport (initial pan=0,0 => norm=0.25,0.25):
	// center-anchored target pan is 0.25*1600 - 200 = 200, 0.25*1200 - 150 = 150.
	if math.Abs(pin.panX-200) > 1e-2 || math.Abs(pin.panY-150) > 1e-2 {
		t.Fatalf("expected center-anchored pan=(200,150), got (%.2f,%.2f)", pin.panX, pin.panY)
	}
	tt.Frame()

	// Mid-flight after 60ms: displayZoom should be smoothly interpolating between 1.0 and 2.0.
	tt.Advance(60 * time.Millisecond)
	if pin.displayZoom <= 1.01 || pin.displayZoom >= 1.99 {
		t.Fatalf("expected mid-animation displayZoom in (1.01, 1.99), got %.4f", pin.displayZoom)
	}

	// Settle cleanly within 500ms in headless test.
	tt.Advance(500 * time.Millisecond)
	if math.Abs(pin.displayZoom-2.0) > 1e-3 || pin.zoomAnimActive {
		t.Fatalf("expected settled displayZoom=2.0 and zoomAnimActive=false, got displayZoom=%.4f active=%v", pin.displayZoom, pin.zoomAnimActive)
	}
	if math.Abs(pin.displayPanX-pin.panX) > 1e-2 || math.Abs(pin.displayPanY-pin.panY) > 1e-2 {
		t.Fatalf("expected settled displayPan=(%.2f,%.2f) to match target pan=(%.2f,%.2f)", pin.displayPanX, pin.displayPanY, pin.panX, pin.panY)
	}

	// Wheel scrolling at opposite corners must yield identical center-anchored state.
	makePin := func() *pinWindow {
		return &pinWindow{
			plugin:       p,
			img:          img,
			bitmap:       ui.NewBitmap(img),
			zoom:         1.0,
			targetZoom:   1.0,
			displayZoom:  1.0,
			natW:         800,
			natH:         600,
			width:        400,
			height:       300,
			scale:        1,
			opacity:      1.0,
			alwaysOnTop:  true,
			maxViewportW: 400,
			maxViewportH: 300,
			panX:         200,
			panY:         150,
			displayPanX:  200,
			displayPanY:  150,
		}
	}
	pinTopLeft := makePin()
	pinBotRight := makePin()
	pinTopLeft.handleInput(ui.InputEvent{Kind: ui.InputScroll, X: 12, Y: 10, DY: -120})
	pinBotRight.handleInput(ui.InputEvent{Kind: ui.InputScroll, X: 388, Y: 290, DY: -120})
	if math.Abs(pinTopLeft.panX-pinBotRight.panX) > 1e-6 || math.Abs(pinTopLeft.panY-pinBotRight.panY) > 1e-6 ||
		math.Abs(pinTopLeft.zoom-pinBotRight.zoom) > 1e-6 {
		t.Fatalf("wheel zoom must be cursor-independent (center-anchored): TL=(z=%.4f pan=%.2f,%.2f) BR=(z=%.4f pan=%.2f,%.2f)",
			pinTopLeft.zoom, pinTopLeft.panX, pinTopLeft.panY, pinBotRight.zoom, pinBotRight.panX, pinBotRight.panY)
	}
	// Image center (0.5, 0.5) stays dead-centered after zooming in.
	wantPanX := 0.5*800*pinTopLeft.zoom - 200
	wantPanY := 0.5*600*pinTopLeft.zoom - 150
	if math.Abs(pinTopLeft.panX-wantPanX) > 1e-3 || math.Abs(pinTopLeft.panY-wantPanY) > 1e-3 {
		t.Fatalf("expected center-anchored pan=(%.2f,%.2f), got (%.2f,%.2f)", wantPanX, wantPanY, pinTopLeft.panX, pinTopLeft.panY)
	}

	// Verify text pin smooth zoom settles cleanly across Dark/Light Mica and non-vibrant fallback.
	textPin := &pinWindow{
		plugin:      p,
		text:        "Smooth pin zoom test",
		baseW:       240,
		baseH:       96,
		zoom:        1.0,
		targetZoom:  1.0,
		displayZoom: 1.0,
		width:       240,
		height:      96,
		scale:       1,
		opacity:     1.0,
		alwaysOnTop: true,
	}
	ttt := ui.NewTester(textPin.view, 320, 140)
	for _, vibrant := range []bool{true, false} {
		for _, dark := range []bool{true, false} {
			ttt.SetVibrancy(vibrant)
			ttt.SetDark(dark)
			ttt.Frame()
			ttt.Advance(500 * time.Millisecond)
		}
	}
	textPin.zoomByAt(1.5, 120, 48)
	ttt.Frame()
	ttt.Advance(60 * time.Millisecond)
	if textPin.displayZoom <= 1.01 || textPin.displayZoom >= 1.49 {
		t.Fatalf("expected text pin mid-animation displayZoom in (1.01, 1.49), got %.4f", textPin.displayZoom)
	}
	ttt.Advance(500 * time.Millisecond)
	if math.Abs(textPin.displayZoom-1.5) > 1e-3 || textPin.zoomAnimActive {
		t.Fatalf("expected text pin settled displayZoom=1.5, got %.4f active=%v", textPin.displayZoom, textPin.zoomAnimActive)
	}
}
