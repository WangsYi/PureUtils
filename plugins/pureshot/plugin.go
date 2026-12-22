package pureshot

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	"pureutils/pkg/purekit/storage"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/pureshot/ocr"
)

// PluginID is the stable identifier of the PureShot plugin.
const PluginID = "pureshot"

type pinnedRecord struct {
	IsImage bool
	Text    string
	Width   int
	Height  int
	Cascade int
}

// Plugin adapts PureShot's region/screen capture, annotation, and floating pin
// windows to purekit.Plugin.
type Plugin struct {
	mu      sync.RWMutex
	host    purekit.Host
	cfg     config.PureShotConfig
	repo    *Repo
	blobs   *storage.BlobStore
	capture *CaptureService

	overlay       *captureSession
	overlayActive atomic.Bool

	scrollSess   *scrollSession
	scrollActive atomic.Bool

	ocrSvc *ocr.Service
	ocrWin *ocrWindow
	qrWin  *qrWindow

	colorFmt colorFormat

	ocrDlMu       sync.Mutex
	ocrDlActive   bool
	ocrDlDone     int64
	ocrDlTotal    int64
	ocrDlSource   string
	ocrDlStage    string
	ocrDlErr      string
	ocrDlCancel   context.CancelFunc
	ocrDlOnChange func()

	pins          map[*pinWindow]bool
	pinsHidden    bool
	pinExecMu     sync.Mutex
	pinSeqMu      sync.Mutex
	pinQueue      []int64
	pinQueuePos   int
	pinCascade    int
	pinnedHistory []pinnedRecord

	histUnsubMu sync.Mutex
	histUnsub   func()
	histSubVer  uint64

	trimMu    sync.Mutex
	trimTimer *time.Timer
}

// NewPlugin constructs an uninitialized PureShot plugin instance.
func NewPlugin() *Plugin {
	return &Plugin{
		pins: map[*pinWindow]bool{},
	}
}

func (p *Plugin) ID() string { return PluginID }

func (p *Plugin) Info() purekit.PluginInfo {
	return purekit.PluginInfo{
		ID:          PluginID,
		Name:        "PureShot",
		Description: i18n.S("区域/整屏/滚动长截图、9 种矢量标注与悬浮置顶贴图", "Region/fullscreen/scrolling capture, 9 vector annotations, and floating pins"),
		Version:     core.AppVersion,
		ModuleID:    core.ModuleCapture,
		Capabilities: []purekit.CapabilityDescriptor{
			{
				Name:        purekit.CapImagePin,
				Description: i18n.S("将图片、文本或剪贴板内容置顶贴图到桌面", "Pin images, text, or clipboard content as always-on-top floating windows"),
			},
			{
				Name:        purekit.CapImageOCR,
				Description: i18n.S("对图片或截图选区执行本地 OCR 文字识别", "Run local OCR text recognition on images or capture selections"),
			},
		},
	}
}

func (p *Plugin) Init(host purekit.Host) error {
	if host == nil {
		return fmt.Errorf("pureshot: nil host")
	}
	cfg := config.LoadPureShot(host.Config(PluginID))
	ps := host.Storage(PluginID)
	repo, err := OpenRepo(ps)
	if err != nil {
		return fmt.Errorf("pureshot: open repo: %w", err)
	}
	blobs, err := ps.Blobs()
	if err != nil {
		_ = repo.Close()
		return fmt.Errorf("pureshot: open blobs: %w", err)
	}

	p.mu.Lock()
	p.host = host
	p.cfg = cfg
	p.repo = repo
	p.blobs = blobs
	p.capture = NewCaptureService(p.Config, host.Clipboard(), repo, blobs, host.Log())
	p.ocrSvc = ocr.NewService(filepath.Join(host.Paths().PluginDir(PluginID), "ocr"))
	p.mu.Unlock()

	if bus := host.Bus(); bus != nil {
		if err := bus.Register(purekit.CapImagePin, p.handleImagePin); err != nil {
			_ = p.Stop()
			return fmt.Errorf("pureshot: register %s: %w", purekit.CapImagePin, err)
		}
		if err := bus.Register(purekit.CapImageOCR, p.handleImageOCR); err != nil {
			_ = p.Stop()
			return fmt.Errorf("pureshot: register %s: %w", purekit.CapImageOCR, err)
		}
	}
	return nil
}

