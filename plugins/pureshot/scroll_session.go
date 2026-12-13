package pureshot

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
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
	stitchMu sync.Mutex
	stitcher *scroll.Stitcher

	win          *mygo.Window
	thumbMu      sync.Mutex
	thumbBitmap  *ui.Bitmap
	pendingThumb *image.RGBA

	mu           sync.Mutex
	state        scrollState
	totalW       int
	totalH       int
	frameCount   int
	statusNote   string
	finished     bool
	closed       bool
	stopCh       chan struct{}
	stopOnce     sync.Once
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
			a.notifyRich(purekit.Notification{
				Title: i18n.S("滚动区域太小", "Scroll Region Too Small"),
				Body:  i18n.S("请至少框选 60×80 像素的可滚动区域。", "Select at least a 60×80 px scrollable area."),
				Kind:  purekit.NotifyWarning,
				Icon:  pureui.IconScrollLong,
			})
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
		Transparent:       true,
		Vibrancy:          mygo.VibrancyMica,
		Frameless:         true,
		Panel:             true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		CornerRadius:      12,
		BackgroundColor:   "#00000000",
		Content:           ui.View(s.view),
	})
	s.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		s.signalStop()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.releaseBuffers()
		if a.scrollSess == s {
			a.scrollSess = nil
			a.scrollActive.Store(false)
			if a.host != nil {
				a.host.SetGlobalHookSuppressed("pureshot:scroll", false)
			}
		}
		a.schedulePostCaptureTrim()
		a.notifyWindowClosed()
	})

	a.scrollSess = s
	a.scrollActive.Store(true)
	if a.host != nil {
		a.host.SetGlobalHookSuppressed("pureshot:scroll", true)
	}
	hwnd := platform.HWND(win.NativeHandle())
	platform.SetWindowBoundsPhysical(hwnd, hudPhysBounds, true)
	_ = platform.SetWindowExcludeFromCapture(hwnd, true)
	win.ShowInactive()
	_ = platform.SetWindowExcludeFromCapture(hwnd, true)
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

func (s *scrollSession) setStatusNote(note string) {
	s.mu.Lock()
	changed := !s.closed && !s.finished && s.statusNote != note
	if changed {
		s.statusNote = note
	}
	s.mu.Unlock()
	if changed && s.win != nil && (s.plugin == nil || !s.plugin.headless()) {
		mygo.RunOnMain(func() {
			if !s.closed && s.win != nil {
				s.win.Invalidate()
			}
		})
	}
}

func (s *scrollSession) isCursorOverHUD() bool {
	if s.win == nil || (s.plugin != nil && s.plugin.headless()) {
		return false
	}
	pos, err := platform.CursorPosition()
	if err != nil {
		return false
	}
	hudRect, ok := platform.WindowBounds(platform.HWND(s.win.NativeHandle()))
	if !ok || hudRect.Empty() {
		return false
	}
	const margin = 10
	px, py := int(math.Round(pos.X)), int(math.Round(pos.Y))
	return px >= hudRect.X-margin && px <= hudRect.X+hudRect.W+margin &&
		py >= hudRect.Y-margin && py <= hudRect.Y+hudRect.H+margin
}

func (s *scrollSession) initialWheelDelta() int {
	notches := s.cfg.StepNotches
	if notches < 1 {
		notches = 4
	}
	switch {
	case s.rect.H < 420:
		notches = min(notches, 2)
	case s.rect.H < 750:
		notches = min(notches, 3)
	}
	return notches * platform.WHEEL_DELTA
}

func (s *scrollSession) sendWheelStep(cx, cy, wheelDelta int, lastCursor *core.Point, hasLastCursor *bool) bool {
	pos, err := platform.CursorPosition()
	if err != nil {
		_ = platform.SendMouseWheelAt(cx, cy, int32(wheelDelta))
		return true
	}

	// If user is actively moving the pointer, pause this tick instead of fighting them.
	if *hasLastCursor {
		dx := pos.X - lastCursor.X
		dy := pos.Y - lastCursor.Y
		if math.Hypot(dx, dy) > 8 {
			*lastCursor = pos
			return false
		}
	}
	*lastCursor = pos
	*hasLastCursor = true

	px, py := int(math.Round(pos.X)), int(math.Round(pos.Y))
	if px >= s.rect.X+2 && px < s.rect.X+s.rect.W-2 && py >= s.rect.Y+2 && py < s.rect.Y+s.rect.H-2 {
		_ = platform.SendMouseWheel(int32(wheelDelta))
		return true
	}

	_ = platform.SendMouseWheelAt(cx, cy, int32(wheelDelta))
	*lastCursor = core.Point{X: float64(cx), Y: float64(cy)}
	return true
}

