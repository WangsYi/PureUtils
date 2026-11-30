package pureshot

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/pureshot/annotate"
	"pureutils/plugins/pureshot/scroll"
)

const (
	scrollHUDWidthDIP  = 280
	scrollHUDHeightDIP = 368
	scrollPreviewW     = 256
	scrollPreviewH     = 176
)

type scrollState int

const (
	scrollStateAuto scrollState = iota
	scrollStateManual
	scrollStateBottom
	scrollStateMaxHeight
)

type scrollSession struct {
	plugin   *Plugin
	rect     core.RectI
	scale    float64
	cfg      config.ScrollConfig
	stitcher *scroll.Stitcher

	win         *mygo.Window
	thumbBitmap *ui.Bitmap

	mu          sync.Mutex
	state       scrollState
	totalW      int
	totalH      int
	frameCount  int
	statusNote  string
	finished    bool
	closed      bool
	stopCh      chan struct{}
	stopOnce    sync.Once
	uiSyncQueued atomic.Bool
}

// StartScrollCapture opens the region selection overlay directly in scrolling-capture
// pick mode so dragging/clicking any region immediately begins scrolling stitching.
func (a *Plugin) StartScrollCapture() {
	if a.scrollSess != nil {
		if a.scrollSess.win != nil {
			a.scrollSess.win.ShowInactive()
		}
		return
	}
	a.startRegionCaptureWithMode(pickModeScroll)
}

// StartScrollCaptureForRect begins an interactive scrolling long screenshot inside rect.
func (a *Plugin) StartScrollCaptureForRect(rect core.RectI) {
	if rect.W < 60 || rect.H < 80 {
		if !a.headless() {
			a.notify(i18n.S("滚动区域太小", "Scroll Region Too Small"), i18n.S("请至少框选 60×80 像素的可滚动区域。", "Select at least a 60×80 px scrollable area."))
		}
		return
	}
	if a.scrollSess != nil {
		return
	}

	cfg := a.Config().Scroll
	opts := scroll.DefaultOptions()
	if cfg.MaxHeightPx > 0 {
		opts.MaxHeight = cfg.MaxHeightPx
	}

	initState := scrollStateAuto
	if !cfg.AutoScroll {
		initState = scrollStateManual
	}

	blank := makePreviewCanvas(nil)
	s := &scrollSession{
		plugin:      a,
		rect:        rect,
		scale:       1,
		cfg:         cfg,
		stitcher:    scroll.NewStitcher(opts),
		thumbBitmap: ui.NewBitmap(blank),
		state:       initState,
		totalW:      rect.W,
		totalH:      rect.H,
		stopCh:      make(chan struct{}),
	}

	if a.headless() {
		a.scrollSess = s
		a.scrollActive.Store(true)
		return
	}

	_ = platform.EnsurePerMonitorV2()
	mon, err := platform.MonitorForRect(rect)
	if err == nil && mon.Scale > 0 {
		s.scale = mon.Scale
	}

	hudPhysBounds := computeScrollHUDPhysicalBounds(rect, mon, s.scale)
	initX := int(math.Round(float64(hudPhysBounds.X) / s.scale))
	initY := int(math.Round(float64(hudPhysBounds.Y) / s.scale))

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             i18n.S("滚动长截图", "Scrolling Capture"),
		Width:             scrollHUDWidthDIP,
		Height:            scrollHUDHeightDIP,
		X:                 initX,
		Y:                 initY,
		Hidden:            true,
		Frameless:         true,
		Panel:             true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		CornerRadius:      12,
		BackgroundColor:   "#0E1118",
		Content:           ui.View(s.view),
	})
	s.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		s.signalStop()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		if a.scrollSess == s {
			a.scrollSess = nil
			a.scrollActive.Store(false)
			if a.host != nil {
				a.host.SetGlobalHookSuppressed("pureshot:scroll", false)
			}
		}
		a.notifyWindowClosed()
	})

	a.scrollSess = s
	a.scrollActive.Store(true)
	if a.host != nil {
		a.host.SetGlobalHookSuppressed("pureshot:scroll", true)
	}
	platform.SetWindowBoundsPhysical(platform.HWND(win.NativeHandle()), hudPhysBounds, true)
	_ = platform.SetWindowExcludeFromCapture(platform.HWND(win.NativeHandle()), true)
	win.ShowInactive()
	win.SetAlwaysOnTop(true)

	go s.captureLoop()
}