func (p *Plugin) Start() error {
	p.ensureHistorySubscription()
	return nil
}

func (p *Plugin) Stop() error {
	p.cancelPostCaptureTrim()
	p.clearHistorySubscription()
	p.CancelOCREngineDownload()

	p.mu.Lock()
	host := p.host
	repo := p.repo
	p.repo = nil
	p.capture = nil
	p.mu.Unlock()

	if host != nil {
		host.SetGlobalHookSuppressed("pureshot:overlay", false)
		if bus := host.Bus(); bus != nil {
			bus.Unregister(purekit.CapImagePin)
			bus.Unregister(purekit.CapImageOCR)
		}
	}

	if !p.headless() {
		mygo.RunOnMain(func() {
			if p.overlay != nil {
				p.overlay.Close()
			}
			if p.scrollSess != nil {
				p.scrollSess.closeWindow()
			}
			if p.ocrWin != nil {
				p.ocrWin.closeWindow()
			}
			if p.qrWin != nil {
				p.qrWin.closeWindow()
			}
			for pw := range p.pins {
				pw.closeWindow()
			}
		})
	} else {
		if p.scrollSess != nil {
			p.scrollSess.closeWindow()
			p.scrollSess = nil
			p.scrollActive.Store(false)
		}
		if p.ocrWin != nil {
			p.ocrWin.closeWindow()
			p.ocrWin = nil
		}
		if p.qrWin != nil {
			p.qrWin.closeWindow()
			p.qrWin = nil
		}
		for pw := range p.pins {
			pw.closed = true
			delete(p.pins, pw)
		}
	}

	if p.ocrSvc != nil {
		p.ocrSvc.Close()
	}

	if repo != nil {
		return repo.Close()
	}
	return nil
}

func (p *Plugin) headless() bool {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h == nil || h.Headless()
}

func (p *Plugin) log() *core.Logger {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return nil
	}
	return h.Log()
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

func (p *Plugin) schedulePostCaptureTrim() {
	if p.headless() {
		return
	}
	p.trimMu.Lock()
	if p.trimTimer != nil {
		p.trimTimer.Stop()
	}
	p.trimTimer = time.AfterFunc(2*time.Second, func() {
		if p.overlayActive.Load() || p.scrollActive.Load() {
			return
		}
		platform.TrimWorkingSet()
	})
	p.trimMu.Unlock()
}

func (p *Plugin) cancelPostCaptureTrim() {
	p.trimMu.Lock()
	if p.trimTimer != nil {
		p.trimTimer.Stop()
		p.trimTimer = nil
	}
	p.trimMu.Unlock()
}

func (p *Plugin) rebuildTray() {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h != nil {
		h.RebuildTray()
	}
}

func (p *Plugin) canPreviewImage() bool {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h != nil && h.Bus() != nil && h.Bus().Has(purekit.CapImagePreview)
}

func (p *Plugin) canScreenRecord() bool {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h != nil && h.Bus() != nil && h.Bus().Has(purekit.CapScreenRecord)
}

// Config returns a copy of PureShot's active configuration.
func (p *Plugin) Config() config.PureShotConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cfg
}

// ApplyConfig normalizes, persists, and applies next.
func (p *Plugin) ApplyConfig(next config.PureShotConfig) error {
	next.Normalize()
	p.mu.Lock()
	host := p.host
	p.cfg = next
	p.mu.Unlock()

	if host != nil {
		if err := config.SavePureShot(host.Config(PluginID), next); err != nil {
			return err
		}
	}
	if !p.headless() {
		mygo.RunOnMain(func() {
			for pw := range p.pins {
				pw.invalidate()
			}
		})
	}
	return nil
}

// Capture returns the CaptureService instance (used in tests and overlay).
func (p *Plugin) Capture() *CaptureService {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.capture
}