func (s *scrollSession) captureLoop() {
	// Wait for region overlay window teardown before focusing and grabbing Frame 1.
	if !s.sleepOrStop(200 * time.Millisecond) {
		return
	}

	cx := s.rect.X + s.rect.W/2
	cy := s.rect.Y + s.rect.H/2
	platform.FocusWindowAt(cx, cy)
	if !s.sleepOrStop(90 * time.Millisecond) {
		return
	}

	first, err := platform.CaptureRect(s.rect, false)
	if err != nil {
		mygo.RunOnMain(func() {
			if s.plugin != nil {
				s.plugin.notifyRich(purekit.Notification{
					Title: i18n.S("长截图失败", "Scrolling Capture Failed"),
					Body:  err.Error(),
					Kind:  purekit.NotifyError,
					Icon:  pureui.IconScrollLong,
				})
			}
			s.closeWindow()
		})
		return
	}
	s.ingestFrame(first)
	lastScreen := first

	curDelta := s.initialWheelDelta()
	delayMs := s.cfg.StepDelayMs
	if delayMs < 120 {
		delayMs = 340
	}
	baseWait := time.Duration(delayMs) * time.Millisecond

	var (
		lastCursor      core.Point
		hasLastCursor   bool
		overshootRetry  int
		noMatchRun      int
		pausedHovering  bool
		manualCandidate *image.RGBA
	)

	for {
		s.mu.Lock()
		st := s.state
		done := s.finished || s.closed
		s.mu.Unlock()
		if done {
			return
		}

		if platform.IsKeyDown(platform.VK_ESCAPE) {
			mygo.RunOnMain(s.cancel)
			return
		}

		if st != scrollStateAuto {
			if !s.sleepOrStop(110 * time.Millisecond) {
				return
			}
			if platform.IsKeyDown(platform.VK_ESCAPE) {
				mygo.RunOnMain(s.cancel)
				return
			}
			probe, capErr := platform.CaptureRect(s.rect, false)
			if capErr != nil {
				continue
			}
			if lastScreen != nil && scroll.FramesNearlyEqual(lastScreen, probe) {
				manualCandidate = nil
				continue
			}
			if manualCandidate == nil || !scroll.FramesNearlyEqual(manualCandidate, probe) {
				manualCandidate = probe
				continue
			}
			manualCandidate = nil
			lastScreen = probe
			s.ingestFrame(probe)
			continue
		}

		if s.isCursorOverHUD() {
			pausedHovering = true
			s.setStatusNote(i18n.S("鼠标位于控制栏，已暂停自动滚动", "Paused while hovering controls"))
			if !s.sleepOrStop(120 * time.Millisecond) {
				return
			}
			continue
		}
		if pausedHovering {
			pausedHovering = false
			s.setStatusNote("")
		}

		if !s.sendWheelStep(cx, cy, -curDelta, &lastCursor, &hasLastCursor) {
			if !s.sleepOrStop(140 * time.Millisecond) {
				return
			}
			continue
		}

		frame, ok := s.captureSettledFrame(lastScreen, baseWait)
		if !ok {
			return
		}
		lastScreen = frame
		res := s.ingestFrameWithResult(frame)

		switch res.Status {
		case scroll.StepAppended:
			overshootRetry = 0
			noMatchRun = 0
		case scroll.StepNoMatch:
			noMatchRun++
			if overshootRetry < 2 && curDelta > 60 {
				overshootRetry++
				curDelta = max(60, curDelta/2)
				s.sendWheelStep(cx, cy, +curDelta, &lastCursor, &hasLastCursor)
				backFrame, backOk := s.captureSettledFrame(lastScreen, baseWait)
				if !backOk {
					return
				}
				lastScreen = backFrame
				backRes := s.ingestFrameWithResult(backFrame)
				if backRes.Status == scroll.StepAppended {
					overshootRetry = 0
					noMatchRun = 0
					continue
				}
			}
			if noMatchRun >= 3 {
				s.mu.Lock()
				if !s.closed && !s.finished {
					s.state = scrollStateManual
					s.statusNote = i18n.S("自动对齐失败，已切为手动滚动模式", "Alignment failed; switched to manual scroll")
				}
				s.mu.Unlock()
				if s.win != nil {
					mygo.RunOnMain(func() {
						if !s.closed && s.win != nil {
							s.win.Invalidate()
						}
					})
				}
			}
		default:
			noMatchRun = 0
		}
	}
}

