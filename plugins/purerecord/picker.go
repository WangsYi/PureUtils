//go:build windows

package purerecord

import (
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purerecord/engine"
)

type pickerMode int

const (
	pickerModeRegion pickerMode = iota
	pickerModeWindow
)

type pickerSession struct {
	plugin   *Plugin
	win      *mygo.Window
	frame    *image.RGBA
	monitor  platform.Monitor
	monitors []platform.Monitor
	display  mygo.Display

	backdrop           *ui.Bitmap
	dimmedBackdrop     *ui.Bitmap
	contentW, contentH float64
	cursor             core.Point

	mode        pickerMode
	dragging    bool
	pressRaw    core.Point
	dragStart   core.Point
	dragCurrent core.Point

	windows       []platform.CapturableWindow
	hoveredWindow *platform.CapturableWindow
	status        string
	finishing     bool
	closed        bool

	openStart         time.Time
	firstPaintLogged  bool
	remoteMoveMu      sync.Mutex
	remoteLastPaintAt time.Time
	remoteFlushTimer  *time.Timer
}

const rdpPickerMoveFrameInterval = 33 * time.Millisecond

func (a *Plugin) openPicker(mode pickerMode) {
	if a.picker != nil {
		if a.picker.win != nil {
			a.picker.win.Focus()
		}
		return
	}
	if a.session != nil {
		if a.session.win != nil {
			a.session.win.ShowInactive()
		}
		return
	}
	if a.headless() {
		a.picker = &pickerSession{
			plugin:  a,
			mode:    mode,
			windows: a.listCapturableTargetWindows(),
		}
		a.pickerActive.Store(true)
		return
	}

	openStart := time.Now()
	engine.WarmupBackendAsync(a.Config().ExternalFFmpegPath, nil)

	_ = platform.EnsurePerMonitorV2()
	monitors, monErr := platform.Monitors()
	if monErr != nil || len(monitors) == 0 {
		mon, err := platform.MonitorAtCursor()
		if err != nil {
			return
		}
		monitors = []platform.Monitor{mon}
	}
	virtualBounds := platform.VirtualBounds()
	if virtualBounds.Empty() {
		virtualBounds = unionMonitorBounds(monitors)
	}
	curPos, curErr := platform.CursorPosition()
	activeMon := pickActiveMonitor(monitors, curPos, curErr == nil)
	if curErr != nil || !virtualBounds.Contains(image.Pt(int(curPos.X), int(curPos.Y))) {
		curPos = core.Point{
			X: float64(activeMon.Bounds.X) + float64(activeMon.Bounds.W)/2,
			Y: float64(activeMon.Bounds.Y) + float64(activeMon.Bounds.H)/2,
		}
	}
	monDur := time.Since(openStart)

	var (
		frame  *image.RGBA
		err    error
		capDur time.Duration
		capWG  sync.WaitGroup
	)
	capWG.Add(1)
	go func() {
		defer capWG.Done()
		t0 := time.Now()
		frame, err = platform.CaptureRect(virtualBounds, false)
		capDur = time.Since(t0)
	}()
	winEnumStart := time.Now()
	windows := a.listCapturableTargetWindows()
	winEnumDur := time.Since(winEnumStart)
	capWG.Wait()
	if err != nil {
		a.notifyRich(purekit.Notification{
			Title: i18n.S("启动录屏取景失败", "Failed to Start Recorder Picker"),
			Body:  err.Error(),
			Kind:  purekit.NotifyError,
			Icon:  pureui.IconVideoRec,
		})
		return
	}

	scale := activeMon.Scale
	if scale <= 0 {
		scale = 1
	}
	initX := int(math.Round(float64(virtualBounds.X) / scale))
	initY := int(math.Round(float64(virtualBounds.Y) / scale))
	initW := max(1, int(math.Round(float64(virtualBounds.W)/scale)))
	initH := max(1, int(math.Round(float64(virtualBounds.H)/scale)))

	virtualMon := activeMon
	virtualMon.Bounds = virtualBounds
	s := &pickerSession{
		plugin:    a,
		frame:     frame,
		monitor:   virtualMon,
		monitors:  monitors,
		display:   a.displayForMonitor(activeMon),
		backdrop:  ui.NewBitmap(frame),
		cursor:    curPos,
		mode:      mode,
		windows:   windows,
		contentW:  float64(initW),
		contentH:  float64(initH),
		openStart: openStart,
	}
	s.hoveredWindow = s.hitWindow(curPos)

	newWinStart := time.Now()
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             i18n.S("PureRecord 取景框", "PureRecord Picker"),
		Width:             initW,
		Height:            initH,
		X:                 initX,
		Y:                 initY,
		Hidden:            true,
		Frameless:         true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		DisableShadow:     true,
		BackgroundColor:   "#000000",
		Content:           ui.View(s.view),
	})
	newWinDur := time.Since(newWinStart)
	s.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		s.cancelRemoteFlush()
		s.closed = true
		if s.backdrop != nil {
			s.backdrop.ReleasePixels()
			s.backdrop = nil
		}
		if s.dimmedBackdrop != nil {
			s.dimmedBackdrop.ReleasePixels()
			s.dimmedBackdrop = nil
		}
		if a.picker == s {
			a.picker = nil
			a.pickerActive.Store(false)
			if a.host != nil {
				a.host.SetGlobalHookSuppressed("purerecord:picker", false)
			}
		}
		a.notifyWindowClosed()
	})

	a.picker = s
	a.pickerActive.Store(true)
	if a.host != nil {
		a.host.SetGlobalHookSuppressed("purerecord:picker", true)
	}
	showStart := time.Now()
	hwnd := platform.HWND(win.NativeHandle())
	if got, ok := platform.WindowRectPhysical(hwnd); !ok || got != virtualBounds {
		platform.SetWindowBoundsPhysical(hwnd, virtualBounds, true)
	}
	win.Show()
	if got, ok := platform.WindowRectPhysical(hwnd); !ok || got != virtualBounds {
		platform.SetWindowBoundsPhysical(hwnd, virtualBounds, true)
	}
	win.Focus()
	win.SetAlwaysOnTop(true)
	win.SetIgnoreMouseEvents(false)
	showDur := time.Since(showStart)
	totalDur := time.Since(openStart)
	a.mu.RLock()
	h := a.host
	a.mu.RUnlock()
	if h != nil {
		if l := h.Log(); l != nil {
			if totalDur >= 500*time.Millisecond {
				l.Warnf("purerecord picker slow ready in %v (mon=%v cap=%v winEnum=%v newWin=%v show=%v bounds=%dx%d windows=%d rdp=%v)",
					totalDur.Round(time.Millisecond), monDur.Round(time.Millisecond), capDur.Round(time.Millisecond),
					winEnumDur.Round(time.Millisecond), newWinDur.Round(time.Millisecond), showDur.Round(time.Millisecond),
					virtualBounds.W, virtualBounds.H, len(windows), platform.IsRemoteSession())
			} else {
				l.Infof("purerecord picker ready in %v (bounds=%dx%d, windows=%d, rdp=%v)",
					totalDur.Round(time.Millisecond), virtualBounds.W, virtualBounds.H, len(windows), platform.IsRemoteSession())
			}
		}
	}
}