// Repo returns PureShot's isolated shot repository.
func (p *Plugin) Repo() *Repo {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.repo
}

// PinnedCount returns the number of active pins.
func (p *Plugin) PinnedCount() int {
	return len(p.pins)
}

// PinnedRecords returns a snapshot of pins created in headless or live mode.
func (p *Plugin) PinnedRecords() []pinnedRecord {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]pinnedRecord(nil), p.pinnedHistory...)
}

func (p *Plugin) recordPin(rec pinnedRecord) {
	p.mu.Lock()
	p.pinnedHistory = append(p.pinnedHistory, rec)
	p.mu.Unlock()
}

func (p *Plugin) ensureHistorySubscription() {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()

	var curVer uint64
	if h != nil && h.Bus() != nil {
		curVer = h.Bus().Version(purekit.CapClipboardHistory)
	}

	p.histUnsubMu.Lock()
	if curVer == 0 {
		old := p.histUnsub
		p.histUnsub = nil
		p.histSubVer = 0
		p.histUnsubMu.Unlock()
		if old != nil {
			old()
		}
		return
	}
	if p.histUnsub != nil && p.histSubVer == curVer {
		p.histUnsubMu.Unlock()
		return
	}
	old := p.histUnsub
	p.histUnsub = nil
	p.histSubVer = 0
	p.histUnsubMu.Unlock()
	if old != nil {
		old()
	}

	unsub, err := purekit.CallClipboardHistorySubscribeChanged(context.Background(), h.Bus(), p.resetPinSequence)
	if err == nil && unsub != nil {
		p.histUnsubMu.Lock()
		p.histUnsub = unsub
		p.histSubVer = curVer
		p.histUnsubMu.Unlock()
	}
}

func (p *Plugin) clearHistorySubscription() {
	p.histUnsubMu.Lock()
	unsub := p.histUnsub
	p.histUnsub = nil
	p.histSubVer = 0
	p.histUnsubMu.Unlock()
	if unsub != nil {
		unsub()
	}
}

func (p *Plugin) copyEphemeralText(text string) error {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil || h.Clipboard() == nil {
		return fmt.Errorf("clipboard service unavailable")
	}
	return h.Clipboard().WriteEphemeralText(text, PluginID)
}

func (p *Plugin) copyPinText(text string) error {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil || h.Clipboard() == nil {
		return fmt.Errorf("clipboard service unavailable")
	}
	return h.Clipboard().WriteText(text, PluginID)
}

func (p *Plugin) copyPinImage(pngData []byte) error {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil || h.Clipboard() == nil {
		return fmt.Errorf("clipboard service unavailable")
	}
	return h.Clipboard().WriteImage(pngData, PluginID)
}

func (p *Plugin) handleImagePin(_ context.Context, raw any) (any, error) {
	req, ok := raw.(purekit.ImagePinRequest)
	if !ok {
		return nil, fmt.Errorf("pureshot: unexpected %s request %T", purekit.CapImagePin, raw)
	}
	run := func(fn func()) {
		if p.headless() {
			fn()
			return
		}
		mygo.RunOnMain(fn)
	}
	switch req.Action {
	case "pin_image":
		if req.Image == nil {
			return nil, fmt.Errorf("pureshot: empty image")
		}
		img := req.Image
		cascade := req.Cascade
		run(func() { p.ShowPinImageAt(img, cascade) })
		return nil, nil
	case "pin_text":
		text := req.Text
		cascade := req.Cascade
		run(func() { p.ShowPinTextAt(text, cascade) })
		return nil, nil
	case "pin_content":
		if req.Content == nil || req.Content.IsEmpty() {
			return nil, fmt.Errorf("pureshot: empty clipboard content")
		}
		res, ok := resolvePinFromContent(req.Content)
		if !ok {
			return nil, fmt.Errorf("pureshot: content cannot be pinned")
		}
		cascade := req.Cascade
		run(func() {
			if res.img != nil {
				p.ShowPinImageAt(res.img, cascade)
			} else {
				p.ShowPinTextAt(res.text, cascade)
			}
		})
		return nil, nil
	default:
		return nil, fmt.Errorf("pureshot: unknown %s action %q", purekit.CapImagePin, req.Action)
	}
}