func (s *scrollSession) captureSettledFrame(prevRef *image.RGBA, baseWait time.Duration) (*image.RGBA, bool) {
	initialWait := minDuration(baseWait, 160*time.Millisecond)
	if !s.sleepWithEsc(initialWait) {
		return nil, false
	}

	maxTotal := maxDuration(baseWait+260*time.Millisecond, 700*time.Millisecond)
	elapsed := initialWait
	var prevProbe *image.RGBA

	for {
		frame, err := platform.CaptureRect(s.rect, false)
		if err == nil && frame != nil {
			if prevProbe != nil && scroll.FramesNearlyEqual(prevProbe, frame) {
				if prevRef == nil || !scroll.FramesNearlyEqual(prevRef, frame) || elapsed >= maxDuration(baseWait, 280*time.Millisecond) {
					return frame, true
				}
			}
			prevProbe = frame
		}

		if elapsed >= maxTotal {
			if prevProbe != nil {
				return prevProbe, true
			}
			frame, err := platform.CaptureRect(s.rect, false)
			if err == nil && frame != nil {
				return frame, true
			}
			return prevRef, prevRef != nil
		}

		step := minDuration(75*time.Millisecond, maxTotal-elapsed)
		if !s.sleepWithEsc(step) {
			return nil, false
		}
		elapsed += step
	}
}