func (a *Plugin) listCapturableTargetWindows() []platform.CapturableWindow {
	all := platform.ListCapturableWindows()
	selfPID := uint32(os.Getpid())
	out := make([]platform.CapturableWindow, 0, len(all))
	for _, w := range all {
		if w.PID == selfPID {
			continue
		}
		out = append(out, w)
	}
	return out
}

func (a *Plugin) displayForMonitor(m platform.Monitor) mygo.Display {
	for _, d := range mygo.Screen.Displays() {
		if d.Label == m.Device {
			return d
		}
	}
	return mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
}

func (s *pickerSession) closeWindow() {
	s.cancelRemoteFlush()
	s.closed = true
	if s.win == nil && s.plugin != nil && s.plugin.picker == s {
		s.plugin.picker = nil
		s.plugin.pickerActive.Store(false)
	}
	if s.win != nil {
		s.win.Close()
	}
}

func (s *pickerSession) view(c *ui.Context) {
	if s.closed {
		return
	}
	pal := applyDarkHUDTheme(c)
	w, h := c.Size()
	s.contentW, s.contentH = float64(w), float64(h)

	if c.Shortcut(0, ui.KeyEscape) {
		s.closeWindow()
		return
	}
	if c.Shortcut(0, ui.KeyTab) {
		if s.mode == pickerModeRegion {
			s.mode = pickerModeWindow
		} else {
			s.mode = pickerModeRegion
		}
		s.dragging = false
		s.invalidate()
	}

	ui.Box(c).Fill().Draw(s.draw).Children(func() {
		ui.Box(c).Fill().Cursor(s.currentCursor()).HandleInput(s.handleInput)
		if s.contentW >= 320 {
			s.topModeBar(c, pal)
		}
	})
}