// OCRService returns PureShot's configured OCR service.
func (p *Plugin) OCRService() *ocr.Service {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.ocrSvc
}

// StartOCRCapture enters region capture directly in OCR extraction mode.
func (p *Plugin) StartOCRCapture() {
	p.startRegionCaptureWithMode(pickModeOCR)
}

// StartOCRForImage runs OCR according to PureShot OCR preferences (result window or silent copy).
func (p *Plugin) StartOCRForImage(img image.Image) {
	rgba := ocr.ToRGBA(img)
	if rgba == nil {
		return
	}
	cfg := p.Config().OCR
	if cfg.AfterRecognize != config.OCRActionCopy || p.ocrSvc == nil {
		p.ShowOCRWindowForImage(rgba)
		return
	}
	opts := ocr.Options{
		EngineMode:      cfg.Engine,
		WindowsLanguage: cfg.WindowsLanguage,
		MergeLines:      cfg.MergeLines,
	}
	finish := func(res *ocr.Result, err error) {
		if err != nil {
			if errors.Is(err, ocr.ErrEnhancedNotInstalled) || errors.Is(err, ocr.ErrNoWindowsLanguages) {
				p.ShowOCRWindowForImage(rgba)
				return
			}
			if !p.headless() {
				p.notifyRich(purekit.Notification{
					Title: i18n.S("文字识别失败", "OCR Failed"),
					Body:  err.Error(),
					Kind:  purekit.NotifyError,
					Icon:  pureui.IconScanText,
				})
			}
			return
		}
		if res == nil || strings.TrimSpace(res.Text) == "" {
			if !p.headless() {
				p.notifyRich(purekit.Notification{
					Title: i18n.S("文字识别", "Text Recognition"),
					Body:  i18n.S("未在选区中检测到文字", "No text detected in selected region"),
					Kind:  purekit.NotifyInfo,
					Icon:  pureui.IconScanText,
				})
			}
			return
		}
		_ = p.copyPinText(res.Text)
		if !p.headless() {
			p.notifyRich(purekit.Notification{
				Title: i18n.S("已复制识别文字", "OCR Text Copied"),
				Body:  truncatePreview(res.Text, 120),
				Kind:  purekit.NotifySuccess,
				Icon:  pureui.IconScanText,
			})
		}
	}
	if p.headless() {
		res, err := p.ocrSvc.Recognize(context.Background(), rgba, opts)
		finish(res, err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := p.ocrSvc.Recognize(ctx, rgba, opts)
		mygo.RunOnMain(func() { finish(res, err) })
	}()
}

func (p *Plugin) handleImageOCR(ctx context.Context, raw any) (any, error) {
	req, ok := raw.(purekit.ImageOCRRequest)
	if !ok {
		return nil, fmt.Errorf("pureshot: unexpected %s request %T", purekit.CapImageOCR, raw)
	}
	if req.Image == nil {
		return nil, fmt.Errorf("pureshot: empty ocr image")
	}
	switch req.Action {
	case "", "recognize":
		if p.ocrSvc == nil {
			return nil, fmt.Errorf("pureshot: ocr service unavailable")
		}
		cfg := p.Config().OCR
		mode := strings.TrimSpace(req.Engine)
		if mode == "" {
			mode = cfg.Engine
		}
		res, err := p.ocrSvc.Recognize(ctx, req.Image, ocr.Options{
			EngineMode:      mode,
			WindowsLanguage: cfg.WindowsLanguage,
			MergeLines:      cfg.MergeLines,
		})
		if err != nil {
			return nil, err
		}
		lines := make([]purekit.OCRLine, 0, len(res.Lines))
		for _, ln := range res.Lines {
			lines = append(lines, purekit.OCRLine{
				Text:       ln.Text,
				X:          ln.Box.X,
				Y:          ln.Box.Y,
				W:          ln.Box.W,
				H:          ln.Box.H,
				Confidence: ln.Confidence,
			})
		}
		return purekit.ImageOCRResponse{
			Text:      res.Text,
			Lines:     lines,
			EngineID:  res.EngineID,
			Language:  res.Language,
			ElapsedMs: res.ElapsedMs,
		}, nil
	case "show_window":
		if p.headless() {
			p.ShowOCRWindowForImage(req.Image)
			return purekit.ImageOCRResponse{}, nil
		}
		mygo.RunOnMain(func() { p.ShowOCRWindowForImage(req.Image) })
		return purekit.ImageOCRResponse{}, nil
	default:
		return nil, fmt.Errorf("pureshot: unknown %s action %q", purekit.CapImageOCR, req.Action)
	}
}

func (p *Plugin) HasOpenWindows() bool {
	return p.overlay != nil || p.scrollSess != nil || p.ocrWin != nil || p.qrWin != nil || len(p.pins) > 0
}

func (p *Plugin) ShouldStayInTray() bool { return true }

func (p *Plugin) IsBusyForGlobalHooks() bool {
	return p.overlayActive.Load() || p.scrollActive.Load()
}

func (p *Plugin) Features() []purekit.Feature {
	var rKey, mKey, sKey, oKey, pKey, tKey string
	if p.host != nil {
		hk := p.host.HostConfig().Hotkeys
		rKey = hk.CaptureRegion
		mKey = hk.CaptureMonitor
		sKey = hk.CaptureScroll
		oKey = hk.CaptureOCR
		pKey = hk.PinClipboard
		tKey = hk.TogglePins
	}
	return []purekit.Feature{
		{
			ID:       "pureshot.region",
			PluginID: PluginID,
			Title:    i18n.S("区域截图", "Region Capture"),
			Subtitle: i18n.S("框选屏幕区域并添加标注、复制或贴图", "Select a screen region to annotate, copy, save, or pin"),
			Keywords: []string{"shot", "capture", "screenshot", "snip", "截图", "区域截图", "pureshot"},
			Command:  core.CmdCaptureRegion,
			Shortcut: rKey,
			Badge:    "PureShot",
			Icon:     pureui.IconCrop,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.StartRegionCapture()
				return nil
			},
		},
		{
			ID:       "pureshot.monitor",
			PluginID: PluginID,
			Title:    i18n.S("截取当前显示器", "Capture Active Monitor"),
			Subtitle: i18n.S("立即截取光标所在的整个屏幕并复制", "Capture the full display under cursor and copy immediately"),
			Keywords: []string{"screen", "monitor", "fullscreen", "整屏截图", "全屏截图"},
			Command:  core.CmdCaptureMonitor,
			Shortcut: mKey,
			Badge:    "PureShot",
			Icon:     pureui.IconMaximize,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.CaptureWholeScreen()
				return nil
			},
		},
		{
			ID:       "pureshot.scroll",
			PluginID: PluginID,
			Title:    i18n.S("滚动长截图", "Scrolling Capture"),
			Subtitle: i18n.S("框选可滚动区域，自动向下滚屏拼接成高清长图", "Select a scrollable region to auto-scroll and stitch a tall image"),
			Keywords: []string{"scroll", "long", "stitch", "长截图", "滚动截图", "拼接", "pureshot"},
			Command:  core.CmdCaptureScroll,
			Shortcut: sKey,
			Badge:    "PureShot",
			Icon:     pureui.IconScrollLong,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.StartScrollCapture()
				return nil
			},
		},
		{
			ID:       "pureshot.ocr",
			PluginID: PluginID,
			Title:    i18n.S("截图文字识别 (OCR)", "Capture & Extract Text (OCR)"),
			Subtitle: i18n.S("框选屏幕区域并识别提取文字，支持合并断行与复制", "Select a screen region to recognize and copy text locally"),
			Keywords: []string{"ocr", "text", "recognize", "scan", "文字识别", "提取文字", "识图", "pureshot"},
			Command:  core.CmdCaptureOCR,
			Shortcut: oKey,
			Badge:    "PureShot",
			Icon:     pureui.IconScanText,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.StartOCRCapture()
				return nil
			},
		},
		{
			ID:       "pureshot.pin",
			PluginID: PluginID,
			Title:    i18n.S("贴图剪贴板", "Pin Clipboard"),
			Subtitle: i18n.S("将最近剪贴板中的图片或文本悬浮置顶在桌面上", "Float recent clipboard image or text as a sticky pin window"),
			Keywords: []string{"pin", "stick", "clipboard", "贴图", "置顶", "贴剪贴板"},
			Command:  core.CmdPinClipboard,
			Shortcut: pKey,
			Badge:    "PureShot",
			Icon:     pureui.IconLayers,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.PinClipboard()
				return nil
			},
		},
		{
			ID:       "pureshot.toggle_pins",
			PluginID: PluginID,
			Title:    i18n.S("显示/隐藏贴图", "Show / Hide Pins"),
			Subtitle: i18n.S("切换当前所有桌面悬浮贴图的可见状态", "Toggle visibility of all floating desktop pins"),
			Keywords: []string{"hide", "show", "pins", "隐藏贴图", "显示贴图"},
			Command:  core.CmdTogglePins,
			Shortcut: tKey,
			Badge:    "PureShot",
			Icon:     pureui.IconEye,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.TogglePins()
				return nil
			},
		},
	}
}