func computeScrollHUDPhysicalBounds(rect core.RectI, mon platform.Monitor, scale float64) core.RectI {
	if scale <= 0 {
		scale = 1
	}
	hudW := max(260, int(math.Round(float64(scrollHUDWidthDIP)*scale)))
	hudH := max(340, int(math.Round(float64(scrollHUDHeightDIP)*scale)))

	work := mon.Work
	if work.Empty() {
		work = mon.Bounds
	}
	if work.Empty() {
		return core.RectI{X: rect.X + rect.W + 12, Y: rect.Y, W: hudW, H: hudH}
	}

	const margin = 12
	var x, y int
	switch {
	case rect.X+rect.W+margin+hudW <= work.X+work.W:
		x = rect.X + rect.W + margin
		y = clampInt(rect.Y, work.Y+margin, max(work.Y+margin, work.Y+work.H-hudH-margin))
	case rect.X-margin-hudW >= work.X:
		x = rect.X - margin - hudW
		y = clampInt(rect.Y, work.Y+margin, max(work.Y+margin, work.Y+work.H-hudH-margin))
	case rect.Y+rect.H+margin+hudH <= work.Y+work.H:
		x = clampInt(rect.X+(rect.W-hudW)/2, work.X+margin, max(work.X+margin, work.X+work.W-hudW-margin))
		y = rect.Y + rect.H + margin
	case rect.Y-margin-hudH >= work.Y:
		x = clampInt(rect.X+(rect.W-hudW)/2, work.X+margin, max(work.X+margin, work.X+work.W-hudW-margin))
		y = rect.Y - margin - hudH
	default:
		x = max(work.X+margin, work.X+work.W-hudW-margin)
		y = max(work.Y+margin, work.Y+work.H-hudH-margin)
	}
	return core.RectI{X: x, Y: y, W: hudW, H: hudH}
}

func (s *scrollSession) signalStop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
}

func (s *scrollSession) captureLoop() {
	// Wait briefly for region overlay window teardown before grabbing the initial frame.
	if !s.sleepOrStop(140 * time.Millisecond) {
		return
	}

	cx := s.rect.X + s.rect.W/2
	cy := s.rect.Y + s.rect.H/2

	first, err := platform.CaptureRect(s.rect, false)
	if err != nil {
		mygo.RunOnMain(func() {
			if s.plugin != nil {
				s.plugin.notify(i18n.S("长截图失败", "Scrolling Capture Failed"), err.Error())
			}
			s.closeWindow()
		})
		return
	}
	s.ingestFrame(first)
	platform.FocusWindowAt(cx, cy)

	// Poll Esc quickly while stepping either auto-scroll or manual capture.
	const escPoll = 55 * time.Millisecond
	for {
		s.mu.Lock()
		st := s.state
		done := s.finished || s.closed
		s.mu.Unlock()
		if done {
			return
		}

		wait := 160 * time.Millisecond
		if st == scrollStateAuto {
			delayMs := s.cfg.StepDelayMs
			if delayMs < 120 {
				delayMs = 340
			}
			notches := s.cfg.StepNotches
			if notches < 1 {
				notches = 4
			}
			_ = platform.SendMouseWheelAt(cx, cy, -int32(notches*platform.WHEEL_DELTA))
			wait = time.Duration(delayMs) * time.Millisecond
		}

		elapsed := time.Duration(0)
		for elapsed < wait {
			if platform.IsKeyDown(platform.VK_ESCAPE) {
				mygo.RunOnMain(s.cancel)
				return
			}
			step := minDuration(escPoll, wait-elapsed)
			if !s.sleepOrStop(step) {
				return
			}
			elapsed += step
		}

		frame, capErr := platform.CaptureRect(s.rect, false)
		if capErr != nil {
			continue
		}
		s.ingestFrame(frame)
	}
}