func (s *pickerSession) currentCursor() ui.Cursor {
	if s.mode == pickerModeWindow {
		return ui.CursorPointer
	}
	return ui.CursorCrosshair
}

func (s *pickerSession) topModeBar(c *ui.Context, pal pureui.Palette) {
	mon := s.monitorDIPRect(s.monitorBoundsAt(s.cursor))
	if mon.W < 300 {
		return
	}
	hint := i18n.S("拖拽框选录屏区域 · 单击窗口直接锁窗", "Drag to select region · Click window to lock")
	if s.mode == pickerModeWindow {
		hint = i18n.S("悬停高亮目标窗口 · 单击锁窗录制 (防遮挡)", "Hover window to highlight · Click to lock window")
	}

	ui.Row(c).Absolute().Top(mon.Y + 14).Left(mon.X).Width(mon.W).Justify(ui.Center).Children(func() {
		col := ui.Column(c).Padding(7, 12).Gap(5).Radius(14).AlignItems(ui.Center).
			Material(pureui.HudGlass(pal.HudTint)).
			Border(1, ui.RGBA(0, 0, 0, 0.28))
		if !pureui.UseReducedEffects() {
			col.Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.45))
		}
		col.Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					pickerPillBtn(c, pureui.IconCrop, i18n.S("框选区域", "Region"), "", pal, s.mode == pickerModeRegion, func() {
						s.mode = pickerModeRegion
						s.dragging = false
						s.invalidate()
					})
					pickerPillBtn(c, pureui.IconAppWindow, i18n.S("锁定窗口", "Window"), "", pal, s.mode == pickerModeWindow, func() {
						s.mode = pickerModeWindow
						s.dragging = false
						s.invalidate()
					})
					pickerPillBtn(c, pureui.IconMaximize, i18n.S("全屏录屏", "Fullscreen"), "", pal, false, func() {
						plug := s.plugin
						s.closeWindow()
						if plug != nil {
							plug.StartFullscreenRecord()
						}
					})
					pickerPillBtn(c, pureui.IconGamepad, i18n.S("游戏模式", "Game"), "", pal, false, func() {
						plug := s.plugin
						s.closeWindow()
						if plug != nil {
							plug.StartGameRecord()
						}
					})
					ui.Box(c).Width(1).Height(18).Background(pal.HudDivider)
					pureui.HudIconButton(c, pureui.IconClose, i18n.S("取消", "Cancel"), i18n.S("退出取景 (Esc)", "Cancel (Esc)"), false, false, true, pal).
						Size(26, 26).Radius(7).OnClick(s.closeWindow)
				})
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					pureui.HudKeycap(c, "Tab", pal)
					ui.Text(c, hint).FontSize(10.5).SingleLine().TextColor(pal.HudMuted)
					pureui.HudKeycap(c, "Esc", pal)
				})
			})
	})
}

func pickerPillBtn(c *ui.Context, icon *ui.SVG, label, tooltip string, pal pureui.Palette, active bool, fn func()) {
	b := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(8).Gap(5).Center().
		Label(label).Transition(pureui.HoverTransition)
	if tooltip != "" {
		b.Tooltip(tooltip)
	}
	fg := pal.HudText
	switch {
	case active:
		b.Gradient(pal.Accent, pal.AccentEnd, 135)
		if !pureui.UseReducedEffects() {
			b.Shadow(0, 2, 8, 0, ui.RGBA(59, 130, 246, 0.36))
		}
		fg = pal.AccentText
	case b.Pressed():
		b.Background(ui.RGBA(255, 255, 255, 0.20))
	case b.Hovered():
		b.Background(pal.HudHover)
	default:
		b.Background(pal.HudWell)
	}
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(12, 12).TextColor(fg)
		}
		ui.Text(c, label).FontSize(11).FontWeight(500).SingleLine().TextColor(fg)
	})
	if fn != nil {
		b.OnClick(fn)
	}
}