func (p *Plugin) Matchers() []purekit.Matcher {
	return []purekit.Matcher{shotMatcher{plugin: p}}
}

type shotMatcher struct {
	plugin *Plugin
}

func (m shotMatcher) ID() string    { return "pureshot.matcher" }
func (m shotMatcher) Title() string { return i18n.S("PureShot 贴图匹配", "PureShot Pin Match") }

func isPinImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".jpe", ".jfif", ".bmp", ".gif", ".webp", ".tif", ".tiff", ".ico":
		return true
	}
	return false
}

func (m shotMatcher) Match(ctx purekit.MatchContext) []purekit.MatchResult {
	var results []purekit.MatchResult

	for _, f := range ctx.SelectedFiles {
		raw := strings.TrimSpace(strings.Trim(f, `"`))
		if raw == "" || !isPinImagePath(raw) {
			continue
		}
		if st, err := os.Stat(raw); err == nil && !st.IsDir() {
			path := raw
			results = append(results, purekit.MatchResult{
				FeatureID: "pureshot.pin_file",
				PluginID:  PluginID,
				Title:     i18n.S("用 PureShot 贴图显示", "Pin with PureShot"),
				Subtitle:  path,
				Score:     74,
				Badge:     "PureShot",
				Icon:      pureui.IconPin,
				Input:     purekit.ActionInput{Files: []string{path}, Source: "matcher"},
				Execute: func(_ context.Context) error {
					if img, err := decodeImageFile(path); err == nil && img != nil {
						m.plugin.ShowPinImage(img)
					}
					return nil
				},
			})
			break
		}
	}

	if ctx.Clipboard != nil && !ctx.Clipboard.IsEmpty() && matchesPinKeywords(ctx.Query) {
		clip := ctx.Clipboard
		if len(clip.ImagePNG) > 0 || len(clip.Files) > 0 ||
			strings.TrimSpace(clip.Text) != "" || clip.HTML != "" || clip.RTF != "" {
			sub := core.PreviewOf(clip)
			results = append(results, purekit.MatchResult{
				FeatureID: "pureshot.pin",
				PluginID:  PluginID,
				Title:     i18n.S("将剪贴板内容贴到桌面", "Pin Clipboard Content to Screen"),
				Subtitle:  sub,
				Score:     78,
				Badge:     "PureShot",
				Icon:      pureui.IconPin,
				Input:     purekit.ActionInput{Clipboard: clip, Source: "matcher"},
				Execute: func(_ context.Context) error {
					if res, ok := resolvePinFromContent(clip); ok {
						if res.img != nil {
							m.plugin.ShowPinImage(res.img)
						} else {
							m.plugin.ShowPinText(res.text)
						}
					}
					return nil
				},
			})
		}
	}
	return results
}

