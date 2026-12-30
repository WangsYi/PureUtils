package pureclip

import (
	"bytes"
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	_ "modernc.org/sqlite"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/storage"
	pureui "pureutils/pkg/purekit/ui"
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

type fakeWatcher struct {
	mu      sync.Mutex
	onUpd   func()
	running bool
}

func (w *fakeWatcher) OnUpdate(fn func()) {
	w.mu.Lock()
	w.onUpd = fn
	w.mu.Unlock()
}
func (w *fakeWatcher) Start() error { w.running = true; return nil }
func (w *fakeWatcher) Stop()        { w.running = false }
func (w *fakeWatcher) Close()       { w.running = false }
func (w *fakeWatcher) Fire() {
	w.mu.Lock()
	fn := w.onUpd
	w.mu.Unlock()
	if fn != nil {
		fn()
	}
}

type mockHost struct {
	paths    core.Paths
	cfgMgr   *config.Manager
	storeMgr *storage.Manager
	bus      *purekit.Bus
	clip     *clipboard.Manager
	hostCfg  config.HostConfig
	procName string
	watcher  *fakeWatcher
	io       *fakeClipboardIO
	rebuilds int
}

func newTestHost(t *testing.T, preSeed func(home string)) *mockHost {
	t.Helper()
	home := t.TempDir()
	if preSeed != nil {
		preSeed(home)
	}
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
	fw := &fakeWatcher{}
	h := &mockHost{
		paths:    paths,
		cfgMgr:   cfgMgr,
		storeMgr: storeMgr,
		bus:      purekit.NewBus(),
		hostCfg:  config.DefaultHostConfig(),
		procName: "notepad",
		watcher:  fw,
		io:       fio,
	}
	h.clip = clipboard.NewManager(fio, fw, func() string { return h.procName }, clipboard.ManagerOptions{
		Debounce:          20 * time.Millisecond,
		SelfWriteSuppress: 300 * time.Millisecond,
	})
	return h
}

func (h *mockHost) Config(id string) config.Section            { return h.cfgMgr.Section(id) }
func (h *mockHost) HostConfig() config.HostConfig              { return h.hostCfg.Clone() }
func (h *mockHost) SaveHostConfig(c config.HostConfig) error { h.hostCfg = c.Clone(); return nil }
func (h *mockHost) Storage(id string) storage.PluginStorage    { return h.storeMgr.Plugin(id) }
func (h *mockHost) Clipboard() clipboard.Service               { return h.clip }
func (h *mockHost) Bus() *purekit.Bus                          { return h.bus }
func (h *mockHost) Log() *core.Logger                          { return nil }
func (h *mockHost) Notify(string, string)                      {}
func (h *mockHost) Headless() bool                             { return true }
func (h *mockHost) Paths() core.Paths                          { return h.paths }
func (h *mockHost) ModuleEnabled(id core.ModuleID) bool        { return true }
func (h *mockHost) ReloadHotkeys()                             {}
func (h *mockHost) RebuildTray()                               { h.rebuilds++ }
func (h *mockHost) OpenSettings(string)                        {}
func (h *mockHost) ExecuteCommand(core.Command, ...string)     {}
func (h *mockHost) HotkeyError(core.Command) string            { return "" }
func (h *mockHost) SetGlobalHookSuppressed(string, bool)       {}
func (h *mockHost) IsGlobalHookSuppressed() bool               { return false }
func (h *mockHost) NotifyWindowClosed()                        {}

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

func TestPureClipIngestionAndCapabilityBus(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = p.Stop() }()

	if !p.Monitoring() {
		t.Fatal("expected monitoring enabled by default")
	}
	if !h.bus.Has(purekit.CapClipboardHistory) {
		t.Fatal("expected CapClipboardHistory registered")
	}

	var changed atomic.Int32
	unsub, err := purekit.CallClipboardHistorySubscribeChanged(context.Background(), h.bus, func() {
		changed.Add(1)
	})
	if err != nil {
		t.Fatalf("subscribe changed: %v", err)
	}
	defer unsub()

	// 1. External copy via OS watcher
	_ = h.io.Write(&core.ClipboardContent{Text: "hello pureclip"})
	h.watcher.Fire()
	h.clip.FlushPending()

	// 2. Ignored process skipped
	h.procName = "keepass"
	_ = h.io.Write(&core.ClipboardContent{Text: "secret-password"})
	h.watcher.Fire()
	h.clip.FlushPending()
	h.procName = "notepad"

	// 3. PureShot self-write recorded with PureShot source attribution
	pngBytes := encodeTestPNG(t, 12, 8, color.RGBA{R: 255, A: 255})
	if err := h.clip.WriteImage(pngBytes, "pureshot"); err != nil {
		t.Fatal(err)
	}

	// 4. PureClip self-write is ignored (no duplicate noise row)
	if err := h.clip.WriteText("replay-from-pureclip", PluginID); err != nil {
		t.Fatal(err)
	}

	// 5. Ephemeral write (magnifier color) does NOT pollute history
	if err := h.clip.WriteEphemeralText("#112233", "pureshot"); err != nil {
		t.Fatal(err)
	}

	listRes, err := purekit.CallClipboardHistoryListRecent(context.Background(), h.bus, 20)
	if err != nil {
		t.Fatalf("list_recent: %v", err)
	}
	if !listRes.Active || !listRes.Monitoring {
		t.Fatalf("expected active & monitoring, got %+v", listRes)
	}
	if len(listRes.Entries) != 2 {
		t.Fatalf("expected 2 entries (external text + pureshot image), got %d: %+v", len(listRes.Entries), listRes.Entries)
	}
	if listRes.Entries[0].SourceProcess != "PureShot" && listRes.Entries[1].SourceProcess != "PureShot" {
		t.Fatalf("expected PureShot attribution on screenshot entry: %+v", listRes.Entries)
	}
	for _, e := range listRes.Entries {
		if e.Preview == "secret-password" || e.Preview == "replay-from-pureclip" || e.Preview == "#112233" {
			t.Fatalf("unexpected forbidden entry recorded: %+v", e)
		}
	}
	if changed.Load() < 2 {
		t.Fatalf("expected >= 2 change notifications, got %d", changed.Load())
	}

	// Verify load_content reconstructs image bytes
	var imgEntryID int64
	for _, e := range listRes.Entries {
		if e.Kind == core.KindImage {
			imgEntryID = e.ID
		}
	}
	loaded, err := purekit.CallClipboardHistoryLoadContent(context.Background(), h.bus, imgEntryID)
	if err != nil || loaded == nil || !bytes.Equal(loaded.ImagePNG, pngBytes) {
		t.Fatalf("CallClipboardHistoryLoadContent mismatch: loaded=%v err=%v", loaded != nil, err)
	}

	// Stop unregisters Bus capability cleanly.
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if h.bus.Has(purekit.CapClipboardHistory) {
		t.Fatal("expected CapClipboardHistory unregistered on Stop")
	}
}