func (s *pickerSession) ensureDimmedBackdrop() *ui.Bitmap {
	if s.dimmedBackdrop != nil {
		return s.dimmedBackdrop
	}
	if s.frame == nil {
		return nil
	}
	b := s.frame.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	srcPix := s.frame.Pix
	dstPix := dst.Pix
	dstStride := dst.Stride
	const invA = uint32(133) // round((1 - 0.48) * 256)
	fillRows := func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			si := s.frame.PixOffset(b.Min.X, b.Min.Y+y)
			di := y * dstStride
			for x := 0; x < w; x++ {
				dstPix[di+0] = byte((uint32(srcPix[si+0])*invA + 128) >> 8)
				dstPix[di+1] = byte((uint32(srcPix[si+1])*invA + 128) >> 8)
				dstPix[di+2] = byte((uint32(srcPix[si+2])*invA + 128) >> 8)
				dstPix[di+3] = 255
				si += 4
				di += 4
			}
		}
	}
	if w*h >= 1<<20 {
		workers := min(runtime.GOMAXPROCS(0), 4)
		if workers > 1 && h >= workers {
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				y0 := i * h / workers
				y1 := (i + 1) * h / workers
				wg.Add(1)
				go func(start, end int) {
					defer wg.Done()
					fillRows(start, end)
				}(y0, y1)
			}
			wg.Wait()
			s.dimmedBackdrop = ui.NewBitmap(dst)
			return s.dimmedBackdrop
		}
	}
	fillRows(0, h)
	s.dimmedBackdrop = ui.NewBitmap(dst)
	return s.dimmedBackdrop
}

func (s *pickerSession) drawBrightCutout(p *ui.Painter, phys core.RectI, dst ui.Rect) {
	if s.backdrop == nil || phys.W <= 0 || phys.H <= 0 || s.monitor.Bounds.W <= 0 || s.monitor.Bounds.H <= 0 {
		return
	}
	bw, bh := s.backdrop.Size()
	if bw <= 0 || bh <= 0 {
		return
	}
	kx := float32(bw) / float32(s.monitor.Bounds.W)
	ky := float32(bh) / float32(s.monitor.Bounds.H)
	src := ui.Rect{
		X: float32(phys.X-s.monitor.Bounds.X) * kx,
		Y: float32(phys.Y-s.monitor.Bounds.Y) * ky,
		W: float32(phys.W) * kx,
		H: float32(phys.H) * ky,
	}
	p.ImageRegion(s.backdrop, src, dst, ui.ImageOptions{})
}