func matchesPinKeywords(query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	for _, kw := range []string{"pin", "stick", "shot", "贴图", "置顶", "剪贴板", "pureshot"} {
		if strings.Contains(kw, q) || strings.Contains(q, kw) {
			return true
		}
	}
	return false
}

func (p *Plugin) Hotkeys() []purekit.HotkeySpec {
	return []purekit.HotkeySpec{
		{
			ID:             "pureshot.region",
			Command:        core.CmdCaptureRegion,
			Label:          i18n.S("区域截图", "Region Capture"),
			DefaultGesture: "F1",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.CaptureRegion
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.CaptureRegion = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.StartRegionCapture,
		},
		{
			ID:             "pureshot.monitor",
			Command:        core.CmdCaptureMonitor,
			Label:          i18n.S("截取当前显示器", "Capture Monitor"),
			DefaultGesture: "Ctrl+F1",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.CaptureMonitor
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.CaptureMonitor = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.CaptureWholeScreen,
		},
		{
			ID:             "pureshot.scroll",
			Command:        core.CmdCaptureScroll,
			Label:          i18n.S("滚动长截图", "Scrolling Capture"),
			DefaultGesture: "",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.CaptureScroll
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.CaptureScroll = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.StartScrollCapture,
		},
		{
			ID:             "pureshot.ocr",
			Command:        core.CmdCaptureOCR,
			Label:          i18n.S("截图文字识别 (OCR)", "Capture Text (OCR)"),
			DefaultGesture: "",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.CaptureOCR
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.CaptureOCR = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.StartOCRCapture,
		},
		{
			ID:             "pureshot.pin",
			Command:        core.CmdPinClipboard,
			Label:          i18n.S("贴图剪贴板", "Pin Clipboard"),
			DefaultGesture: "Alt+F3",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.PinClipboard
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.PinClipboard = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.PinClipboard,
		},
		{
			ID:             "pureshot.toggle_pins",
			Command:        core.CmdTogglePins,
			Label:          i18n.S("显示/隐藏贴图", "Show / Hide Pins"),
			DefaultGesture: "Ctrl+Alt+X",
			CurrentGesture: func() string {
				if p.host == nil {
					return ""
				}
				return p.host.HostConfig().Hotkeys.TogglePins
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.TogglePins = g
				return p.host.SaveHostConfig(hc)
			},
			Callback: p.TogglePins,
		},
	}
}