func TestPureClipLegacyDBReadOnlyFallback(t *testing.T) {
	legacyPNG := encodeTestPNG(t, 16, 16, color.RGBA{G: 220, A: 255})
	sum := sha1.Sum(legacyPNG)
	hexSum := hex.EncodeToString(sum[:])
	legacyRel := filepath.ToSlash(filepath.Join(hexSum[:2], hexSum+".png"))

	var legacyDBPath, legacyImgPath string
	var origDBBytes, origPNGBytes []byte

	h := newTestHost(t, func(home string) {
		legacyDBPath = filepath.Join(home, "shotclip.db")
		legacyImgPath = filepath.Join(home, "images", filepath.FromSlash(legacyRel))
		if err := os.MkdirAll(filepath.Dir(legacyImgPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyImgPath, legacyPNG, 0o600); err != nil {
			t.Fatal(err)
		}

		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(legacyDBPath))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(clipSchema); err != nil {
			t.Fatal(err)
		}
		now := time.Now().Add(-24 * time.Hour).Unix()
		if _, err := db.Exec(`
			INSERT INTO clipboard_entry (id, kind, preview, body, hash, byte_size, created_utc, last_used_utc, source_process)
			VALUES (10, ?, 'legacy note', 'legacy body content', 'hash-legacy-txt', 19, ?, ?, 'oldapp')`,
			int(core.KindText), now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`
			INSERT INTO clipboard_entry (id, kind, preview, hash, byte_size, width, height, image_path, created_utc, last_used_utc, source_process)
			VALUES (11, ?, '[图片]', 'hash-legacy-img', ?, 16, 16, ?, ?, ?, 'oldimg')`,
			int(core.KindImage), len(legacyPNG), legacyRel, now+10, now+10); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}

		origDBBytes, err = os.ReadFile(legacyDBPath)
		if err != nil {
			t.Fatal(err)
		}
		origPNGBytes, err = os.ReadFile(legacyImgPath)
		if err != nil {
			t.Fatal(err)
		}
	})

	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatalf("Init with legacy db: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Add a new writable entry in plugins/pureclip/clip.db
	_ = h.io.Write(&core.ClipboardContent{Text: "new pureclip note"})
	h.watcher.Fire()
	h.clip.FlushPending()

	rows, err := p.Service().Search("", nil, nil, 20)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 merged rows (1 new + 2 legacy), got %d: %+v", len(rows), rows)
	}

	var legacyImgID int64
	for _, r := range rows {
		if r.SourceProcess == "oldimg" {
			legacyImgID = r.ID
			if !r.IsLegacy() {
				t.Fatalf("expected negative legacy ID for oldimg, got %d", r.ID)
			}
		}
	}
	if legacyImgID == 0 {
		t.Fatalf("legacy image row missing from Search: %+v", rows)
	}

	loaded, err := p.Service().LoadContent(legacyImgID)
	if err != nil || loaded == nil || !bytes.Equal(loaded.ImagePNG, legacyPNG) {
		t.Fatalf("LoadContent legacy image mismatch: loaded=%v err=%v", loaded != nil, err)
	}

	out := p.Service().Restore(legacyImgID)
	if !out.Wrote {
		t.Fatal("expected Restore of legacy image to succeed")
	}

	if _, err := p.Service().ToggleFavorite(legacyImgID); !errors.Is(err, ErrLegacyReadOnly) {
		t.Fatalf("ToggleFavorite(legacy) err = %v, want ErrLegacyReadOnly", err)
	}
	if err := p.Service().Delete(legacyImgID); !errors.Is(err, ErrLegacyReadOnly) {
		t.Fatalf("Delete(legacy) err = %v, want ErrLegacyReadOnly", err)
	}

	// Clear, Prune, and CollectOrphans must only touch writable clip.db/blobs.
	if err := p.Service().Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := p.Service().CollectOrphans(); err != nil {
		t.Fatalf("CollectOrphans: %v", err)
	}

	if err := p.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Verify ZERO byte changes and ZERO sidecar files on legacy assets!
	afterDBBytes, err := os.ReadFile(legacyDBPath)
	if err != nil || !bytes.Equal(origDBBytes, afterDBBytes) {
		t.Fatalf("legacy shotclip.db was modified on disk! err=%v", err)
	}
	afterPNGBytes, err := os.ReadFile(legacyImgPath)
	if err != nil || !bytes.Equal(origPNGBytes, afterPNGBytes) {
		t.Fatalf("legacy image file was modified or deleted! err=%v", err)
	}
	if _, err := os.Stat(legacyDBPath + "-wal"); err == nil {
		t.Fatal("unexpected WAL sidecar created for read-only legacy db")
	}
	if _, err := os.Stat(legacyDBPath + "-shm"); err == nil {
		t.Fatal("unexpected SHM sidecar created for read-only legacy db")
	}
}