func (s *pickerSession) draw(p *ui.Painter, r ui.Rect) {
	if !s.firstPaintLogged && !s.openStart.IsZero() {
		s.firstPaintLogged = true
		if elapsed := time.Since(s.openStart); elapsed >= 500*time.Millisecond && s.plugin != nil {
			s.plugin.mu.RLock()
			h := s.plugin.host
			s.plugin.mu.RUnlock()
			if h != nil && h.Log() != nil {
				h.Log().Warnf("purerecord picker first paint slow: %v (accelerated=%v, rdp=%v)",
					elapsed.Round(time.Millisecond), p.Accelerated(), platform.IsRemoteSession())
			}
		}
	}
	remote := platform.IsRemoteSession()
	reduced := !p.Accelerated() || pureui.UseReducedEffects()
	usedStaticDim := false
	if reduced {
		if dimBmp := s.ensureDimmedBackdrop(); dimBmp != nil {
			p.Image(dimBmp, r, ui.FillBox)
			usedStaticDim = true
		} else if s.backdrop != nil {
			p.Image(s.backdrop, r, ui.FillBox)
		}
	} else if s.backdrop != nil {
		p.Image(s.backdrop, r, ui.FillBox)
	}
	dim := ui.RGBA(0, 0, 0, 0.48)

	if s.dragging && s.dragSelection().W >= 8 && s.dragSelection().H >= 8 {
		phys := s.dragSelection()
		sel := s.rectToDIP(phys)
		if usedStaticDim {
			s.drawBrightCutout(p, phys, sel)
		} else {
			s.paintCutout(p, r, sel, dim)
		}
		p.Stroke(sel, ui.Hex("#EF4444"), 0, 2)
		drawCornerBrackets(p, sel, minf(14, minf(sel.W, sel.H)/4), 2.5, ui.RGB(255, 255, 255))
		s.drawBadgePill(p, sel, fmt.Sprintf("%d × %d px", phys.W, phys.H), phys, ui.Hex("#EF4444"))
	} else if s.hoveredWindow != nil && s.hoveredWindow.Bounds.W >= 8 && s.hoveredWindow.Bounds.H >= 8 {
		clipped := s.hoveredWindow.Bounds.Intersect(s.monitor.Bounds)
		hw := s.rectToDIP(clipped)
		if usedStaticDim {
			s.drawBrightCutout(p, clipped, hw)
		} else {
			s.paintCutout(p, r, hw, dim)
		}
		borderCol := ui.Hex("#38BDF8")
		if s.mode == pickerModeWindow {
			borderCol = ui.Hex("#22C55E")
		}
		p.Stroke(hw, borderCol.Alpha(0.38), 0, 4)
		p.Stroke(hw, borderCol, 0, 2)
		drawCornerBrackets(p, hw, minf(14, minf(hw.W, hw.H)/4), 2, ui.RGBA(255, 255, 255, 0.92))

		title := s.hoveredWindow.Title
		if s.hoveredWindow.ExeName != "" {
			title = fmt.Sprintf("[%s] %s", s.hoveredWindow.ExeName, title)
		}
		if len([]rune(title)) > 36 {
			rs := []rune(title)
			title = string(rs[:34]) + "…"
		}
		badge := fmt.Sprintf("%s · %d × %d", title, clipped.W, clipped.H)
		s.drawBadgePill(p, hw, badge, clipped, borderCol)
	} else if !usedStaticDim {
		p.Fill(r, dim, 0)
	}

	if s.mode == pickerModeRegion && !s.dragging && !remote {
		cx, cy := s.toDIP(s.cursor.X, s.cursor.Y)
		if reduced {
			const arm = float32(24)
			const gap = float32(5)
			col := ui.RGBA(255, 255, 255, 0.55)
			for _, seg := range []ui.Rect{
				{X: cx, Y: cy - arm, W: 1, H: arm - gap},
				{X: cx, Y: cy + gap, W: 1, H: arm - gap},
				{X: cx - arm, Y: cy, W: arm - gap, H: 1},
				{X: cx + gap, Y: cy, W: arm - gap, H: 1},
			} {
				x0, y0 := maxf(seg.X, r.X), maxf(seg.Y, r.Y)
				x1, y1 := minf(seg.X+seg.W, r.X+r.W), minf(seg.Y+seg.H, r.Y+r.H)
				if x1 > x0 && y1 > y0 {
					p.Fill(ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, col, 0)
				}
			}
		} else {
			p.Fill(ui.Rect{X: cx, Y: r.Y, W: 1, H: r.H}, ui.RGBA(255, 255, 255, 0.35), 0)
			p.Fill(ui.Rect{X: r.X, Y: cy, W: r.W, H: 1}, ui.RGBA(255, 255, 255, 0.35), 0)
		}
	}

	if s.status != "" {
		mon := s.monitorDIPRect(s.monitorBoundsAt(s.cursor))
		tw, th := p.MeasureText(0, ui.Span{Text: s.status, Size: 12})
		pill := ui.Rect{X: mon.X + 16, Y: mon.Y + 84, W: tw + 28, H: th + 12}
		p.Fill(pill, ui.RGBA(14, 17, 24, 0.92), 8)
		p.Stroke(pill, ui.RGBA(255, 255, 255, 0.16), 8, 1)
		p.Text(pill.X+14, pill.Y+6, s.status, 12, ui.RGB(252, 165, 165))
	}
}