func (p *Plugin) TrayItems() []purekit.TrayItemSpec {
	var rKey, mKey, sKey, oKey, pKey, tKey string
	if p.host != nil {
		hk := p.host.HostConfig().Hotkeys
		rKey = hk.CaptureRegion
		mKey = hk.CaptureMonitor
		sKey = hk.CaptureScroll
		oKey = hk.CaptureOCR
		pKey = hk.PinClipboard
		tKey = hk.TogglePins
	}
	pinCount := len(p.pins)
	passthroughCount := p.passthroughPinCount()
	pinLabel := i18n.S("显示贴图", "Show Pins")
	if pinCount > 0 {
		pinLabel = i18n.F("显示贴图 (%d)", "Show Pins (%d)", pinCount)
	}
	ptLabel := i18n.S("贴图鼠标穿透", "Pin Click-Through")
	if passthroughCount > 0 && passthroughCount < pinCount {
		ptLabel = i18n.F("贴图鼠标穿透 (%d/%d)", "Pin Click-Through (%d/%d)", passthroughCount, pinCount)
	}
	return []purekit.TrayItemSpec{
		{
			ID:          "pureshot.region",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("区域截图", "Region Capture"),
			Accelerator: rKey,
			Command:     core.CmdCaptureRegion,
			OnClick:     p.StartRegionCapture,
		},
		{
			ID:          "pureshot.monitor",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("截取当前显示器", "Capture Monitor"),
			Accelerator: mKey,
			Command:     core.CmdCaptureMonitor,
			OnClick:     p.CaptureWholeScreen,
		},
		{
			ID:          "pureshot.scroll",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("滚动长截图", "Scrolling Capture"),
			Accelerator: sKey,
			Command:     core.CmdCaptureScroll,
			OnClick:     p.StartScrollCapture,
		},
		{
			ID:          "pureshot.ocr",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("截图文字识别 (OCR)", "Capture Text (OCR)"),
			Accelerator: oKey,
			Command:     core.CmdCaptureOCR,
			OnClick:     p.StartOCRCapture,
		},
		{
			ID:          "pureshot.pin",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("贴图剪贴板", "Pin Clipboard"),
			Accelerator: pKey,
			Command:     core.CmdPinClipboard,
			OnClick:     p.PinClipboard,
		},
		{
			ID:          "pureshot.show_pins",
			Section:     purekit.TraySectionToggle,
			Kind:        purekit.TrayItemCheckbox,
			Label:       pinLabel,
			Accelerator: tKey,
			Checked:     pinCount > 0 && !p.pinsHidden,
			Disabled:    pinCount == 0,
			Command:     core.CmdTogglePins,
			OnClick:     p.TogglePins,
		},
		{
			ID:       "pureshot.passthrough_pins",
			Section:  purekit.TraySectionToggle,
			Kind:     purekit.TrayItemCheckbox,
			Label:    ptLabel,
			Checked:  passthroughCount > 0,
			Disabled: pinCount == 0,
			Command:  core.CmdTogglePinsPassthrough,
			OnClick:  p.togglePinsPassthrough,
		},
	}
}