func TestPureClipHistoryViewBusAndSettingsTab(t *testing.T) {
	h := newTestHost(t, nil)
	var pinnedText string
	var viewedImg image.Image
	var viewedPath string
	_ = h.bus.Register(purekit.CapImagePin, func(_ context.Context, raw any) (any, error) {
		req := raw.(purekit.ImagePinRequest)
		if req.Content != nil {
			pinnedText = req.Content.Text
		}
		return nil, nil
	})
	_ = h.bus.Register(purekit.CapImagePreview, func(_ context.Context, raw any) (any, error) {
		req := raw.(purekit.ImagePreviewRequest)
		viewedImg = req.Image
		viewedPath = req.Path
		return purekit.ImagePreviewResponse{}, nil
	})

	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	_ = h.io.Write(&core.ClipboardContent{Text: "bus pin item"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.io.Write(&core.ClipboardContent{Text: "rich pin item", HTML: "<b>rich pin item</b>"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.clip.WriteImage(encodeTestPNG(t, 10, 10, color.RGBA{B: 255, A: 255}), "pureshot")

	hv := newHistoryView(p)
	tt := ui.NewTester(hv.view, 840, 600)
	tt.Frame()
	for _, tabLabel := range []string{"全部", "文本", "图片", "文件", "链接", "收藏"} {
		if !tt.HasText(tabLabel) {
			t.Fatalf("historyView missing filter %q: %v", tabLabel, tt.Texts())
		}
	}
	if !tt.HasText("PNG 10×10 ·") || tt.HasText("[图片]") {
		t.Fatalf("expected clean PNG dimensions title without [图片], texts=%v", tt.Texts())
	}

	// "文本" tab merges plain text and rich text cleanly.
	if err := tt.Click("文本"); err != nil {
		t.Fatalf("click 文本 filter: %v", err)
	}
	tt.Frame()
	if len(hv.items) != 2 {
		t.Fatalf("文本 filter items = %d, want 2 (text + richtext)", len(hv.items))
	}
	if err := tt.Click("图片"); err != nil {
		t.Fatalf("click 图片 filter: %v", err)
	}
	tt.Frame()
	if len(hv.items) != 1 || hv.items[0].Kind != core.KindImage {
		t.Fatalf("图片 filter items = %+v, want 1 image item", hv.items)
	}
	_ = tt.Click("全部")
	tt.Frame()

	// Compact view auto-focuses bottom search so typing immediately filters records (including bare digits),
	// with single top filter+action row and no bottom shortcut hint footer.
	cv := newCompactHistoryView(p)
	ct := ui.NewTester(cv.view, compactHistoryWidth, compactHistoryHeight)
	ct.Frame()
	if !ct.HasText("全部") || !ct.HasText("PNG 10×10 ·") || !ct.HasText("搜索") || ct.HasText("Esc") {
		t.Fatalf("compactView unexpected chrome (expected top filters + bottom search, no Esc hint): %v", ct.Texts())
	}
	if topRect, okTop := ct.Find("全部"); okTop {
		if searchRect, okSearch := ct.Find("搜索"); okSearch && searchRect.Y <= topRect.Y {
			t.Fatalf("expected bottom search bar below top filter bar: top=%+v search=%+v", topRect, searchRect)
		}
	}

	ct.Type("rich")
	ct.Frame()
	if cv.query != "rich" || len(cv.items) != 1 || cv.items[0].Preview != "rich pin item" {
		t.Fatalf("typing immediately into compact view failed: query=%q items=%+v", cv.query, cv.items)
	}
	ct.Key(0, ui.KeyEscape)
	ct.Frame()
	if cv.query != "" || cv.closed {
		t.Fatalf("Esc should clear non-empty search first: query=%q closed=%v", cv.query, cv.closed)
	}
	ct.Key(0, ui.KeyDown)
	ct.Frame()
	if cv.selected != 1 {
		t.Fatalf("KeyDown while search focused selected = %d, want 1", cv.selected)
	}
	ct.Key(0, ui.KeyTab)
	ct.Frame()
	if cv.compact {
		t.Fatal("expected KeyTab to toggle compact view to expanded")
	}

	// Find text row and pin it via Bus
	var textID int64
	var imgID int64
	for _, it := range hv.items {
		if it.Kind == core.KindText {
			textID = it.ID
		}
		if it.Kind == core.KindImage {
			imgID = it.ID
		}
	}
	hv.pinRecord(textID)
	if pinnedText != "bus pin item" {
		t.Fatalf("pin via Bus failed: got %q", pinnedText)
	}
	hv.viewInFreeImage(imgID)
	if viewedImg == nil && viewedPath == "" {
		t.Fatal("view in PureImage via Bus was not invoked")
	}

	// Render self-registered SettingsTab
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
	}, 720, 900)
	st.Frame()
	if !st.HasText("监听与回放") || !st.HasText("历史维护") {
		t.Fatalf("PureClip settings tab missing cards: %v", st.Texts())
	}
	if err := st.Click("开关：记录图片"); err != nil {
		t.Fatalf("click captureImages toggle: %v", err)
	}
	st.Frame()
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after toggling switch")
	}
	if err := sv.Save(); err != nil {
		t.Fatalf("Save settings tab: %v", err)
	}
	loaded := config.LoadPureClip(h.Config(PluginID))
	if loaded.History.CaptureImages {
		t.Fatalf("expected CaptureImages=false persisted")
	}
	sv.ResetDefaults()
	if !sv.Dirty() {
		t.Fatal("expected Dirty=true after ResetDefaults")
	}
}

func TestPureClipInstantSearchAndCacheRetention(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	_ = h.io.Write(&core.ClipboardContent{Text: "alpha beta gamma"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.io.Write(&core.ClipboardContent{Text: "zeta delta"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.clip.WriteImage(encodeTestPNG(t, 12, 10, color.RGBA{R: 255, A: 255}), "PureShot")

	hv := newHistoryView(p)
	tt := ui.NewTester(hv.view, 840, 600)
	tt.Frame()

	if len(hv.allItems) != 3 || len(hv.items) != 3 {
		t.Fatalf("expected 3 snapshot/visible items, got all=%d visible=%d", len(hv.allItems), len(hv.items))
	}
	var imgID int64
	for _, it := range hv.items {
		if it.Kind == core.KindImage {
			imgID = it.ID
			break
		}
	}
	if imgID == 0 {
		t.Fatal("missing image record")
	}
	thumbPtr := hv.thumbCache[imgID]
	if thumbPtr == nil {
		t.Fatal("expected image thumbnail to be decoded and cached after initial frame")
	}

	// Search by SourceProcess (case-insensitive) via instant in-memory filter.
	tt.Type("pureshot")
	tt.Frame()
	if len(hv.items) != 1 || hv.items[0].ID != imgID {
		t.Fatalf("SourceProcess search got %+v, want only image id %d", hv.items, imgID)
	}
	// Verify SQL fallback in repo.go also matches source_process.
	sqlHits, err := p.Service().Search("pureshot", nil, nil, 50)
	if err != nil || len(sqlHits) != 1 || sqlHits[0].ID != imgID {
		t.Fatalf("SQL Search(source_process) got %+v err=%v, want id %d", sqlHits, err, imgID)
	}

	// Clearing then entering a non-matching query must NOT evict decoded thumbnail/preview caches.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Type("no-such-match-xyz")
	tt.Frame()
	if len(hv.items) != 0 {
		t.Fatalf("expected 0 items for unmatched query, got %d", len(hv.items))
	}
	if hv.thumbCache[imgID] != thumbPtr {
		t.Fatal("expected thumbnail cache entry to stay retained across empty search results")
	}

	// Multi-token search must match regardless of middle words.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Type("alpha gamma")
	tt.Frame()
	if len(hv.items) != 1 || hv.items[0].Preview != "alpha beta gamma" {
		t.Fatalf("multi-token search got %+v, want alpha beta gamma", hv.items)
	}

	// Returning to full list reuses exact cached thumbnail pointer without re-decoding.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(hv.items) != 3 || hv.thumbCache[imgID] != thumbPtr {
		t.Fatalf("expected full list with reused thumbnail ptr %p, got items=%d ptr=%p", thumbPtr, len(hv.items), hv.thumbCache[imgID])
	}

	// Deleting the image record explicitly drops its cache entries.
	hv.pending, hv.pendingID = "delete", imgID
	tt.Frame()
	if _, ok := hv.thumbCache[imgID]; ok {
		t.Fatalf("expected deleted record %d to be removed from thumbCache", imgID)
	}
}

func TestPureClipVibrantRender(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	_ = h.io.Write(&core.ClipboardContent{Text: "fluent mica item"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.clip.WriteImage(encodeTestPNG(t, 10, 10, color.RGBA{G: 200, A: 255}), "pureshot")

	cv := newCompactHistoryView(p)
	ct := ui.NewTester(cv.view, compactHistoryWidth, compactHistoryHeight)
	for _, vibrant := range []bool{true, false} {
		ct.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			ct.SetDark(dark)
			ct.Advance(500 * time.Millisecond)
			ct.Frame()
			if !ct.HasText("PNG 10×10 ·") || !ct.HasText("fluent mica item") {
				t.Fatalf("compact vibrant=%v dark=%v missing items: %v", vibrant, dark, ct.Texts())
			}
		}
	}

	hv := newHistoryView(p)
	ht := ui.NewTester(hv.view, 840, 600)
	for _, vibrant := range []bool{true, false} {
		ht.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			ht.SetDark(dark)
			ht.Advance(500 * time.Millisecond)
			ht.Frame()
			if !ht.HasText("粘贴") {
				t.Fatalf("expanded vibrant=%v dark=%v missing action bar: %v", vibrant, dark, ht.Texts())
			}
		}
	}

	hv.selected = 0
	if rec := hv.selectedRecord(); rec != nil && rec.Kind == core.KindImage {
		hv.loadPreview(rec)
	}
	pt := ui.NewTester(hv.previewPopoverView, 360, 280)
	for _, vibrant := range []bool{true, false} {
		pt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			pt.SetDark(dark)
			pt.Advance(500 * time.Millisecond)
			pt.Frame()
			if !pt.HasText("Tab Full View") && !pt.HasText("Tab 完整视图") {
				t.Fatalf("popover vibrant=%v dark=%v missing footer: %v", vibrant, dark, pt.Texts())
			}
		}
	}
}

func TestRepoNilTrimAndClearSafe(t *testing.T) {
	var nilRepo *Repo
	if res, err := nilRepo.Trim(10, 7); err != nil || res.RemovedEntries != 0 {
		t.Fatalf("nil Repo.Trim = (%+v, %v), want empty/nil", res, err)
	}
	if res, err := nilRepo.ClearAll(); err != nil || res.RemovedEntries != 0 {
		t.Fatalf("nil Repo.ClearAll = (%+v, %v), want empty/nil", res, err)
	}
	emptyRepo := &Repo{}
	if res, err := emptyRepo.Trim(10, 7); err != nil || res.RemovedEntries != 0 {
		t.Fatalf("empty Repo.Trim = (%+v, %v), want empty/nil", res, err)
	}
	if res, err := emptyRepo.ClearAll(); err != nil || res.RemovedEntries != 0 {
		t.Fatalf("empty Repo.ClearAll = (%+v, %v), want empty/nil", res, err)
	}
	var nilSvc *HistoryService
	nilSvc.Prune()
}

func TestHistoryDirtyAndCheckerBitmap(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	if p.HasOpenWindows() {
		t.Fatal("expected HasOpenWindows=false initially")
	}
	p.historyDirty.Store(false)
	p.notifyChanged()
	if !p.historyDirty.Load() {
		t.Fatal("expected notifyChanged() to mark historyDirty=true when window is hidden/closed")
	}
	if err := p.ApplyConfig(p.Config()); err != nil {
		t.Fatal(err)
	}
	if !p.historyDirty.Load() {
		t.Fatal("expected ApplyConfig() to mark historyDirty=true when window is hidden/closed")
	}

	if bmp := buildClipCheckerBitmap(0, 10, true); bmp != nil {
		t.Fatal("expected nil bitmap for zero width")
	}
	darkImg := buildClipCheckerImage(36, 24, true)
	if darkImg == nil {
		t.Fatal("expected non-nil dark checker image")
	}
	darkBmp := buildClipCheckerBitmap(36, 24, true)
	if darkBmp == nil {
		t.Fatal("expected non-nil dark checker bitmap")
	}
	defer darkBmp.ReleasePixels()
	if bw, bh := darkBmp.Size(); bw != 36 || bh != 24 {
		t.Fatalf("darkBmp.Size = (%d, %d), want (36, 24)", bw, bh)
	}
	lightBmp := buildClipCheckerBitmap(36, 24, false)
	if lightBmp == nil {
		t.Fatal("expected non-nil light checker bitmap")
	}
	defer lightBmp.ReleasePixels()

	// Verify alternating dark tiles along cell boundary (cell=12).
	c0 := darkImg.RGBAAt(2, 2)
	c1 := darkImg.RGBAAt(14, 2)
	c2 := darkImg.RGBAAt(14, 14)
	if c0 != (color.RGBA{R: 18, G: 22, B: 32, A: 255}) {
		t.Fatalf("tile (0,0) dark = %v, want rgb(18,22,32)", c0)
	}
	if c1 != (color.RGBA{R: 24, G: 29, B: 42, A: 255}) {
		t.Fatalf("tile (1,0) dark = %v, want rgb(24,29,42)", c1)
	}
	if c2 != c0 {
		t.Fatalf("tile (1,1) dark = %v, want %v", c2, c0)
	}
}

func TestEmptyStateReflectsCustomShowHistoryShortcut(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	hks := p.Hotkeys()
	if len(hks) == 0 || hks[0].SetGesture == nil {
		t.Fatal("expected pureclip.show hotkey spec")
	}

	view := newHistoryView(p)
	tt := ui.NewTester(view.view, historyWidth, historyHeight)

	for _, shortcut := range []string{"Alt+V", "Win+V"} {
		if err := hks[0].SetGesture(shortcut); err != nil {
			t.Fatalf("SetGesture(%q): %v", shortcut, err)
		}
		if got := p.Features()[0].Shortcut; got != shortcut {
			t.Fatalf("Features()[0].Shortcut = %q, want %q", got, shortcut)
		}
		if got := p.TrayItems()[0].Accelerator; got != shortcut {
			t.Fatalf("TrayItems()[0].Accelerator = %q, want %q", got, shortcut)
		}

		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Advance(500 * time.Millisecond)
				if !tt.HasText(shortcut) {
					t.Fatalf("vibrant=%v dark=%v: expected custom shortcut %q in empty state, got %v", vibrant, dark, shortcut, tt.Texts())
				}
				if tt.HasText("Ctrl+Shift+V") {
					t.Fatalf("vibrant=%v dark=%v: stale default shortcut Ctrl+Shift+V still rendered for %q", vibrant, dark, shortcut)
				}
			}
		}
	}
}

func TestCloseWindowClearsPreviewCaches(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	if err := h.clip.WriteImage(encodeTestPNG(t, 24, 18, color.RGBA{G: 200, A: 255}), "PureShot"); err != nil {
		t.Fatal(err)
	}

	hv := newHistoryView(p)
	tt := ui.NewTester(hv.view, historyWidth, historyHeight)
	tt.Frame()
	if len(hv.items) == 0 {
		t.Fatal("expected seeded image item")
	}
	imgID := hv.items[0].ID
	hv.loadPreview(&hv.items[0])
	if _, ok := hv.previewCache[imgID]; !ok {
		t.Fatal("expected previewCache to hold entry before closeWindow")
	}
	if _, ok := hv.thumbCache[imgID]; !ok {
		t.Fatal("expected thumbCache to hold entry before closeWindow")
	}

	hv.closeWindow()
	if len(hv.previewCache) != 0 || hv.previewBitmap != nil || hv.previewID != 0 {
		t.Fatalf("expected closeWindow to clear previewCache and previewBitmap, got cache=%d bmp=%v id=%d",
			len(hv.previewCache), hv.previewBitmap, hv.previewID)
	}
	if _, ok := hv.thumbCache[imgID]; !ok {
		t.Fatal("expected thumbCache to remain warm immediately on closeWindow until idle release")
	}
}

func TestHistoryResetForShowFocusesNewestItem(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()
	h.clip.SetTimings(20*time.Millisecond, 0)

	ingestText := func(text string) {
		t.Helper()
		_ = h.io.Write(&core.ClipboardContent{Text: text})
		h.watcher.Fire()
		h.clip.FlushPending()
	}

	ingestText("item-1")
	_ = h.clip.WriteImage(encodeTestPNG(t, 12, 12, color.RGBA{R: 255, A: 255}), "PureShot")
	ingestText("item-2")
	ingestText("item-3")

	hv := newCompactHistoryView(p)
	tt := ui.NewTester(hv.view, compactHistoryWidth, compactHistoryHeight)
	tt.Frame()
	if hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-3" {
		t.Fatalf("initial selection = (%d, %+v), want index 0 (item-3)", hv.selected, hv.selectedRecord())
	}

	// Case 1: Row 0 was selected previously; a newer item arrives while closed.
	// Reopening must focus the newest item (index 0), not follow the old item's ID/key.
	hv.closeWindow()
	p.historyDirty.Store(true)
	ingestText("item-4")
	hv.resetForShow(p.historyDirty.Swap(false))
	tt.Frame()
	tt.Frame()
	if hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-4" {
		t.Fatalf("after new item ingest: selection = (%d, %+v), want index 0 (item-4)", hv.selected, hv.selectedRecord())
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if hv.selected != 1 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-3" {
		t.Fatalf("KeyDown from newest item: selection = (%d, %+v), want index 1 (item-3)", hv.selected, hv.selectedRecord())
	}

	// Case 2: Deeper row selected; reopening both clean and dirty resets selection to index 0.
	hv.moveSelection(1)
	tt.Frame()
	if hv.selected != 2 {
		t.Fatalf("expected deeper selection at index 2, got %d", hv.selected)
	}
	hv.closeWindow()
	hv.resetForShow(false)
	tt.Frame()
	tt.Frame()
	if hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-4" {
		t.Fatalf("reopen clean from row 2: selection = (%d, %+v), want index 0 (item-4)", hv.selected, hv.selectedRecord())
	}

	hv.moveSelection(2)
	tt.Frame()
	hv.closeWindow()
	p.historyDirty.Store(true)
	ingestText("item-5")
	hv.resetForShow(p.historyDirty.Swap(false))
	tt.Frame()
	tt.Frame()
	if hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-5" {
		t.Fatalf("reopen dirty from row 2: selection = (%d, %+v), want index 0 (item-5)", hv.selected, hv.selectedRecord())
	}

	// Case 3: Image filter tab had row 0 (the image) selected; reopening resets filter and
	// focuses index 0 (newest overall item) instead of letting ListState follow the image key.
	if err := tt.Click(i18n.S("图片", "Image")); err != nil {
		t.Fatalf("click image filter: %v", err)
	}
	tt.Frame()
	if hv.selected < 0 {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
	}
	if hv.filter != 2 || hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Kind != core.KindImage {
		t.Fatalf("expected image filter row 0 selected, got filter=%d sel=%d rec=%+v", hv.filter, hv.selected, hv.selectedRecord())
	}
	hv.closeWindow()
	hv.resetForShow(false)
	tt.Frame()
	tt.Frame()
	if hv.filter != 0 || hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-5" {
		t.Fatalf("reopen after filter tab: filter=%d sel=%d rec=%+v, want filter=0 sel=0 (item-5)", hv.filter, hv.selected, hv.selectedRecord())
	}

	// Case 4: Active search query narrows to an older item; reopening clears query and focuses newest.
	tt.Type("item-1")
	tt.Frame()
	if hv.selected < 0 {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
	}
	if hv.query != "item-1" || len(hv.items) != 1 || hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-1" {
		t.Fatalf("search query failed: query=%q sel=%d items=%+v", hv.query, hv.selected, hv.items)
	}
	hv.closeWindow()
	hv.resetForShow(false)
	tt.Frame()
	tt.Frame()
	if hv.query != "" || hv.selected != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-5" {
		t.Fatalf("reopen after search: query=%q sel=%d rec=%+v, want empty query and sel=0 (item-5)", hv.query, hv.selected, hv.selectedRecord())
	}

	// Case 5: Long list scrolled down resets both selection and scroll offset back to top.
	for i := 6; i <= 28; i++ {
		ingestText(fmt.Sprintf("item-%d", i))
	}
	hv.resetForShow(true)
	tt.Frame()
	hv.moveSelection(22)
	tt.Frame()
	firstBefore, _ := hv.list.Visible()
	if hv.selected != 22 || firstBefore <= 0 {
		t.Fatalf("expected scrolled list at row 22 with first>0, got sel=%d first=%d", hv.selected, firstBefore)
	}
	hv.closeWindow()
	hv.resetForShow(false)
	tt.Frame()
	tt.Frame()
	firstAfter, _ := hv.list.Visible()
	if hv.selected != 0 || firstAfter != 0 || hv.selectedRecord() == nil || hv.selectedRecord().Preview != "item-28" {
		t.Fatalf("reopen after scroll: sel=%d first=%d rec=%+v, want sel=0 first=0 (item-28)", hv.selected, firstAfter, hv.selectedRecord())
	}

	// Case 6: Verify Dark/Light Mica vibrancy and non-vibrant fallback rendering.
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			if hv.selected != 0 || !tt.HasText("item-28") {
				t.Fatalf("vibrant=%v dark=%v: expected newest item-28 focused at sel=0, got sel=%d texts=%v", vibrant, dark, hv.selected, tt.Texts())
			}
		}
	}
}

func TestPureClipConcurrentPruneClearAndIngestNoBusy(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	svc := p.Service()
	errCh := make(chan error, 64)
	var wg sync.WaitGroup

	// Concurrent writers, pruners, clearers, and readers must never trigger SQLITE_BUSY.
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			svc.HandleClipboardEvent(clipboard.Event{
				Content:       &core.ClipboardContent{Text: fmt.Sprintf("stress-item-%d", i)},
				SourceProcess: "stress",
				Timestamp:     time.Now(),
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			svc.Prune()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 15; i++ {
			if err := svc.Clear(); err != nil {
				errCh <- fmt.Errorf("Clear[%d]: %w", i, err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			if _, err := svc.Search("stress", nil, nil, 50); err != nil {
				errCh <- fmt.Errorf("Search[%d]: %w", i, err)
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Trigger another async prune right before Stop() to verify Stop() drains it cleanly before Close().
	svc.schedulePrune()
	if err := p.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