func (s *pickerSession) paintCutout(p *ui.Painter, full, hole ui.Rect, dim ui.Color) {
	if hole.Y > full.Y {
		p.Fill(ui.Rect{X: full.X, Y: full.Y, W: full.W, H: hole.Y - full.Y}, dim, 0)
	}
	if hole.Y+hole.H < full.Y+full.H {
		p.Fill(ui.Rect{X: full.X, Y: hole.Y + hole.H, W: full.W, H: full.Y + full.H - (hole.Y + hole.H)}, dim, 0)
	}
	if hole.X > full.X {
		p.Fill(ui.Rect{X: full.X, Y: hole.Y, W: hole.X - full.X, H: hole.H}, dim, 0)
	}
	if hole.X+hole.W < full.X+full.W {
		p.Fill(ui.Rect{X: hole.X + hole.W, Y: hole.Y, W: full.X + full.W - (hole.X + hole.W), H: hole.H}, dim, 0)
	}
}

func (s *pickerSession) drawBadgePill(p *ui.Painter, target ui.Rect, text string, phys core.RectI, dotCol ui.Color) {
	mon := s.monitorDIPRect(s.monitorBoundsAt(core.Point{X: float64(phys.X), Y: float64(phys.Y)}))
	tw, th := p.MeasureText(0, ui.Span{Text: text, Size: 11})
	pw, ph := tw+26, th+10
	x := clampf(target.X, mon.X+8, maxf(mon.X+8, mon.X+mon.W-pw-8))
	y := target.Y - ph - 8
	if y < mon.Y+74 {
		y = target.Y + 8
	}
	y = clampf(y, mon.Y+74, maxf(mon.Y+74, mon.Y+mon.H-ph-8))
	pill := ui.Rect{X: x, Y: y, W: pw, H: ph}
	if p.Accelerated() && !pureui.UseReducedEffects() {
		p.Shadow(pill, 8, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.45))
	}
	p.Fill(pill, ui.RGBA(14, 17, 24, 0.92), 8)
	p.Stroke(pill, ui.RGBA(255, 255, 255, 0.16), 8, 1)
	p.Fill(ui.Rect{X: x + 9, Y: y + (ph-6)/2, W: 6, H: 6}, dotCol, 3)
	p.Text(x+19, y+5, text, 11, ui.RGB(245, 247, 250))
}

func (s *pickerSession) cancelRemoteFlush() {
	s.remoteMoveMu.Lock()
	if s.remoteFlushTimer != nil {
		s.remoteFlushTimer.Stop()
		s.remoteFlushTimer = nil
	}
	s.remoteMoveMu.Unlock()
}

func (s *pickerSession) shouldPaintPointerMove(now time.Time) bool {
	if !platform.IsRemoteSession() {
		return true
	}
	s.remoteMoveMu.Lock()
	if s.remoteLastPaintAt.IsZero() || now.Sub(s.remoteLastPaintAt) >= rdpPickerMoveFrameInterval {
		s.remoteLastPaintAt = now
		if s.remoteFlushTimer != nil {
			s.remoteFlushTimer.Stop()
			s.remoteFlushTimer = nil
		}
		s.remoteMoveMu.Unlock()
		return true
	}
	remaining := rdpPickerMoveFrameInterval - now.Sub(s.remoteLastPaintAt)
	if s.remoteFlushTimer == nil && s.win != nil && !s.closed {
		s.remoteFlushTimer = time.AfterFunc(remaining, func() {
			s.remoteMoveMu.Lock()
			s.remoteFlushTimer = nil
			s.remoteLastPaintAt = time.Now()
			s.remoteMoveMu.Unlock()
			if s.closed {
				return
			}
			if s.plugin != nil && s.plugin.headless() {
				s.invalidate()
				return
			}
			mygo.RunOnMain(func() {
				if !s.closed {
					s.invalidate()
				}
			})
		})
	}
	s.remoteMoveMu.Unlock()
	return false
}

func (s *pickerSession) markRemoteImmediatePaint() {
	s.remoteMoveMu.Lock()
	if s.remoteFlushTimer != nil {
		s.remoteFlushTimer.Stop()
		s.remoteFlushTimer = nil
	}
	s.remoteLastPaintAt = time.Now()
	s.remoteMoveMu.Unlock()
}

func sameCapturableWindow(a, b *platform.CapturableWindow) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.HWND == b.HWND && a.Bounds == b.Bounds
}