func (p *Plugin) togglePinsPassthrough() {
	if len(p.pins) == 0 {
		return
	}
	next := p.passthroughPinCount() == 0
	p.SetPinsPassthrough(next)
	if !p.headless() {
		if next {
			p.notify(i18n.S("贴图鼠标穿透已开启", "Pin Click-Through Enabled"), i18n.S("贴图将忽略鼠标点击，可在托盘菜单取消勾选恢复。", "Pins will ignore mouse clicks; uncheck in tray menu to restore."))
		} else {
			p.notify(i18n.S("贴图鼠标穿透已关闭", "Pin Click-Through Disabled"), i18n.S("现在可以拖动、缩放或关闭贴图了。", "Pins can now be dragged, zoomed, or closed."))
		}
	}
}

func (p *Plugin) CLICommands() []purekit.CLICommandSpec {
	return []purekit.CLICommandSpec{
		{Command: core.CmdCaptureRegion, Execute: func([]string) { p.StartRegionCapture() }},
		{Command: core.CmdCaptureMonitor, Execute: func([]string) { p.CaptureWholeScreen() }},
		{Command: core.CmdCaptureScroll, Execute: func([]string) { p.StartScrollCapture() }},
		{Command: core.CmdCaptureOCR, Execute: func([]string) { p.StartOCRCapture() }},
		{Command: core.CmdPinClipboard, Execute: func([]string) { p.PinClipboard() }},
		{Command: core.CmdTogglePins, Execute: func([]string) { p.TogglePins() }},
		{
			Command: core.CmdPinsClickable,
			Execute: func([]string) {
				p.SetPinsPassthrough(false)
				if !p.headless() {
					p.notify(i18n.S("贴图鼠标穿透已关闭", "Pin Click-Through Disabled"), i18n.S("现在可以拖动、缩放或关闭贴图了。", "Pins can now be dragged, zoomed, or closed."))
				}
			},
		},
		{
			Command: core.CmdTogglePinsPassthrough,
			Execute: func([]string) { p.togglePinsPassthrough() },
		},
	}
}

func (p *Plugin) SettingsTab() *purekit.SettingsTab {
	return &purekit.SettingsTab{
		ID:       PluginID,
		Title:    i18n.S("PureShot · 截图贴图", "PureShot · Capture"),
		Subtitle: "",
		Icon:     pureui.IconCrop,
		Order:    10,
		NewView: func(host purekit.Host) purekit.SettingsTabView {
			return newSettingsTabView(p, host)
		},
	}
}