func (s *scrollSession) sleepOrStop(d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.stopCh:
		return false
	case <-t.C:
		return true
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func (s *scrollSession) ingestFrame(frame *image.RGBA) {
	res := s.stitcher.AddFrame(frame)
	thumb := s.stitcher.PreviewThumbnail(scrollPreviewW, scrollPreviewH)
	canvas := makePreviewCanvas(thumb)

	s.mu.Lock()
	if s.closed || s.finished {
		s.mu.Unlock()
		return
	}
	s.totalW = s.stitcher.Width()
	s.totalH = res.TotalHeight
	s.frameCount = s.stitcher.FrameCount()

	switch res.Status {
	case scroll.StepAppended:
		s.statusNote = ""
	case scroll.StepUnchanged:
		if s.state == scrollStateAuto && s.stitcher.UnchangedCount() >= 3 {
			s.state = scrollStateBottom
			s.statusNote = i18n.S("已自动停在页面底部，可直接完成或手动微调", "Stopped at bottom; finish or scroll manually")
		}
	case scroll.StepMaxHeight:
		s.state = scrollStateMaxHeight
		s.statusNote = i18n.S("已达到最大拼接高度限制", "Reached maximum scroll height")
	case scroll.StepNoMatch:
		s.statusNote = i18n.S("滑动过快未对齐，可放慢或手动回滚一点", "Scrolled too fast; slow down slightly")
	}
	s.mu.Unlock()

	if s.win != nil && (s.plugin == nil || !s.plugin.headless()) && !s.uiSyncQueued.Swap(true) {
		mygo.RunOnMain(func() {
			s.uiSyncQueued.Store(false)
			if s.closed {
				return
			}
			if s.thumbBitmap != nil && canvas != nil {
				s.thumbBitmap.Update(canvas)
			}
			if s.win != nil {
				s.win.Invalidate()
			}
		})
	} else if s.thumbBitmap != nil && canvas != nil {
		s.thumbBitmap.Update(canvas)
	}
}

func makePreviewCanvas(thumb *image.RGBA) *image.RGBA {
	canvas := image.NewRGBA(image.Rect(0, 0, scrollPreviewW, scrollPreviewH))
	bg := color.RGBA{R: 18, G: 22, B: 32, A: 255}
	for i := 0; i < scrollPreviewW*scrollPreviewH; i++ {
		off := i * 4
		canvas.Pix[off+0] = bg.R
		canvas.Pix[off+1] = bg.G
		canvas.Pix[off+2] = bg.B
		canvas.Pix[off+3] = bg.A
	}
	if thumb == nil || thumb.Bounds().Empty() {
		return canvas
	}
	tw, th := thumb.Bounds().Dx(), thumb.Bounds().Dy()
	ox := max(0, (scrollPreviewW-tw)/2)
	oy := max(0, (scrollPreviewH-th)/2)
	maxY := min(th, scrollPreviewH-oy)
	maxX := min(tw, scrollPreviewW-ox)
	for y := 0; y < maxY; y++ {
		srcOff := y * thumb.Stride
		dstOff := (oy+y)*canvas.Stride + ox*4
		copy(canvas.Pix[dstOff:dstOff+maxX*4], thumb.Pix[srcOff:srcOff+maxX*4])
	}
	return canvas
}

func (s *scrollSession) togglePause() {
	s.mu.Lock()
	if s.state == scrollStateAuto {
		s.state = scrollStateManual
		s.statusNote = i18n.S("已暂停自动滚轮，可手动滚动区域继续拼接", "Auto-scroll paused; scroll manually to keep stitching")
	} else if s.state != scrollStateMaxHeight {
		s.state = scrollStateAuto
		s.statusNote = ""
	}
	s.mu.Unlock()
	if s.win != nil {
		s.win.Invalidate()
	}
}

func (s *scrollSession) cancel() {
	s.signalStop()
	s.closeWindow()
}

func (s *scrollSession) finish(target string) {
	s.mu.Lock()
	if s.finished || s.closed {
		s.mu.Unlock()
		return
	}
	s.finished = true
	s.mu.Unlock()

	s.signalStop()
	img := s.stitcher.Result()
	plug := s.plugin
	headless := plug == nil || plug.headless()
	s.closeWindow()

	if img == nil || plug == nil || plug.capture == nil {
		return
	}
	doc := annotate.NewDocument(img.Bounds().Dx(), img.Bounds().Dy())
	complete := func(res *ShotResult, err error) {
		if headless {
			return
		}
		if err != nil {
			plug.notify(i18n.S("长截图处理失败", "Scrolling Capture Failed"), err.Error())
			return
		}
		if res.ShouldPin && res.PinImage != nil {
			plug.ShowPinImage(res.PinImage)
			return
		}
		title := i18n.S("长截图已完成", "Scrolling Capture Done")
		body := fmt.Sprintf("%d × %d px", res.Width, res.Height)
		if res.Copied {
			body += i18n.S(" · 已复制到剪贴板", " · Copied to clipboard")
		}
		if res.SavedPath != "" {
			body += "\n" + res.SavedPath
		}
		plug.notify(title, body)
	}
	if headless {
		res, err := plug.capture.Complete(img, img.Bounds(), doc, target)
		complete(res, err)
		return
	}
	go func() {
		res, err := plug.capture.Complete(img, img.Bounds(), doc, target)
		mygo.RunOnMain(func() { complete(res, err) })
	}()
}

func (s *scrollSession) closeWindow() {
	s.signalStop()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	w := s.win
	s.mu.Unlock()
	if w == nil && s.plugin != nil && s.plugin.scrollSess == s {
		s.plugin.scrollSess = nil
		s.plugin.scrollActive.Store(false)
	}
	if w != nil {
		w.Close()
	}
}

func (s *scrollSession) view(c *ui.Context) {
	s.mu.Lock()
	st := s.state
	w, h, n := s.totalW, s.totalH, s.frameCount
	note := s.statusNote
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}

	pal := applyDarkOverlayTheme(c)
	badgeText, dotCol := scrollStateMeta(st, pal)

	root := ui.Column(c).Fill().Padding(12).Gap(8).
		Background(ui.RGBA(14, 17, 24, 0.96)).
		Border(1, pal.HudBorder).
		Radius(12)

	root.Children(func() {
		// Header bar: dot + title + state pill (draggable region)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).DragWindow().Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
			ui.Text(c, i18n.S("滚动长截图", "Scrolling")).FontSize(12).FontWeight(600).SingleLine().TextColor(pal.HudText)
			ui.Spacer(c)
			ui.Row(c).Padding(2, 7).Radius(999).Background(pal.HudWell).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, badgeText).FontSize(10).FontWeight(600).SingleLine().TextColor(dotCol)
			})
		})

		// Dimensions & frame telemetry
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d × %d px", w, h)).FontSize(11).FontWeight(500).SingleLine().TextColor(pal.HudText)
			ui.Spacer(c)
			ui.Text(c, i18n.F("%d 帧", "%d frames", n)).FontSize(10.5).SingleLine().TextColor(pal.HudMuted)
		})

		// Live preview canvas
		ui.Box(c).FillWidth().Height(scrollPreviewH).Radius(8).Clip().
			Background(ui.RGB(18, 22, 32)).
			Border(1, ui.RGBA(255, 255, 255, 0.12)).
			Draw(func(p *ui.Painter, r ui.Rect) {
				if s.thumbBitmap != nil {
					p.Image(s.thumbBitmap, r, ui.Contain)
				}
			})

		if note != "" {
			ui.Text(c, note).FontSize(10).SingleLine().TextColor(pal.Warning)
		} else {
			ui.Text(c, i18n.S("Esc 取消 · 可随时手动滚轮微调", "Esc cancel · Scroll manually anytime")).
				FontSize(10).SingleLine().TextColor(pal.HudMuted)
		}

		// Row 1: Pause/Resume + Copy + Save + Pin
		pauseLabel := i18n.S("暂停", "Pause")
		pauseIcon := pureui.IconPause
		if st == scrollStateManual {
			pauseLabel = i18n.S("自动", "Auto")
			pauseIcon = pureui.IconPlay
		}
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			scrollPillBtn(c, pauseIcon, pauseLabel, pal, false, st == scrollStateMaxHeight, s.togglePause).Grow(1)
			scrollPillBtn(c, pureui.IconCopy, i18n.S("复制", "Copy"), pal, false, false, func() { s.finish("copy") }).Grow(1)
			scrollPillBtn(c, pureui.IconSave, i18n.S("保存", "Save"), pal, false, false, func() { s.finish("save") }).Grow(1)
			scrollPillBtn(c, pureui.IconPin, i18n.S("贴图", "Pin"), pal, false, false, func() { s.finish("pin") }).Grow(1)
		})

		// Row 2: Done (Primary) + Cancel (Danger)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			doneBtn := ui.ButtonBase(c).Height(28).Grow(1).Padding(0, 10).Radius(8).Gap(5).Center().
				Label(i18n.S("完成", "Done"))
			if doneBtn.Pressed() {
				doneBtn.Background(pal.AccentPressed)
			} else if doneBtn.Hovered() {
				doneBtn.Gradient(pal.AccentHover, pal.Accent, 135)
			} else {
				doneBtn.Gradient(pal.Accent, pal.AccentEnd, 135)
			}
			doneBtn.Children(func() {
				ui.Icon(c, pureui.IconCheck).Size(12, 12).TextColor(pal.AccentText)
				ui.Text(c, i18n.S("完成截图", "Finish")).FontSize(11).FontWeight(600).SingleLine().TextColor(pal.AccentText)
			})
			doneBtn.OnClick(func() { s.finish("done") })

			scrollPillBtn(c, pureui.IconClose, i18n.S("取消", "Cancel"), pal, true, false, s.cancel)
		})
	})
}