func (s *scrollSession) sleepWithEsc(d time.Duration) bool {
	const escPoll = 50 * time.Millisecond
	rem := d
	for rem > 0 {
		if platform.IsKeyDown(platform.VK_ESCAPE) {
			mygo.RunOnMain(s.cancel)
			return false
		}
		step := minDuration(escPoll, rem)
		if !s.sleepOrStop(step) {
			return false
		}
		rem -= step
	}
	return true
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

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func (s *scrollSession) ingestFrame(frame *image.RGBA) {
	_ = s.ingestFrameWithResult(frame)
}

func (s *scrollSession) ingestFrameWithResult(frame *image.RGBA) scroll.StepResult {
	s.stitchMu.Lock()
	if s.stitcher == nil {
		s.stitchMu.Unlock()
		return scroll.StepResult{}
	}
	res := s.stitcher.AddFrame(frame)
	thumb := s.stitcher.PreviewThumbnail(scrollPreviewW, scrollPreviewH)
	totalW := s.stitcher.Width()
	frameCnt := s.stitcher.FrameCount()
	unchangedCnt := s.stitcher.UnchangedCount()
	s.stitchMu.Unlock()

	canvas := makePreviewCanvas(thumb)
	headless := s.plugin == nil || s.plugin.headless()

	s.mu.Lock()
	if s.closed || s.finished {
		s.mu.Unlock()
		return res
	}
	s.totalW = totalW
	s.totalH = res.TotalHeight
	s.frameCount = frameCnt
	s.pendingThumb = canvas

	switch res.Status {
	case scroll.StepAppended:
		s.statusNote = ""
	case scroll.StepUnchanged:
		if s.state == scrollStateAuto && unchangedCnt >= 3 {
			s.state = scrollStateBottom
			s.statusNote = i18n.S("已停在页面底部，可完成或手动滚动", "At page bottom; finish or scroll manually")
		}
	case scroll.StepMaxHeight:
		s.state = scrollStateMaxHeight
		s.statusNote = i18n.S("已达到最大拼接高度限制", "Reached maximum scroll height")
	case scroll.StepNoMatch:
		s.statusNote = i18n.S("滑动较快未对齐，正在微调回滚", "Scroll jump too large; adjusting")
	}
	s.mu.Unlock()

	if s.win != nil && !headless {
		if !s.uiSyncQueued.Swap(true) {
			mygo.RunOnMain(func() {
				s.uiSyncQueued.Store(false)
				if s.closed {
					return
				}
				s.mu.Lock()
				nextThumb := s.pendingThumb
				s.pendingThumb = nil
				s.mu.Unlock()
				if nextThumb != nil {
					s.thumbMu.Lock()
					if s.thumbBitmap != nil {
						s.thumbBitmap.Update(nextThumb)
					}
					s.thumbMu.Unlock()
				}
				if s.win != nil {
					s.win.Invalidate()
				}
			})
		}
	} else if canvas != nil {
		s.thumbMu.Lock()
		if s.thumbBitmap != nil {
			s.thumbBitmap.Update(canvas)
		}
		s.thumbMu.Unlock()
	}
	return res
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
		s.statusNote = i18n.S("已暂停自动滚轮，可手动滚动继续", "Auto-scroll paused; scroll manually")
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
	s.stitchMu.Lock()
	var (
		img                                *image.RGBA
		frameCnt, fixTop, fixBot, actX0, actX1 int
	)
	if s.stitcher != nil {
		img = s.stitcher.Result()
		frameCnt = s.stitcher.FrameCount()
		fixTop, fixBot = s.stitcher.FixedBands()
		actX0, actX1 = s.stitcher.ActiveSpan()
	}
	s.stitchMu.Unlock()

	plug := s.plugin
	headless := plug == nil || plug.headless()
	if plug != nil && plug.log() != nil && img != nil {
		plug.log().Infof("长截图完成: %dx%d frames=%d fixedTop=%d fixedBottom=%d activeX=%d..%d target=%s",
			img.Bounds().Dx(), img.Bounds().Dy(), frameCnt, fixTop, fixBot, actX0, actX1, target)
	}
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
			plug.notifyRich(purekit.Notification{
				Title: i18n.S("长截图处理失败", "Scrolling Capture Failed"),
				Body:  err.Error(),
				Kind:  purekit.NotifyError,
				Icon:  pureui.IconScrollLong,
			})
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
			body += " · " + filepath.Base(res.SavedPath)
		}
		plug.notifyRich(purekit.Notification{
			Title:    title,
			Body:     body,
			Kind:     purekit.NotifySuccess,
			Icon:     pureui.IconScrollLong,
			FilePath: res.SavedPath,
		})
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

func (s *scrollSession) releaseBuffers() {
	s.stitchMu.Lock()
	s.stitcher = nil
	s.stitchMu.Unlock()

	s.mu.Lock()
	s.pendingThumb = nil
	s.mu.Unlock()

	s.thumbMu.Lock()
	s.thumbBitmap = nil
	s.thumbMu.Unlock()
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
	s.releaseBuffers()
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

	pal := pureui.ApplyTheme(c)
	badgeText, dotCol := scrollStateMeta(st, pal)

	rootBg := pal.BgElevated
	if pal.Vibrant {
		rootBg = ui.Transparent
	}
	root := ui.Column(c).Fill().Padding(12).Gap(8).
		Background(rootBg).
		Border(1, pal.BorderStrong).
		InsetShadow(0, 1, 0, 0, pal.Specular).
		Radius(12).
		Clip()

	root.Children(func() {
		// Header bar: dot + title + state pill (draggable region)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).DragWindow().Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
			ui.Text(c, i18n.S("滚动长截图", "Scrolling")).FontSize(12).FontWeight(600).SingleLine().TextColor(pal.Text)
			ui.Spacer(c)
			ui.Row(c).Padding(2, 7).Radius(999).Background(pal.ControlBg).Border(1, pal.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, badgeText).FontSize(10).FontWeight(600).SingleLine().TextColor(dotCol)
			})
		})

		// Dimensions & frame telemetry
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d × %d px", w, h)).FontSize(11).FontWeight(500).SingleLine().TextColor(pal.Text)
			ui.Spacer(c)
			ui.Text(c, i18n.F("%d 帧", "%d frames", n)).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
		})

		// Live preview canvas
		ui.Box(c).FillWidth().Height(scrollPreviewH).Radius(8).Clip().
			Background(pal.BgInset).
			Border(1, pal.Border).
			Draw(func(p *ui.Painter, r ui.Rect) {
				s.thumbMu.Lock()
				if s.thumbBitmap != nil {
					p.Image(s.thumbBitmap, r, ui.Contain)
				}
				s.thumbMu.Unlock()
			})

		if note != "" {
			ui.Text(c, note).FontSize(10).SingleLine().Shrink(1).MinWidth(0).TextColor(pal.Warning)
		} else {
			ui.Text(c, i18n.S("Esc 取消 · 可随时手动滚轮微调", "Esc cancel · Scroll manually anytime")).
				FontSize(10).SingleLine().Shrink(1).MinWidth(0).TextColor(pal.TextMuted)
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
		return i18n.S("手动滚动", "Manual"), pal.Accent
	case scrollStateBottom:
		return i18n.S("已触底", "Bottom"), pal.Success
	case scrollStateMaxHeight:
		return i18n.S("已达上限", "Max"), pal.Warning
	default:
		return i18n.S("准备中", "Ready"), pal.TextMuted
	}
}

func scrollPillBtn(c *ui.Context, icon *ui.SVG, label string, pal pureui.Palette, danger, disabled bool, fn func()) ui.Element {
	b := ui.ButtonBase(c).Height(26).Padding(0, 7).Radius(7).Gap(4).Center().Label(label).
		Border(1, pal.Border).Transition(pureui.HoverTransition)
	bg := pal.ControlBg
	fg := pal.Text
	switch {
	case disabled:
		fg = pal.TextMuted
	case danger && b.Pressed():
		bg = pal.Danger.Alpha(0.28)
		fg = pal.Danger
		b.Border(1, pal.Danger.Alpha(0.5))
	case danger && b.Hovered():
		bg = pal.DangerSoft
		fg = pal.Danger
		b.Border(1, pal.Danger.Alpha(0.4))
	case b.Pressed():
		bg = pal.CardActive
	case b.Hovered():
		bg = pal.CardHover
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