func (s *pickerSession) handleInput(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputPointerMove:
		p := s.toPhysical(ev.X, ev.Y)
		s.cursor = p
		if s.dragging {
			s.dragCurrent = s.snapPoint(p)
		} else {
			prevHovered := s.hoveredWindow
			s.hoveredWindow = s.hitWindow(p)
			if platform.IsRemoteSession() && sameCapturableWindow(prevHovered, s.hoveredWindow) {
				return false
			}
		}
		return s.shouldPaintPointerMove(time.Now())

	case ui.InputPointerDown:
		if s.finishing {
			return false
		}
		if ev.Button == 1 {
			return true
		}
		if ev.Button != 0 {
			return false
		}
		s.markRemoteImmediatePaint()
		p := s.toPhysical(ev.X, ev.Y)
		s.cursor = p
		s.pressRaw = p
		s.hoveredWindow = s.hitWindow(p)
		if s.mode == pickerModeRegion {
			s.dragging = true
			s.dragStart = s.snapPoint(p)
			s.dragCurrent = s.dragStart
		}
		return true

	case ui.InputPointerUp:
		if ev.Button == 1 {
			s.closeWindow()
			return true
		}
		if ev.Button != 0 {
			return false
		}
		s.markRemoteImmediatePaint()
		p := s.toPhysical(ev.X, ev.Y)
		s.cursor = p
		isClick := math.Hypot((p.X-s.pressRaw.X)*s.scaleX(), (p.Y-s.pressRaw.Y)*s.scaleY()) < 6
		if s.mode == pickerModeWindow || (isClick && s.hoveredWindow != nil) {
			s.dragging = false
			if cw := s.hitWindow(p); cw != nil {
				s.pickWindow(*cw)
			}
			return true
		}
		if s.dragging {
			s.dragging = false
			s.dragCurrent = s.snapPoint(p)
			sel := s.dragSelection()
			if sel.W < 64 || sel.H < 64 {
				s.status = i18n.S("录屏区域太小，请框选至少 64×64 像素", "Record region too small (at least 64×64 px)")
				s.invalidate()
				return true
			}
			s.pickRegion(sel)
		}
		return true
	}
	return false
}

func (s *pickerSession) hitWindow(p core.Point) *platform.CapturableWindow {
	if len(s.windows) == 0 {
		return nil
	}
	pt := image.Pt(int(p.X), int(p.Y))
	for i := range s.windows {
		w := &s.windows[i]
		if w.Bounds.W < 32 || w.Bounds.H < 32 {
			continue
		}
		if !s.monitor.Bounds.Empty() {
			clipped := w.Bounds.Intersect(s.monitor.Bounds)
			if clipped.W < 32 || clipped.H < 32 || !clipped.Contains(pt) {
				continue
			}
			return w
		}
		if w.Bounds.Contains(pt) {
			return w
		}
	}
	return nil
}

func (s *pickerSession) dragSelection() core.RectI {
	r := core.RectFromPoints(s.dragStart, s.dragCurrent)
	sel := core.RectI{
		X: int(math.Round(r.X)),
		Y: int(math.Round(r.Y)),
		W: int(math.Round(r.W)),
		H: int(math.Round(r.H)),
	}
	if !s.monitor.Bounds.Empty() {
		sel = sel.Intersect(s.monitor.Bounds)
	}
	return sel
}

func (s *pickerSession) pickRegion(sel core.RectI) {
	plug := s.plugin
	s.finishing = true
	s.closeWindow()
	if plug == nil {
		return
	}
	if plug.headless() {
		plug.StartRegionRecordForRect(sel)
		return
	}
	go func() {
		mygo.RunOnMain(func() {
			plug.StartRegionRecordForRect(sel)
		})
	}()
}

func (s *pickerSession) pickWindow(cw platform.CapturableWindow) {
	plug := s.plugin
	s.finishing = true
	s.closeWindow()
	if plug == nil {
		return
	}
	if plug.headless() {
		plug.StartWindowRecordForWindow(cw)
		return
	}
	go func() {
		mygo.RunOnMain(func() {
			plug.StartWindowRecordForWindow(cw)
		})
	}()
}