func scrollStateMeta(st scrollState, pal pureui.Palette) (string, ui.Color) {
	switch st {
	case scrollStateAuto:
		return i18n.S("自动滚动", "Auto"), pal.Success
	case scrollStateManual:
		return i18n.S("手动滚动", "Manual"), pal.AccentHover
	case scrollStateBottom:
		return i18n.S("已触底", "Bottom"), pal.Success
	case scrollStateMaxHeight:
		return i18n.S("已达上限", "Max"), pal.Warning
	default:
		return i18n.S("准备中", "Ready"), pal.HudMuted
	}
}

func scrollPillBtn(c *ui.Context, icon *ui.SVG, label string, pal pureui.Palette, danger, disabled bool, fn func()) ui.Element {
	b := ui.ButtonBase(c).Height(26).Padding(0, 7).Radius(7).Gap(4).Center().Label(label)
	bg := pal.HudWell
	fg := pal.HudText
	switch {
	case disabled:
		fg = pal.HudMuted
	case danger && b.Pressed():
		bg = pal.Danger.Alpha(0.32)
		fg = ui.RGB(254, 180, 180)
	case danger && b.Hovered():
		bg = pal.Danger.Alpha(0.22)
		fg = ui.RGB(254, 165, 165)
	case b.Pressed():
		bg = ui.RGBA(255, 255, 255, 0.20)
	case b.Hovered():
		bg = ui.RGBA(255, 255, 255, 0.14)
	}
	b.Background(bg)
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(11, 11).TextColor(fg)
		}
		ui.Text(c, label).FontSize(10.5).FontWeight(500).SingleLine().TextColor(fg)
	})
	if !disabled && fn != nil {
		b.OnClick(fn)
	}
	return b
}