func (s *pickerSession) snapAxis(v, thresh float64, addCandidates func(func(float64))) float64 {
	if thresh < 8.0 {
		thresh = 8.0
	}
	out := v
	dist := thresh + 1
	addCandidates(func(c float64) {
		if d := math.Abs(v - c); d < dist {
			dist, out = d, c
		}
	})
	if dist <= thresh {
		return out
	}
	return v
}

func (s *pickerSession) snapPoint(p core.Point) core.Point {
	sx := s.snapAxis(p.X, 8.0/s.scaleX(), func(add func(float64)) {
		for _, m := range s.monitors {
			add(float64(m.Bounds.X))
			add(float64(m.Bounds.X + m.Bounds.W))
		}
		for _, w := range s.windows {
			add(float64(w.Bounds.X))
			add(float64(w.Bounds.X + w.Bounds.W))
		}
	})
	sy := s.snapAxis(p.Y, 8.0/s.scaleY(), func(add func(float64)) {
		for _, m := range s.monitors {
			add(float64(m.Bounds.Y))
			add(float64(m.Bounds.Y + m.Bounds.H))
		}
		for _, w := range s.windows {
			add(float64(w.Bounds.Y))
			add(float64(w.Bounds.Y + w.Bounds.H))
		}
	})
	return core.Point{X: sx, Y: sy}
}

func (s *pickerSession) scaleX() float64 {
	if s.monitor.Bounds.W <= 0 || s.contentW <= 0 {
		return 1
	}
	return s.contentW / float64(s.monitor.Bounds.W)
}

func (s *pickerSession) scaleY() float64 {
	if s.monitor.Bounds.H <= 0 || s.contentH <= 0 {
		return 1
	}
	return s.contentH / float64(s.monitor.Bounds.H)
}

func (s *pickerSession) toDIP(px, py float64) (float32, float32) {
	return float32((px - float64(s.monitor.Bounds.X)) * s.scaleX()),
		float32((py - float64(s.monitor.Bounds.Y)) * s.scaleY())
}

func (s *pickerSession) toPhysical(x, y float32) core.Point {
	return core.Point{
		X: float64(s.monitor.Bounds.X) + float64(x)/s.scaleX(),
		Y: float64(s.monitor.Bounds.Y) + float64(y)/s.scaleY(),
	}
}

func (s *pickerSession) rectToDIP(rect core.RectI) ui.Rect {
	x0, y0 := s.toDIP(float64(rect.X), float64(rect.Y))
	x1, y1 := s.toDIP(float64(rect.X+rect.W), float64(rect.Y+rect.H))
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (s *pickerSession) monitorBoundsAt(p core.Point) core.RectI {
	pt := image.Pt(int(math.Round(p.X)), int(math.Round(p.Y)))
	for _, m := range s.monitors {
		if m.Bounds.Contains(pt) {
			return m.Bounds
		}
	}
	return s.monitor.Bounds
}

func (s *pickerSession) monitorDIPRect(phys core.RectI) ui.Rect {
	if phys.Empty() {
		return ui.Rect{W: float32(s.contentW), H: float32(s.contentH)}
	}
	return s.rectToDIP(phys)
}

func (s *pickerSession) invalidate() {
	if s.win != nil {
		s.win.Invalidate()
	}
}

func drawCornerBrackets(p *ui.Painter, r ui.Rect, arm, thickness float32, col ui.Color) {
	if arm <= 0 {
		return
	}
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	t := thickness
	p.Fill(ui.Rect{X: x0, Y: y0, W: arm, H: t}, col, 0)
	p.Fill(ui.Rect{X: x0, Y: y0, W: t, H: arm}, col, 0)
	p.Fill(ui.Rect{X: x1 - arm, Y: y0, W: arm, H: t}, col, 0)
	p.Fill(ui.Rect{X: x1 - t, Y: y0, W: t, H: arm}, col, 0)
	p.Fill(ui.Rect{X: x0, Y: y1 - t, W: arm, H: t}, col, 0)
	p.Fill(ui.Rect{X: x0, Y: y1 - arm, W: t, H: arm}, col, 0)
	p.Fill(ui.Rect{X: x1 - arm, Y: y1 - t, W: arm, H: t}, col, 0)
	p.Fill(ui.Rect{X: x1 - t, Y: y1 - arm, W: t, H: arm}, col, 0)
}
