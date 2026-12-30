package pureshot

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	"pureutils/plugins/pureshot/ocr"
)

type overlayMode int

const (
	modeNone overlayMode = iota
	modeSelect
	modeResize
	modeMove
	modeAnnotate
)

type resizeHandle int

const (
	handleNone resizeHandle = iota
	handleNW
	handleN
	handleNE
	handleE
	handleSE
	handleS
	handleSW
	handleW
	handleMove
)

type overlayPickMode int

const (
	pickModeCapture overlayPickMode = iota
	pickModeScroll
	pickModeOCR
)

type captureSession struct {
	plugin   *Plugin
	win      *mygo.Window
	frame    *image.RGBA
	monitor  platform.Monitor
	monitors []platform.Monitor
	display  mygo.Display

	shotBitmap     *ui.Bitmap
	dimmedBitmap   *ui.Bitmap
	magnifier       *ui.Bitmap
	magnifierBuf    *image.RGBA
	magnifierPX     int
	magnifierPY     int
	magnifierColor  color.RGBA
	pickingColor    bool
	copiedColorText string
	copiedColorAt   time.Time

	contentW, contentH float64
	cursor             core.Point

	selection     core.RectI
	origSelection core.RectI
	doc           *annotate.Document

	tool        annotate.Tool
	color       core.ARGB
	thickness   float64
	filled      bool
	textHasBg   bool
	fontSize    float64
	mosaicBlock float64

	mode              overlayMode
	activeHandle      resizeHandle
	hoverHandle       resizeHandle
	pressRaw          core.Point
	dragStart         core.Point
	dragCurrent       core.Point
	moveOrigin        core.Point
	draft             *annotate.Item
	badgeAddedOnClick bool

	textEditing bool
	textOrigin  core.Point
	textValue   string

	windows       []core.RectI
	hoveredWindow core.RectI

	dockW, dockH float32
	status       string
	pickMode     overlayPickMode
	finishing    bool
	closed       bool

	openStart         time.Time
	firstPaintLogged  bool
	remoteMoveMu      sync.Mutex
	remoteLastPaintAt time.Time
	remoteFlushTimer  *time.Timer
}

const rdpMoveFrameInterval = 33 * time.Millisecond

// StartRegionCapture freezes the virtual desktop across all displays and
// opens the full-screen selection/annotation overlay.
func (a *Plugin) StartRegionCapture() {
	a.startRegionCaptureWithMode(pickModeCapture)
}

func (a *Plugin) startRegionCaptureWithMode(mode overlayPickMode) {
	if a.overlay != nil {
		if a.overlay.win != nil {
			a.overlay.win.Focus()
		}
		return
	}
	openStart := time.Now()
	_ = platform.EnsurePerMonitorV2()
	monitors, monErr := platform.Monitors()
	if monErr != nil || len(monitors) == 0 {
		mon, err := platform.MonitorAtCursor()
		if err != nil {
			if a.log() != nil {
				a.log().Errorf("区域截图：找不到显示器: %v", err)
			}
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
	display := a.displayForMonitor(activeMon)
	monDur := time.Since(openStart)

	captureStart := time.Now()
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
		frame, err = a.capture.CaptureRect(virtualBounds, false)
		capDur = time.Since(t0)
	}()
	winEnumStart := time.Now()
	windows := platform.VisibleWindowRects(virtualBounds)
	winEnumDur := time.Since(winEnumStart)
	capWG.Wait()
	if err != nil {
		if a.log() != nil {
			a.log().Errorf("区域截图：冻结屏幕失败: %v", err)
		}
		a.notifyRich(purekit.Notification{
			Title: i18n.S("截图失败", "Capture Failed"),
			Body:  err.Error(),
			Kind:  purekit.NotifyError,
			Icon:  pureui.IconCrop,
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
	s := &captureSession{
		plugin: a, frame: frame, monitor: virtualMon, monitors: monitors, display: display,
		pickMode: mode,
		tool:     annotate.ToolRect, color: core.DefaultStrokeColor,
		thickness:   core.DefaultThickness,
		fontSize:    core.DefaultFontSize,
		mosaicBlock: core.DefaultMosaicBlock,
		cursor:      curPos,
		contentW:    float64(initW),
		contentH:    float64(initH),
		windows:     windows,
		openStart:   openStart,
	}
	s.hoveredWindow = s.hitWindow(curPos)
	s.shotBitmap = ui.NewBitmap(frame)
	s.magnifierPX = math.MinInt
	s.magnifierPY = math.MinInt
	if s.magnifierVisible() {
		mag := image.NewRGBA(image.Rect(0, 0, magBitmapDim, magBitmapDim))
		s.magnifierBuf = mag
		s.magnifier = ui.NewBitmap(mag)
		s.magnifier.Pixelated()
		s.updateMagnifier(curPos)
	}

	newWinStart := time.Now()
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             i18n.S("截图", "Capture"),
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
		s.frame = nil
		s.shotBitmap = nil
		s.dimmedBitmap = nil
		s.magnifier = nil
		s.magnifierBuf = nil
		if a.overlay == s {
			a.overlay = nil
			a.overlayActive.Store(false)
			if a.host != nil {
				a.host.SetGlobalHookSuppressed("pureshot:overlay", false)
			}
		}
		a.schedulePostCaptureTrim()
		a.notifyWindowClosed()
	})
	a.overlay = s
	a.overlayActive.Store(true)
	if a.host != nil {
		a.host.SetGlobalHookSuppressed("pureshot:overlay", true)
	}
	showStart := time.Now()
	hwnd := platform.HWND(win.NativeHandle())
	if got, ok := platform.WindowRectPhysical(hwnd); !ok || got != virtualBounds {
		platform.SetWindowBoundsPhysical(hwnd, virtualBounds, true)
	}
	win.Show()
	// Re-apply physical virtual bounds after Show() only if WM_DPICHANGED altered them.
	if got, ok := platform.WindowRectPhysical(hwnd); !ok || got != virtualBounds {
		platform.SetWindowBoundsPhysical(hwnd, virtualBounds, true)
	}
	win.Focus()
	win.SetAlwaysOnTop(true)
	win.SetIgnoreMouseEvents(false)
	showDur := time.Since(showStart)
	totalDur := time.Since(openStart)
	if a.log() != nil {
		if totalDur >= 500*time.Millisecond {
			a.log().Warnf("pureshot overlay slow ready in %v (mon=%v cap=%v winEnum=%v newWin=%v show=%v bounds=%dx%d windows=%d rdp=%v)",
				totalDur.Round(time.Millisecond), monDur.Round(time.Millisecond), capDur.Round(time.Millisecond),
				winEnumDur.Round(time.Millisecond), newWinDur.Round(time.Millisecond), showDur.Round(time.Millisecond),
				virtualBounds.W, virtualBounds.H, len(windows), platform.IsRemoteSession())
		} else {
			a.log().Infof("pureshot overlay ready in %v (bounds=%dx%d, windows=%d, rdp=%v)",
				time.Since(captureStart).Round(time.Millisecond), virtualBounds.W, virtualBounds.H, len(windows), platform.IsRemoteSession())
		}
	}
}

func unionMonitorBounds(monitors []platform.Monitor) core.RectI {
	var out core.RectI
	for _, m := range monitors {
		if m.Bounds.Empty() {
			continue
		}
		if out.Empty() {
			out = m.Bounds
			continue
		}
		x0 := min(out.X, m.Bounds.X)
		y0 := min(out.Y, m.Bounds.Y)
		x1 := max(out.X+out.W, m.Bounds.X+m.Bounds.W)
		y1 := max(out.Y+out.H, m.Bounds.Y+m.Bounds.H)
		out = core.RectI{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	}
	return out
}

func pickActiveMonitor(monitors []platform.Monitor, p core.Point, hasCursor bool) platform.Monitor {
	if hasCursor {
		pt := image.Pt(int(math.Round(p.X)), int(math.Round(p.Y)))
		for _, m := range monitors {
			if m.Bounds.Contains(pt) {
				return m
			}
		}
	}
	for _, m := range monitors {
		if m.Primary {
			return m
		}
	}
	return monitors[0]
}

func (a *Plugin) displayForMonitor(m platform.Monitor) mygo.Display {
	for _, d := range mygo.Screen.Displays() {
		if d.Label == m.Device {
			return d
		}
	}
	return mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
}

func applyDarkOverlayTheme(c *ui.Context) pureui.Palette {
	pal := pureui.PaletteFor(true)
	base := ui.DarkTheme()
	t := *base
	t.Dark = true
	t.Background = pal.Bg
	t.Surface = pal.CardBg
	t.SurfaceHover = pal.CardHover
	t.SurfacePressed = pal.CardActive
	t.Border = pal.Border
	t.Text = pal.Text
	t.TextMuted = pal.TextMuted
	t.Accent = pal.Accent
	t.AccentHover = pal.AccentHover
	t.AccentPressed = pal.AccentPressed
	t.AccentText = pal.AccentText
	t.Radius = 8
	t.Spacing = 4
	c.SetTheme(&t)
	return pal
}

func (s *captureSession) view(c *ui.Context) {
	if s.closed {
		return
	}
	pal := applyDarkOverlayTheme(c)
	w, h := c.Size()
	s.contentW, s.contentH = float64(w), float64(h)

	if s.textEditing {
		if c.Shortcut(0, ui.KeyEscape) {
			s.cancelText()
			return
		}
	} else {
		if c.Shortcut(0, ui.KeyEscape) {
			if s.pickingColor {
				s.pickingColor = false
				s.invalidate()
				return
			}
			s.cancel()
			return
		}
		if s.magnifierVisible() && c.Shortcut(0, ui.KeyC) {
			s.copyMagnifierColor()
		}
		if s.magnifierVisible() && c.Shortcut(0, ui.KeyTab) {
			s.cycleColorFormat()
		}
		if s.pickMode == pickModeCapture {
			if s.hasSelection() && c.Shortcut(0, ui.KeyI) {
				s.toggleColorPicker()
			}
			if c.Shortcut(ui.Cmd, ui.KeyZ) {
				s.undo()
			}
			if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ) || c.Shortcut(ui.Cmd, ui.KeyY) {
				s.redo()
			}
			if c.Shortcut(ui.Cmd, ui.KeyC) {
				s.finish("copy")
			}
			if c.Shortcut(ui.Cmd, ui.KeyS) {
				s.finish("save")
			}
			if c.Shortcut(0, ui.KeyEnter) {
				s.finish("done")
			}
			if s.hasSelection() && c.Shortcut(0, ui.KeyL) {
				s.startScrollFromSelection()
			}
			if s.hasSelection() && c.Shortcut(0, ui.KeyO) {
				s.startOCRFromSelection()
			}
			if s.hasSelection() && c.Shortcut(0, ui.KeyQ) {
				s.startQRFromSelection()
			}
			if s.hasSelection() && s.plugin != nil && s.plugin.canScreenRecord() && c.Shortcut(0, ui.KeyR) {
				s.startRecordFromSelection()
			}
		}
		if s.hasSelection() && s.pickMode == pickModeCapture {
			numKeys := [...]ui.Key{
				ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5,
				ui.Key6, ui.Key7, ui.Key8, ui.Key9,
			}
			for i, k := range numKeys {
				if i < len(annotate.Tools) && c.Shortcut(0, k) {
					s.tool = annotate.Tools[i]
					s.invalidate()
					break
				}
			}
		}
	}

	ui.Box(c).Fill().Draw(s.draw).Children(func() {
		ui.Box(c).Fill().Cursor(s.currentCursor()).HandleInput(s.handleInput)
		if !s.hasSelection() && s.mode == modeNone && s.contentW >= 260 {
			s.guidePill(c, pal)
		}
		if s.hasSelection() && s.pickMode == pickModeCapture {
			s.toolbar(c, pal)
		}
		if s.textEditing {
			s.textEditor(c, pal)
		}
	})
}

func (s *captureSession) guidePill(c *ui.Context, pal pureui.Palette) {
	mon := s.monitorDIPRect(s.monitorBoundsAt(s.cursor))
	if mon.W < 260 {
		return
	}
	icon := pureui.IconCrop
	guideText := i18n.S("拖拽框选 · 单击窗口 · 双击完成", "Drag region · Click window · Dbl-click finish")
	if s.pickMode == pickModeScroll {
		icon = pureui.IconScrollLong
		guideText = i18n.S("拖拽或单击选中滚动区域", "Drag or click region to scroll")
	} else if s.pickMode == pickModeOCR {
		icon = pureui.IconScanText
		guideText = i18n.S("拖拽框选或单击窗口以 OCR", "Drag region or click window for OCR")
	}
	ui.Row(c).Absolute().Top(mon.Y + 16).Left(mon.X).Width(mon.W).Justify(ui.Center).PassThrough().Children(func() {
		pillRow := ui.Row(c).Padding(7, 14).Gap(8).Radius(999).AlignItems(ui.Center).
			Material(pureui.HudGlass(pal.HudTint)).
			Border(1, ui.RGBA(0, 0, 0, 0.28))
		if !pureui.UseReducedEffects() {
			pillRow.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.42))
		}
		pillRow.Children(func() {
			ui.Box(c).Size(20, 20).Radius(10).Gradient(pal.Accent, pal.AccentEnd, 135).Center().Children(func() {
				ui.Icon(c, icon).Size(11, 11).TextColor(pal.AccentText)
			})
			ui.Text(c, guideText).
				FontSize(11).FontWeight(500).SingleLine().TextColor(pal.HudText)
			ui.Box(c).Width(1).Height(12).Background(pal.HudDivider)
			pureui.HudKeycap(c, "Esc", pal)
			ui.Text(c, i18n.S("退出", "Exit")).FontSize(11).FontWeight(500).SingleLine().TextColor(pal.HudMuted)
		})
	})
}

func (s *captureSession) hasSelection() bool {
	return s.selection.W >= 4 && s.selection.H >= 4
}

func (s *captureSession) isClickMove(p core.Point) bool {
	return math.Hypot((p.X-s.pressRaw.X)*s.scaleX(), (p.Y-s.pressRaw.Y)*s.scaleY()) < 5
}

func (s *captureSession) displaySelection() core.RectI {
	if s.mode == modeSelect {
		if s.isClickMove(s.cursor) {
			return core.RectI{}
		}
		r := core.RectFromPoints(s.dragStart, s.dragCurrent)
		sel := core.RectI{
			X: int(math.Round(r.X)),
			Y: int(math.Round(r.Y)),
			W: int(math.Round(r.W)),
			H: int(math.Round(r.H)),
		}
		return sel.Intersect(s.monitor.Bounds)
	}
	return s.selection
}

func (s *captureSession) resolvedFontSize() float64 {
	if s.fontSize <= 0 {
		return core.DefaultFontSize
	}
	return s.fontSize
}

func (s *captureSession) resolvedMosaicBlock() float64 {
	if s.mosaicBlock <= 0 {
		return core.DefaultMosaicBlock
	}
	return s.mosaicBlock
}

func (s *captureSession) currentCursor() ui.Cursor {
	if s.pickingColor {
		return ui.CursorCrosshair
	}
	h := s.hoverHandle
	if s.mode == modeResize || s.mode == modeMove {
		h = s.activeHandle
	}
	switch h {
	case handleNW, handleSE:
		return ui.CursorResizeNWSE
	case handleNE, handleSW:
		return ui.CursorResizeNESW
	case handleN, handleS:
		return ui.CursorResizeNS
	case handleE, handleW:
		return ui.CursorResizeEW
	case handleMove:
		return ui.CursorMove
	default:
		return ui.CursorCrosshair
	}
}

func (s *captureSession) scaleX() float64 {
	if s.monitor.Bounds.W <= 0 || s.contentW <= 0 {
		return 1
	}
	return s.contentW / float64(s.monitor.Bounds.W)
}

func (s *captureSession) scaleY() float64 {
	if s.monitor.Bounds.H <= 0 || s.contentH <= 0 {
		return 1
	}
	return s.contentH / float64(s.monitor.Bounds.H)
}

func (s *captureSession) toDIP(px, py float64) (float32, float32) {
	return float32((px - float64(s.monitor.Bounds.X)) * s.scaleX()),
		float32((py - float64(s.monitor.Bounds.Y)) * s.scaleY())
}

func (s *captureSession) toPhysical(x, y float32) core.Point {
	return core.Point{
		X: float64(s.monitor.Bounds.X) + float64(x)/s.scaleX(),
		Y: float64(s.monitor.Bounds.Y) + float64(y)/s.scaleY(),
	}
}

func (s *captureSession) rectToDIP(rect core.RectI) ui.Rect {
	x0, y0 := s.toDIP(float64(rect.X), float64(rect.Y))
	x1, y1 := s.toDIP(float64(rect.X+rect.W), float64(rect.Y+rect.H))
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (s *captureSession) selectionDIP() ui.Rect {
	return s.rectToDIP(s.selection)
}

func (s *captureSession) allMonitors() []platform.Monitor {
	if len(s.monitors) > 0 {
		return s.monitors
	}
	return []platform.Monitor{{Bounds: s.monitor.Bounds}}
}

func (s *captureSession) monitorBoundsAt(p core.Point) core.RectI {
	ms := s.allMonitors()
	pt := image.Pt(int(math.Round(p.X)), int(math.Round(p.Y)))
	for _, m := range ms {
		if !m.Bounds.Empty() && m.Bounds.Contains(pt) {
			return m.Bounds
		}
	}
	best := s.monitor.Bounds
	bestDist := math.Inf(1)
	for _, m := range ms {
		if m.Bounds.Empty() {
			continue
		}
		cx := float64(clampInt(pt.X, m.Bounds.X, m.Bounds.X+m.Bounds.W-1))
		cy := float64(clampInt(pt.Y, m.Bounds.Y, m.Bounds.Y+m.Bounds.H-1))
		d := (cx-p.X)*(cx-p.X) + (cy-p.Y)*(cy-p.Y)
		if d < bestDist {
			bestDist = d
			best = m.Bounds
		}
	}
	return best
}

func (s *captureSession) monitorBoundsForRect(r core.RectI) core.RectI {
	if r.Empty() {
		return s.monitorBoundsAt(s.cursor)
	}
	ms := s.allMonitors()
	bottomCenter := image.Pt(r.X+r.W/2, r.Y+r.H-1)
	var best core.RectI
	bestArea := -1
	bestHasBottom := false
	for _, m := range ms {
		if m.Bounds.Empty() {
			continue
		}
		inter := r.Intersect(m.Bounds)
		if inter.Empty() {
			continue
		}
		area := inter.W * inter.H
		hasBottom := m.Bounds.Contains(bottomCenter)
		if area > bestArea || (area == bestArea && hasBottom && !bestHasBottom) {
			best = m.Bounds
			bestArea = area
			bestHasBottom = hasBottom
		}
	}
	if !best.Empty() {
		return best
	}
	return s.monitorBoundsAt(core.Point{X: float64(r.X) + float64(r.W)/2, Y: float64(r.Y) + float64(r.H)/2})
}

func (s *captureSession) monitorDIPRect(phys core.RectI) ui.Rect {
	if phys.Empty() {
		return ui.Rect{X: 0, Y: 0, W: float32(s.contentW), H: float32(s.contentH)}
	}
	r := s.rectToDIP(phys)
	x0 := clampf(r.X, 0, float32(s.contentW))
	y0 := clampf(r.Y, 0, float32(s.contentH))
	x1 := clampf(r.X+r.W, x0, float32(s.contentW))
	y1 := clampf(r.Y+r.H, y0, float32(s.contentH))
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (s *captureSession) rel(p core.Point) core.Point {
	return core.Point{X: p.X - float64(s.selection.X), Y: p.Y - float64(s.selection.Y)}
}

func drawCornerBrackets(p *ui.Painter, sel ui.Rect, arm, width float32, col ui.Color) {
	p.Line(sel.X, sel.Y, sel.X+arm, sel.Y, width, col)
	p.Line(sel.X, sel.Y, sel.X, sel.Y+arm, width, col)
	p.Line(sel.X+sel.W-arm, sel.Y, sel.X+sel.W, sel.Y, width, col)
	p.Line(sel.X+sel.W, sel.Y, sel.X+sel.W, sel.Y+arm, width, col)
	p.Line(sel.X, sel.Y+sel.H-arm, sel.X, sel.Y+sel.H, width, col)
	p.Line(sel.X, sel.Y+sel.H, sel.X+arm, sel.Y+sel.H, width, col)
	p.Line(sel.X+sel.W-arm, sel.Y+sel.H, sel.X+sel.W, sel.Y+sel.H, width, col)
	p.Line(sel.X+sel.W, sel.Y+sel.H-arm, sel.X+sel.W, sel.Y+sel.H, width, col)
}

func (s *captureSession) ensureDimmedBitmap() *ui.Bitmap {
	if s.dimmedBitmap != nil {
		return s.dimmedBitmap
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
	const (
		invA = uint32(112)
		addR = uint32(1008) // 7 * 144
		addG = uint32(1296) // 9 * 144
		addB = uint32(2016) // 14 * 144
	)
	fillRows := func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			si := s.frame.PixOffset(b.Min.X, b.Min.Y+y)
			di := y * dstStride
			for x := 0; x < w; x++ {
				dstPix[di+0] = byte((uint32(srcPix[si+0])*invA + addR + 128) >> 8)
				dstPix[di+1] = byte((uint32(srcPix[si+1])*invA + addG + 128) >> 8)
				dstPix[di+2] = byte((uint32(srcPix[si+2])*invA + addB + 128) >> 8)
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
			s.dimmedBitmap = ui.NewBitmap(dst)
			return s.dimmedBitmap
		}
	}
	fillRows(0, h)
	s.dimmedBitmap = ui.NewBitmap(dst)
	return s.dimmedBitmap
}

func (s *captureSession) drawBrightCutout(p *ui.Painter, phys core.RectI, dst ui.Rect) {
	if s.shotBitmap == nil || phys.W <= 0 || phys.H <= 0 {
		return
	}
	bw, bh := s.shotBitmap.Size()
	if bw <= 0 || bh <= 0 || s.monitor.Bounds.W <= 0 || s.monitor.Bounds.H <= 0 {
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
	p.ImageRegion(s.shotBitmap, src, dst, ui.ImageOptions{})
}

func (s *captureSession) draw(p *ui.Painter, r ui.Rect) {
	if !s.firstPaintLogged && !s.openStart.IsZero() {
		s.firstPaintLogged = true
		if elapsed := time.Since(s.openStart); elapsed >= 500*time.Millisecond && s.plugin != nil && s.plugin.log() != nil {
			s.plugin.log().Warnf("pureshot overlay first paint slow: %v (accelerated=%v, rdp=%v)",
				elapsed.Round(time.Millisecond), p.Accelerated(), platform.IsRemoteSession())
		}
	}
	remote := platform.IsRemoteSession()
	reduced := !p.Accelerated() || pureui.UseReducedEffects()
	dim := ui.RGBA(7, 9, 14, 0.56)
	usedStaticDim := false
	if reduced {
		if dimBmp := s.ensureDimmedBitmap(); dimBmp != nil {
			p.Image(dimBmp, r, ui.FillBox)
			usedStaticDim = true
		} else {
			p.Image(s.shotBitmap, r, ui.FillBox)
		}
	} else {
		p.Image(s.shotBitmap, r, ui.FillBox)
	}

	live := s.displaySelection()
	if live.W >= 2 && live.H >= 2 {
		sel := s.rectToDIP(live)
		if usedStaticDim {
			s.drawBrightCutout(p, live, sel)
		} else {
			if sel.Y > r.Y {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: sel.Y - r.Y}, dim, 0)
			}
			if sel.Y+sel.H < r.Y+r.H {
				p.Fill(ui.Rect{X: r.X, Y: sel.Y + sel.H, W: r.W, H: r.Y + r.H - (sel.Y + sel.H)}, dim, 0)
			}
			if sel.X > r.X {
				p.Fill(ui.Rect{X: r.X, Y: sel.Y, W: sel.X - r.X, H: sel.H}, dim, 0)
			}
			if sel.X+sel.W < r.X+r.W {
				p.Fill(ui.Rect{X: sel.X + sel.W, Y: sel.Y, W: r.X + r.W - (sel.X + sel.W), H: sel.H}, dim, 0)
			}
		}

		if s.hasSelection() {
			if s.doc != nil {
				for _, item := range s.doc.Snapshot() {
					s.drawItem(p, item)
				}
			}
			if s.draft != nil {
				s.drawItem(p, s.draft)
			}
		}

		if !reduced && (s.mode == modeSelect || s.mode == modeResize || s.mode == modeMove) && sel.W >= 60 && sel.H >= 60 {
			gridCol := ui.RGBA(255, 255, 255, 0.20)
			p.Line(sel.X+sel.W/3, sel.Y, sel.X+sel.W/3, sel.Y+sel.H, 1, gridCol)
			p.Line(sel.X+2*sel.W/3, sel.Y, sel.X+2*sel.W/3, sel.Y+sel.H, 1, gridCol)
			p.Line(sel.X, sel.Y+sel.H/3, sel.X+sel.W, sel.Y+sel.H/3, 1, gridCol)
			p.Line(sel.X, sel.Y+2*sel.H/3, sel.X+sel.W, sel.Y+2*sel.H/3, 1, gridCol)
		}

		accent := ui.Hex("#3B82F6")
		p.Stroke(ui.Rect{X: sel.X - 0.75, Y: sel.Y - 0.75, W: sel.W + 1.5, H: sel.H + 1.5}, ui.RGBA(0, 0, 0, 0.45), 0, 1.5)
		p.Stroke(sel, accent, 0, 1.5)
		if sel.W >= 24 && sel.H >= 24 {
			arm := minf(12, minf(sel.W, sel.H)/4)
			drawCornerBrackets(p, sel, arm, 2, ui.RGBA(255, 255, 255, 0.90))
		}
		if s.hasSelection() {
			handles := []struct {
				h    resizeHandle
				x, y float32
			}{
				{handleNW, sel.X, sel.Y}, {handleN, sel.X + sel.W/2, sel.Y}, {handleNE, sel.X + sel.W, sel.Y},
				{handleW, sel.X, sel.Y + sel.H/2}, {handleE, sel.X + sel.W, sel.Y + sel.H/2},
				{handleSW, sel.X, sel.Y + sel.H}, {handleS, sel.X + sel.W/2, sel.Y + sel.H}, {handleSE, sel.X + sel.W, sel.Y + sel.H},
			}
			for _, item := range handles {
				active := s.hoverHandle == item.h || s.activeHandle == item.h
				hd := float32(8.5)
				fillCol := ui.RGB(255, 255, 255)
				strokeCol := accent
				strokeW := float32(1.5)
				if active {
					hd = 11
					fillCol = ui.Hex("#60A5FA")
					strokeCol = ui.RGB(255, 255, 255)
					strokeW = 2
				}
				dot := ui.Rect{X: item.x - hd/2, Y: item.y - hd/2, W: hd, H: hd}
				if p.Accelerated() && !pureui.UseReducedEffects() {
					p.Shadow(dot, hd/2, 0, 1, 4, 0, ui.RGBA(0, 0, 0, 0.45))
				}
				p.Fill(dot, fillCol, hd/2)
				p.Stroke(dot, strokeCol, hd/2, strokeW)
			}
		}
		if s.plugin.Config().Capture.ShowRuler {
			s.drawRuler(p, sel, live)
		}
	} else {
		if s.hoveredWindow.W >= 8 && s.hoveredWindow.H >= 8 {
			hw := s.rectToDIP(s.hoveredWindow)
			if usedStaticDim {
				s.drawBrightCutout(p, s.hoveredWindow, hw)
			} else {
				if hw.Y > r.Y {
					p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: hw.Y - r.Y}, dim, 0)
				}
				if hw.Y+hw.H < r.Y+r.H {
					p.Fill(ui.Rect{X: r.X, Y: hw.Y + hw.H, W: r.W, H: r.Y + r.H - (hw.Y + hw.H)}, dim, 0)
				}
				if hw.X > r.X {
					p.Fill(ui.Rect{X: r.X, Y: hw.Y, W: hw.X - r.X, H: hw.H}, dim, 0)
				}
				if hw.X+hw.W < r.X+r.W {
					p.Fill(ui.Rect{X: hw.X + hw.W, Y: hw.Y, W: r.X + r.W - (hw.X + hw.W), H: hw.H}, dim, 0)
				}
			}
			p.Stroke(hw, ui.RGBA(59, 130, 246, 0.35), 0, 4)
			p.Stroke(hw, ui.Hex("#60A5FA"), 0, 2)
			if hw.W >= 24 && hw.H >= 24 {
				drawCornerBrackets(p, hw, minf(12, minf(hw.W, hw.H)/4), 2, ui.RGBA(255, 255, 255, 0.90))
			}
			s.drawRuler(p, hw, s.hoveredWindow)
		} else if !usedStaticDim {
			p.Fill(r, dim, 0)
		}
		cx, cy := s.toDIP(s.cursor.X, s.cursor.Y)
		if remote {
			// Over Remote Desktop, the client renders the native CursorCrosshair at 0ms latency;
			// skip painting an extra software crosshair so hover moves inside the same window
			// require zero GPU/RDP frame updates.
		} else if reduced {
			const armLen = float32(24)
			const gap = float32(2.5)
			l0, l1 := maxf(r.X, cx-armLen), minf(r.X+r.W, cx-gap)
			r0, r1 := maxf(r.X, cx+gap), minf(r.X+r.W, cx+armLen)
			t0, t1 := maxf(r.Y, cy-armLen), minf(r.Y+r.H, cy-gap)
			b0, b1 := maxf(r.Y, cy+gap), minf(r.Y+r.H, cy+armLen)
			shadowCol := ui.RGBA(0, 0, 0, 0.35)
			lineCol := ui.RGBA(255, 255, 255, 0.52)
			if l1 > l0 {
				p.Fill(ui.Rect{X: l0, Y: cy + 1, W: l1 - l0, H: 1}, shadowCol, 0)
				p.Fill(ui.Rect{X: l0, Y: cy, W: l1 - l0, H: 1}, lineCol, 0)
			}
			if r1 > r0 {
				p.Fill(ui.Rect{X: r0, Y: cy + 1, W: r1 - r0, H: 1}, shadowCol, 0)
				p.Fill(ui.Rect{X: r0, Y: cy, W: r1 - r0, H: 1}, lineCol, 0)
			}
			if t1 > t0 {
				p.Fill(ui.Rect{X: cx + 1, Y: t0, W: 1, H: t1 - t0}, shadowCol, 0)
				p.Fill(ui.Rect{X: cx, Y: t0, W: 1, H: t1 - t0}, lineCol, 0)
			}
			if b1 > b0 {
				p.Fill(ui.Rect{X: cx + 1, Y: b0, W: 1, H: b1 - b0}, shadowCol, 0)
				p.Fill(ui.Rect{X: cx, Y: b0, W: 1, H: b1 - b0}, lineCol, 0)
			}
		} else {
			p.Fill(ui.Rect{X: cx + 1, Y: r.Y, W: 1, H: r.H}, ui.RGBA(0, 0, 0, 0.35), 0)
			p.Fill(ui.Rect{X: r.X, Y: cy + 1, W: r.W, H: 1}, ui.RGBA(0, 0, 0, 0.35), 0)
			p.Fill(ui.Rect{X: cx, Y: r.Y, W: 1, H: r.H}, ui.RGBA(255, 255, 255, 0.38), 0)
			p.Fill(ui.Rect{X: r.X, Y: cy, W: r.W, H: 1}, ui.RGBA(255, 255, 255, 0.38), 0)
		}
	}

	if s.magnifierVisible() {
		s.updateMagnifier(s.cursor)
		s.drawMagnifier(p)
	}
	if s.status != "" {
		mon := s.monitorDIPRect(s.monitorBoundsAt(s.cursor))
		w, h := p.MeasureText(0, ui.Span{Text: s.status, Size: 12})
		pill := ui.Rect{X: mon.X + 16, Y: mon.Y + 16, W: w + 34, H: h + 14}
		if p.Accelerated() && !pureui.UseReducedEffects() {
			p.Shadow(pill, 9, 0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.42))
		}
		p.Fill(pill, ui.RGBA(14, 17, 24, 0.92), 9)
		p.Stroke(pill, ui.RGBA(255, 255, 255, 0.16), 9, 1)
		p.Line(pill.X+9, pill.Y+1, pill.X+pill.W-9, pill.Y+1, 1, ui.RGBA(255, 255, 255, 0.14))
		p.Fill(ui.Rect{X: pill.X + 11, Y: pill.Y + (pill.H-6)/2, W: 6, H: 6}, ui.Hex("#22C55E"), 3)
		p.Text(pill.X+23, pill.Y+7, s.status, 12, ui.RGB(245, 247, 250))
	}
}

func (s *captureSession) drawRuler(p *ui.Painter, sel ui.Rect, phys core.RectI) {
	mon := s.monitorDIPRect(s.monitorBoundsAt(core.Point{X: float64(phys.X), Y: float64(phys.Y)}))
	text := fmt.Sprintf("%d × %d px", phys.W, phys.H)
	w, h := p.MeasureText(0, ui.Span{Text: text, Size: 11})
	pw, ph := w+26, h+10
	x := sel.X
	y := sel.Y - ph - 8
	if y < mon.Y+6 {
		y = sel.Y + 8
	}
	x = clampf(x, mon.X+6, maxf(mon.X+6, mon.X+mon.W-pw-6))
	y = clampf(y, mon.Y+6, maxf(mon.Y+6, mon.Y+mon.H-ph-6))
	pill := ui.Rect{X: x, Y: y, W: pw, H: ph}
	if p.Accelerated() && !pureui.UseReducedEffects() {
		p.Shadow(pill, 8, 0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.40))
	}
	p.Fill(pill, ui.RGBA(14, 17, 24, 0.90), 8)
	p.Stroke(pill, ui.RGBA(255, 255, 255, 0.16), 8, 1)
	p.Line(pill.X+8, pill.Y+1, pill.X+pill.W-8, pill.Y+1, 1, ui.RGBA(255, 255, 255, 0.14))
	p.Fill(ui.Rect{X: x + 9, Y: y + (ph-6)/2, W: 6, H: 6}, ui.Hex("#60A5FA"), 3)
	p.Text(x+19, y+5, text, 11, ui.RGB(245, 247, 250))
}

func (s *captureSession) drawMagnifier(p *ui.Painter) {
	if s.magnifier == nil {
		return
	}
	mon := s.monitorDIPRect(s.monitorBoundsAt(s.cursor))
	cx, cy := s.toDIP(s.cursor.X, s.cursor.Y)

	x, y := cx+18, cy+18
	if x+magCardW+10 > mon.X+mon.W {
		x = cx - magCardW - 18
	}
	if y+magCardH+10 > mon.Y+mon.H {
		y = cy - magCardH - 18
	}
	x = clampf(x, mon.X+8, maxf(mon.X+8, mon.X+mon.W-magCardW-8))
	y = clampf(y, mon.Y+8, maxf(mon.Y+8, mon.Y+mon.H-magCardH-8))

	copied := ""
	if s.copiedColorText != "" && time.Since(s.copiedColorAt) < 1500*time.Millisecond {
		copied = s.copiedColorText
	}
	drawMagnifierCard(p, x, y, s.magnifier, s.magnifierColor, s.plugin.colorFormat(), int(s.cursor.X), int(s.cursor.Y), copied)
}

func (s *captureSession) drawItem(p *ui.Painter, it *annotate.Item) {
	if it == nil {
		return
	}
	col := ui.RGBA(it.Color.R(), it.Color.G(), it.Color.B(), float32(it.Color.A())/255)
	width := float32(it.Thickness * s.scaleX())
	if width < 1 {
		width = 1
	}
	pt := func(cp core.Point) (float32, float32) {
		return s.toDIP(float64(s.selection.X)+cp.X, float64(s.selection.Y)+cp.Y)
	}
	switch it.Tool {
	case annotate.ToolRect:
		x0, y0 := pt(it.Start)
		x1, y1 := pt(it.End)
		rect := ui.Rect{X: minf(x0, x1), Y: minf(y0, y1), W: absf(x1 - x0), H: absf(y1 - y0)}
		if it.Filled {
			p.Fill(rect, ui.RGBA(it.FillColor.R(), it.FillColor.G(), it.FillColor.B(), float32(it.FillColor.A())/255), 0)
		}
		p.Stroke(rect, col, 0, width)
	case annotate.ToolEllipse:
		x0, y0 := pt(it.Start)
		x1, y1 := pt(it.End)
		cx, cy := (x0+x1)/2, (y0+y1)/2
		rx, ry := absf(x1-x0)/2, absf(y1-y0)/2
		path := ellipsePath(cx, cy, rx, ry)
		if it.Filled {
			p.FillPath(path, ui.RGBA(it.FillColor.R(), it.FillColor.G(), it.FillColor.B(), float32(it.FillColor.A())/255))
		}
		p.StrokePath(path, width, col)
	case annotate.ToolLine:
		x0, y0 := pt(it.Start)
		x1, y1 := pt(it.End)
		p.StrokePolyline([][2]float32{{x0, y0}, {x1, y1}}, width, col)
	case annotate.ToolArrow:
		x0, y0 := pt(it.Start)
		x1, y1 := pt(it.End)
		shape := annotate.ArrowGeometry(
			core.Point{X: float64(x0), Y: float64(y0)},
			core.Point{X: float64(x1), Y: float64(y1)},
			it.ResolveHeadLength()*s.scaleX(),
		)
		p.StrokePolyline([][2]float32{{x0, y0}, {float32(shape.Base.X), float32(shape.Base.Y)}}, width, col)
		tri := (&ui.Path{}).MoveTo(float32(shape.Tip.X), float32(shape.Tip.Y)).
			LineTo(float32(shape.Left.X), float32(shape.Left.Y)).
			LineTo(float32(shape.Right.X), float32(shape.Right.Y)).Close()
		p.FillPath(tri, col)
	case annotate.ToolPen:
		if len(it.Points) < 2 {
			return
		}
		pts := make([][2]float32, len(it.Points))
		for i, cp := range it.Points {
			x, y := pt(cp)
			pts[i] = [2]float32{x, y}
		}
		p.StrokePolyline(pts, width, col)
	case annotate.ToolHighlight:
		x0, y0 := pt(it.Start)
		x1, y1 := pt(it.End)
		p.StrokePolyline([][2]float32{{x0, y0}, {x1, y1}}, width, col)
	case annotate.ToolText:
		x, y := pt(it.Origin)
		size := float32(it.FontSize * s.scaleX())
		m := it.Measured
		if m.W <= 0 || m.H <= 0 {
			m = annotate.MeasureText(it.Text, it.FontSize)
		}
		if it.HasBackground {
			p.Fill(ui.Rect{X: x, Y: y, W: float32(m.W*s.scaleX()) + 4, H: float32(m.H*s.scaleY()) + 2},
				ui.RGBA(it.Background.R(), it.Background.G(), it.Background.B(), float32(it.Background.A())/255), 3)
		}
		for i, line := range strings.Split(it.Text, "\n") {
			p.Text(x+2, y+float32(i)*size*1.35, line, size, col)
		}
	case annotate.ToolMosaic:
		block := it.BlockSize
		if block <= 0 {
			block = core.DefaultMosaicBlock
		}
		r := it.Region
		x0, y0 := int(math.Floor(float64(s.selection.X)+r.X)), int(math.Floor(float64(s.selection.Y)+r.Y))
		x1, y1 := int(math.Ceil(float64(s.selection.X)+r.X+r.W)), int(math.Ceil(float64(s.selection.Y)+r.Y+r.H))
		step := int(math.Max(1, math.Round(block)))
		for yy := y0; yy < y1; yy += step {
			for xx := x0; xx < x1; xx += step {
				bx1, by1 := min(xx+step, x1), min(yy+step, y1)
				if bx1 <= xx || by1 <= yy {
					continue
				}
				var sr, sg, sb, n int
				for py := yy; py < by1; py++ {
					fy := py - s.monitor.Bounds.Y
					if fy < s.frame.Bounds().Min.Y || fy >= s.frame.Bounds().Max.Y {
						continue
					}
					for px := xx; px < bx1; px++ {
						fx := px - s.monitor.Bounds.X
						if fx < s.frame.Bounds().Min.X || fx >= s.frame.Bounds().Max.X {
							continue
						}
						c := s.frame.RGBAAt(fx, fy)
						sr, sg, sb, n = sr+int(c.R), sg+int(c.G), sb+int(c.B), n+1
					}
				}
				if n == 0 {
					continue
				}
				dx0, dy0 := s.toDIP(float64(xx), float64(yy))
				dx1, dy1 := s.toDIP(float64(bx1), float64(by1))
				p.Fill(ui.Rect{X: dx0, Y: dy0, W: dx1 - dx0, H: dy1 - dy0},
					ui.RGB(uint8(sr/n), uint8(sg/n), uint8(sb/n)), 0)
			}
		}
	case annotate.ToolBadge:
		x, y := pt(it.Center)
		radius := float32(it.Radius * s.scaleX())
		if radius <= 0 {
			radius = 14
		}
		p.Fill(ui.Rect{X: x - radius, Y: y - radius, W: radius * 2, H: radius * 2}, col, radius)
		text := fmt.Sprint(it.Number)
		tw, th := p.MeasureText(0, ui.Span{Text: text, Size: radius * 1.15})
		p.Text(x-tw/2, y-th/2, text, radius*1.15,
			ui.RGBA(it.TextColor.R(), it.TextColor.G(), it.TextColor.B(), float32(it.TextColor.A())/255))
	}
}

func ellipsePath(cx, cy, rx, ry float32) *ui.Path {
	k := float32(0.5522847498)
	kx, ky := rx*k, ry*k
	return (&ui.Path{}).MoveTo(cx+rx, cy).
		CubeTo(cx+rx, cy+ky, cx+kx, cy+ry, cx, cy+ry).
		CubeTo(cx-kx, cy+ry, cx-rx, cy+ky, cx-rx, cy).
		CubeTo(cx-rx, cy-ky, cx-kx, cy-ry, cx, cy-ry).
		CubeTo(cx+kx, cy-ry, cx+rx, cy-ky, cx+rx, cy).Close()
}

func (s *captureSession) hitWindow(p core.Point) core.RectI {
	if s.hasSelection() || !s.plugin.Config().Capture.SnapToWindows || len(s.windows) == 0 {
		return core.RectI{}
	}
	pt := image.Pt(int(p.X), int(p.Y))
	for _, w := range s.windows {
		clipped := w.Intersect(s.monitor.Bounds)
		if clipped.W < 8 || clipped.H < 8 {
			continue
		}
		if clipped.Contains(pt) {
			return clipped
		}
	}
	return core.RectI{}
}

func (s *captureSession) hitHandle(dipX, dipY float32) resizeHandle {
	if !s.hasSelection() {
		return handleNone
	}
	sel := s.selectionDIP()
	const r = float32(8)
	handles := []struct {
		h    resizeHandle
		x, y float32
	}{
		{handleNW, sel.X, sel.Y},
		{handleNE, sel.X + sel.W, sel.Y},
		{handleSE, sel.X + sel.W, sel.Y + sel.H},
		{handleSW, sel.X, sel.Y + sel.H},
		{handleN, sel.X + sel.W/2, sel.Y},
		{handleE, sel.X + sel.W, sel.Y + sel.H/2},
		{handleS, sel.X + sel.W/2, sel.Y + sel.H},
		{handleW, sel.X, sel.Y + sel.H/2},
	}
	for _, item := range handles {
		if absf(dipX-item.x) <= r && absf(dipY-item.y) <= r {
			return item.h
		}
	}
	const band = float32(5)
	inX := dipX >= sel.X-band && dipX <= sel.X+sel.W+band
	inY := dipY >= sel.Y-band && dipY <= sel.Y+sel.H+band
	nearTop := absf(dipY-sel.Y) <= band && inX
	nearBottom := absf(dipY-(sel.Y+sel.H)) <= band && inX
	nearLeft := absf(dipX-sel.X) <= band && inY
	nearRight := absf(dipX-(sel.X+sel.W)) <= band && inY
	if nearTop || nearBottom || nearLeft || nearRight {
		return handleMove
	}
	return handleNone
}

func (s *captureSession) applyResize(p core.Point) {
	orig := s.origSelection
	left, top := orig.X, orig.Y
	right, bottom := orig.X+orig.W, orig.Y+orig.H
	mon := s.monitor.Bounds
	minSize := 16
	px := int(math.Round(s.snapX(p.X)))
	py := int(math.Round(s.snapY(p.Y)))

	switch s.activeHandle {
	case handleNW:
		left = clampInt(px, mon.X, right-minSize)
		top = clampInt(py, mon.Y, bottom-minSize)
	case handleN:
		top = clampInt(py, mon.Y, bottom-minSize)
	case handleNE:
		right = clampInt(px, left+minSize, mon.X+mon.W)
		top = clampInt(py, mon.Y, bottom-minSize)
	case handleE:
		right = clampInt(px, left+minSize, mon.X+mon.W)
	case handleSE:
		right = clampInt(px, left+minSize, mon.X+mon.W)
		bottom = clampInt(py, top+minSize, mon.Y+mon.H)
	case handleS:
		bottom = clampInt(py, top+minSize, mon.Y+mon.H)
	case handleSW:
		left = clampInt(px, mon.X, right-minSize)
		bottom = clampInt(py, top+minSize, mon.Y+mon.H)
	case handleW:
		left = clampInt(px, mon.X, right-minSize)
	}
	s.selection = core.RectI{X: left, Y: top, W: right - left, H: bottom - top}
}

func (s *captureSession) applyMove(p core.Point) {
	dx := int(math.Round(p.X - s.moveOrigin.X))
	dy := int(math.Round(p.Y - s.moveOrigin.Y))
	mon := s.monitor.Bounds
	nx := clampInt(s.origSelection.X+dx, mon.X, mon.X+mon.W-s.origSelection.W)
	ny := clampInt(s.origSelection.Y+dy, mon.Y, mon.Y+mon.H-s.origSelection.H)
	s.selection = core.RectI{X: nx, Y: ny, W: s.origSelection.W, H: s.origSelection.H}
}

func (s *captureSession) cancelRemoteFlush() {
	s.remoteMoveMu.Lock()
	if s.remoteFlushTimer != nil {
		s.remoteFlushTimer.Stop()
		s.remoteFlushTimer = nil
	}
	s.remoteMoveMu.Unlock()
}

func (s *captureSession) shouldPaintPointerMove(now time.Time) bool {
	if !platform.IsRemoteSession() {
		return true
	}
	s.remoteMoveMu.Lock()
	if s.remoteLastPaintAt.IsZero() || now.Sub(s.remoteLastPaintAt) >= rdpMoveFrameInterval {
		s.remoteLastPaintAt = now
		if s.remoteFlushTimer != nil {
			s.remoteFlushTimer.Stop()
			s.remoteFlushTimer = nil
		}
		s.remoteMoveMu.Unlock()
		return true
	}
	remaining := rdpMoveFrameInterval - now.Sub(s.remoteLastPaintAt)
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

func (s *captureSession) markRemoteImmediatePaint() {
	s.remoteMoveMu.Lock()
	if s.remoteFlushTimer != nil {
		s.remoteFlushTimer.Stop()
		s.remoteFlushTimer = nil
	}
	s.remoteLastPaintAt = time.Now()
	s.remoteMoveMu.Unlock()
}

func (s *captureSession) handleInput(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputPointerMove:
		p := s.toPhysical(ev.X, ev.Y)
		s.cursor = p
		magVis := s.magnifierVisible()
		switch s.mode {
		case modeSelect:
			if !s.isClickMove(p) {
				s.badgeAddedOnClick = false
			}
			s.dragCurrent = s.snapPoint(p)
		case modeResize:
			s.badgeAddedOnClick = false
			s.applyResize(p)
		case modeMove:
			s.badgeAddedOnClick = false
			s.applyMove(p)
		case modeAnnotate:
			s.badgeAddedOnClick = false
			if s.draft != nil {
				s.updateDraft(p)
			}
		default:
			if s.hasSelection() {
				prevHover := s.hoverHandle
				s.hoverHandle = s.hitHandle(ev.X, ev.Y)
				s.hoveredWindow = core.RectI{}
				if !magVis && s.hoverHandle == prevHover {
					return false
				}
			} else {
				prevHovered := s.hoveredWindow
				s.hoverHandle = handleNone
				s.hoveredWindow = s.hitWindow(p)
				if platform.IsRemoteSession() && !magVis && s.hoveredWindow == prevHovered {
					return false
				}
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
		s.updateMagnifier(p)
		if s.textEditing {
			s.commitText()
		}
		if s.pickingColor {
			s.copyMagnifierColor()
			return true
		}
		if h := s.hitHandle(ev.X, ev.Y); h != handleNone {
			s.badgeAddedOnClick = false
			s.activeHandle = h
			s.origSelection = s.selection
			if h == handleMove {
				s.mode = modeMove
				s.moveOrigin = p
			} else {
				s.mode = modeResize
			}
			return true
		}
		if s.hasSelection() && s.selection.Contains(image.Pt(int(p.X), int(p.Y))) {
			if ev.Clicks >= 2 && s.mode == modeNone {
				if s.badgeAddedOnClick && s.doc != nil {
					s.doc.Undo()
					s.badgeAddedOnClick = false
				}
				s.finish("done")
				return true
			}
			s.badgeAddedOnClick = false
			switch s.tool {
			case annotate.ToolText:
				s.textOrigin = p
				s.textValue = ""
				s.textEditing = true
				s.invalidate()
				return true
			case annotate.ToolBadge:
				if s.doc != nil {
					num := s.doc.NextBadge()
					s.doc.Add(&annotate.Item{
						Tool: annotate.ToolBadge, Color: s.color, Thickness: s.thickness,
						Center: s.rel(p), Number: num, Radius: core.DefaultBadgeRadius,
						TextColor: core.DefaultBadgeTextColor,
					})
					s.badgeAddedOnClick = true
				}
				s.invalidate()
				return true
			}
			s.mode = modeAnnotate
			s.dragStart = s.rel(p)
			s.dragCurrent = s.dragStart
			s.draft = s.newDraft(s.dragStart)
			return true
		}
		s.selection = core.RectI{}
		s.doc = nil
		s.draft = nil
		s.textEditing = false
		s.badgeAddedOnClick = false
		s.hoverHandle = handleNone
		s.hoveredWindow = s.hitWindow(p)
		s.mode = modeSelect
		s.pressRaw = p
		s.dragStart = s.snapPoint(p)
		s.dragCurrent = s.dragStart
		return true

	case ui.InputPointerUp:
		if ev.Button == 1 {
			switch {
			case s.textEditing:
				s.cancelText()
			case s.hasSelection():
				s.resetSelection()
			default:
				s.cancel()
			}
			return true
		}
		if ev.Button != 0 {
			return false
		}
		s.markRemoteImmediatePaint()
		p := s.toPhysical(ev.X, ev.Y)
		s.cursor = p
		switch s.mode {
		case modeSelect:
			s.finalizeSelection(p)
		case modeResize:
			s.applyResize(p)
			if s.doc != nil {
				s.doc.Width, s.doc.Height = s.selection.W, s.selection.H
			}
			s.activeHandle = handleNone
		case modeMove:
			s.applyMove(p)
			s.activeHandle = handleNone
		case modeAnnotate:
			s.finalizeDraft(p)
		}
		s.mode = modeNone
		s.updateMagnifier(p)
		s.invalidate()
		return true
	}
	return false
}

func (s *captureSession) snapAxis(v, thresh float64, candidates func(func(float64))) float64 {
	if s.plugin != nil && !s.plugin.Config().Capture.SnapToWindows {
		return v
	}
	if thresh < 8.0 {
		thresh = 8.0
	}
	out := v
	dist := thresh + 1
	check := func(c float64) {
		if d := math.Abs(v - c); d < dist {
			dist, out = d, c
		}
	}
	candidates(check)
	if dist <= thresh {
		return out
	}
	return v
}

func (s *captureSession) snapX(x float64) float64 {
	return s.snapAxis(x, 8.0/s.scaleX(), func(add func(float64)) {
		for _, m := range s.allMonitors() {
			add(float64(m.Bounds.X))
			add(float64(m.Bounds.X + m.Bounds.W))
		}
		for _, w := range s.windows {
			add(float64(w.X))
			add(float64(w.X + w.W))
		}
	})
}

func (s *captureSession) snapY(y float64) float64 {
	return s.snapAxis(y, 8.0/s.scaleY(), func(add func(float64)) {
		for _, m := range s.allMonitors() {
			add(float64(m.Bounds.Y))
			add(float64(m.Bounds.Y + m.Bounds.H))
		}
		for _, w := range s.windows {
			add(float64(w.Y))
			add(float64(w.Y + w.H))
		}
	})
}

func (s *captureSession) snapPoint(p core.Point) core.Point {
	return core.Point{X: s.snapX(p.X), Y: s.snapY(p.Y)}
}

func (s *captureSession) newDraft(start core.Point) *annotate.Item {
	it := &annotate.Item{Color: s.color, Thickness: s.thickness}
	switch s.tool {
	case annotate.ToolRect, annotate.ToolEllipse:
		it.Tool = s.tool
		it.Start, it.End = start, start
		it.Filled = s.filled
		it.FillColor = s.color.WithAlpha(core.DefaultFillAlpha)
	case annotate.ToolLine:
		it.Tool = annotate.ToolLine
		it.Start, it.End = start, start
	case annotate.ToolArrow:
		it.Tool = annotate.ToolArrow
		it.Start, it.End = start, start
	case annotate.ToolPen:
		it.Tool = annotate.ToolPen
		it.Points = []core.Point{start}
	case annotate.ToolHighlight:
		it.Tool = annotate.ToolHighlight
		it.Color = core.DefaultHighlightColor
		it.Thickness = core.DefaultHighlightWidth
		it.Start, it.End = start, start
	case annotate.ToolMosaic:
		it.Tool = annotate.ToolMosaic
		it.Region = core.Rect{X: start.X, Y: start.Y}
		it.BlockSize = s.resolvedMosaicBlock()
	default:
		it.Tool = annotate.ToolRect
		it.Start, it.End = start, start
	}
	return it
}

func (s *captureSession) updateDraft(p core.Point) {
	if s.draft == nil {
		return
	}
	rel := s.rel(p)
	switch s.draft.Tool {
	case annotate.ToolPen:
		s.draft.Points = append(s.draft.Points, rel)
	case annotate.ToolMosaic:
		s.draft.Region = core.RectFromPoints(s.draft.Region.Point(), rel)
	default:
		s.draft.End = rel
	}
}

func (s *captureSession) finalizeSelection(p core.Point) {
	if s.isClickMove(p) && s.hoveredWindow.W >= 4 && s.hoveredWindow.H >= 4 {
		sel := s.hoveredWindow.Intersect(s.monitor.Bounds)
		if sel.W >= 4 && sel.H >= 4 {
			s.applyPickedSelection(sel)
			return
		}
	}
	end := s.snapPoint(p)
	r := core.RectFromPoints(s.dragStart, end)
	sel := core.RectI{
		X: int(math.Round(r.X)),
		Y: int(math.Round(r.Y)),
		W: int(math.Round(r.W)),
		H: int(math.Round(r.H)),
	}
	sel = sel.Intersect(s.monitor.Bounds)
	if sel.W < 4 || sel.H < 4 {
		s.selection = core.RectI{}
		s.doc = nil
		s.status = i18n.S("选区太小，请重新拖拽", "Selection too small, drag again")
		return
	}
	s.applyPickedSelection(sel)
}

func (s *captureSession) applyPickedSelection(sel core.RectI) {
	switch s.pickMode {
	case pickModeScroll:
		if sel.W < 60 || sel.H < 80 {
			s.selection = core.RectI{}
			s.doc = nil
			s.status = i18n.S("滚动区域太小，请重新框选（至少 60×80）", "Scroll region too small, drag at least 60×80 px")
			s.invalidate()
			return
		}
		s.selection = sel
		s.hoveredWindow = core.RectI{}
		s.startScrollFromSelection()
		return
	case pickModeOCR:
		if sel.W < 8 || sel.H < 8 {
			s.selection = core.RectI{}
			s.doc = nil
			s.status = i18n.S("文字识别区域太小，请重新框选（至少 8×8）", "OCR region too small, drag at least 8×8 px")
			s.invalidate()
			return
		}
		s.selection = sel
		s.hoveredWindow = core.RectI{}
		s.startOCRFromSelection()
		return
	}
	s.selection = sel
	s.doc = annotate.NewDocument(sel.W, sel.H)
	s.hoveredWindow = core.RectI{}
	s.status = ""
	s.invalidate()
}

func (s *captureSession) startScrollFromSelection() {
	if s.finishing || !s.hasSelection() {
		return
	}
	sel := s.selection
	if sel.W < 60 || sel.H < 80 {
		s.status = i18n.S("滚动区域太小（至少 60×80 像素）", "Scroll region must be at least 60×80 px")
		s.invalidate()
		return
	}
	plug := s.plugin
	s.finishing = true
	if s.win != nil {
		s.win.Hide()
	}
	s.closeWindow()
	if plug != nil {
		plug.StartScrollCaptureForRect(sel)
	}
}

func (s *captureSession) startOCRFromSelection() {
	if s.finishing || !s.hasSelection() || s.frame == nil {
		return
	}
	sel := s.selection
	if sel.W < 8 || sel.H < 8 {
		s.status = i18n.S("文字识别区域太小（至少 8×8 像素）", "OCR region must be at least 8×8 px")
		s.invalidate()
		return
	}
	crop := image.Rect(
		sel.X-s.monitor.Bounds.X, sel.Y-s.monitor.Bounds.Y,
		sel.X-s.monitor.Bounds.X+sel.W, sel.Y-s.monitor.Bounds.Y+sel.H,
	).Intersect(s.frame.Bounds())
	if crop.Empty() {
		return
	}
	cropped := ocr.ToRGBA(s.frame.SubImage(crop))
	plug := s.plugin
	s.finishing = true
	if s.win != nil {
		s.win.Hide()
	}
	s.closeWindow()
	if plug != nil && cropped != nil {
		plug.StartOCRForImage(cropped)
	}
}

func (s *captureSession) startQRFromSelection() {
	if s.finishing || !s.hasSelection() || s.frame == nil {
		return
	}
	sel := s.selection
	if sel.W < 8 || sel.H < 8 {
		s.status = i18n.S("二维码识别区域太小（至少 8×8 像素）", "QR scan region must be at least 8×8 px")
		s.invalidate()
		return
	}
	crop := image.Rect(
		sel.X-s.monitor.Bounds.X, sel.Y-s.monitor.Bounds.Y,
		sel.X-s.monitor.Bounds.X+sel.W, sel.Y-s.monitor.Bounds.Y+sel.H,
	).Intersect(s.frame.Bounds())
	if crop.Empty() {
		return
	}
	cropped := ocr.ToRGBA(s.frame.SubImage(crop))
	plug := s.plugin
	s.finishing = true
	if s.win != nil {
		s.win.Hide()
	}
	s.closeWindow()
	if plug != nil && cropped != nil {
		plug.ShowQRWindowForImage(cropped)
	}
}

func (s *captureSession) startRecordFromSelection() {
	if s.finishing || !s.hasSelection() {
		return
	}
	plug := s.plugin
	if plug == nil || !plug.canScreenRecord() {
		return
	}
	sel := s.selection
	if sel.W < 64 || sel.H < 64 {
		s.status = i18n.S("录屏区域太小（至少 64×64 像素）", "Record region must be at least 64×64 px")
		s.invalidate()
		return
	}
	s.finishing = true
	s.closeWindow()
	plug.mu.RLock()
	h := plug.host
	plug.mu.RUnlock()
	if h != nil && h.Bus() != nil {
		if err := purekit.CallScreenRecordRegion(context.Background(), h.Bus(), sel); err != nil && !plug.headless() {
			plug.notifyRich(purekit.Notification{
				Title: i18n.S("录屏启动失败", "Failed to Start Recording"),
				Body:  err.Error(),
				Kind:  purekit.NotifyError,
				Icon:  pureui.IconVideoRec,
			})
		}
	}
}

func (s *captureSession) finalizeDraft(p core.Point) {
	if s.draft == nil {
		return
	}
	if s.draft.Tool == annotate.ToolPen {
		s.draft.Points = append(s.draft.Points, s.rel(p))
	} else if s.draft.Tool == annotate.ToolMosaic {
		s.draft.Region = core.RectFromPoints(s.draft.Region.Point(), s.rel(p))
	} else {
		s.draft.End = s.rel(p)
	}
	valid := true
	switch s.draft.Tool {
	case annotate.ToolRect, annotate.ToolEllipse, annotate.ToolMosaic:
		valid = s.draft.Bounds().W >= 2 && s.draft.Bounds().H >= 2
	case annotate.ToolLine, annotate.ToolArrow, annotate.ToolHighlight:
		valid = math.Hypot(s.draft.End.X-s.draft.Start.X, s.draft.End.Y-s.draft.Start.Y) >= 2
	case annotate.ToolPen:
		valid = len(s.draft.Points) >= 2
	}
	if valid && s.doc != nil {
		s.doc.Add(s.draft)
	}
	s.draft = nil
	s.invalidate()
}

func (s *captureSession) magnifierVisible() bool {
	if s.textEditing {
		return false
	}
	if s.pickingColor {
		return true
	}
	if platform.IsRemoteSession() {
		return false
	}
	return s.plugin != nil && s.plugin.Config().Capture.ShowMagnifier &&
		((s.mode == modeNone && !s.hasSelection()) || s.mode == modeSelect || s.mode == modeResize)
}

func (s *captureSession) toggleColorPicker() {
	s.pickingColor = !s.pickingColor
	if s.pickingColor {
		s.magnifierPX = math.MinInt
		s.magnifierPY = math.MinInt
		s.updateMagnifier(s.cursor)
		s.status = i18n.S("取色笔已开启：点击或按 C 复制，Tab 切换格式，Esc 退出", "Color picker active: click or press C to copy, Tab for format, Esc to exit")
	} else {
		s.status = ""
	}
	s.invalidate()
}

func (s *captureSession) cycleColorFormat() {
	next := s.plugin.cycleColorFormat()
	s.status = i18n.F("取色格式已切换为 %s", "Color format: %s", next.Label())
	s.invalidate()
}

func (s *captureSession) updateMagnifier(p core.Point) {
	if s.frame == nil || !s.magnifierVisible() {
		return
	}
	cx, cy := int(math.Round(p.X))-s.monitor.Bounds.X, int(math.Round(p.Y))-s.monitor.Bounds.Y
	if cx == s.magnifierPX && cy == s.magnifierPY {
		return
	}
	s.magnifierPX, s.magnifierPY = cx, cy
	if s.magnifierBuf == nil {
		s.magnifierBuf = image.NewRGBA(image.Rect(0, 0, magBitmapDim, magBitmapDim))
	}
	if s.magnifier == nil {
		s.magnifier = ui.NewBitmap(s.magnifierBuf)
		s.magnifier.Pixelated()
	}
	s.magnifierColor = fillMagnifierBuffer(s.frame, s.magnifierBuf, cx, cy)
	s.magnifier.Update(s.magnifierBuf)
}

func (s *captureSession) copyMagnifierColor() {
	val := formatColor(s.magnifierColor, s.plugin.colorFormat())
	if s.plugin != nil {
		if err := s.plugin.copyEphemeralText(val); err != nil {
			s.status = i18n.S("复制色值失败: ", "Failed to copy color: ") + err.Error()
			s.invalidate()
			return
		}
	}
	s.copiedColorText = val
	s.copiedColorAt = time.Now()
	s.status = i18n.S("已复制色值 ", "Copied color ") + val
	s.invalidate()
}

func (s *captureSession) toolbarPosition(dockW, dockH float32) (left, top float32) {
	mon := s.monitorDIPRect(s.monitorBoundsForRect(s.selection))
	const margin = float32(12)
	sel := s.selectionDIP()

	left = sel.X + (sel.W-dockW)/2
	left = clampf(left, mon.X+margin, maxf(mon.X+margin, mon.X+mon.W-dockW-margin))

	below := sel.Y + sel.H + margin
	above := sel.Y - dockH - margin
	switch {
	case below+dockH <= mon.Y+mon.H-margin:
		top = below
	case above >= mon.Y+margin:
		top = above
	default:
		top = maxf(mon.Y+margin, mon.Y+mon.H-dockH-16)
	}
	top = clampf(top, mon.Y+margin, maxf(mon.Y+margin, mon.Y+mon.H-dockH-margin))
	return left, top
}

func (s *captureSession) toolbar(c *ui.Context, pal pureui.Palette) {
	mon := s.monitorDIPRect(s.monitorBoundsForRect(s.selection))
	maxDockW := minf(1080, maxf(240, mon.W-24))
	estW := s.dockW
	if estW <= 0 || estW > maxDockW {
		estW = minf(980, maxDockW)
	}
	estH := s.dockH
	if estH <= 0 {
		estH = 92
	}
	left, top := s.toolbarPosition(estW, estH)

	dock := ui.Column(c.Key("shot-toolbar-dock")).Absolute().Left(left).Top(top).MaxWidth(maxDockW).
		Padding(8, 10).Gap(7).Radius(16).
		Material(pureui.HudGlass(pal.HudTint)).
		Border(1, ui.RGBA(0, 0, 0, 0.28)).
		Transition(ui.ElementTransition{
			Colors:   true,
			Enter:    &ui.Motion{Y: 6, Scale: 0.97},
			Duration: 150 * time.Millisecond,
			Ease:     ui.EaseOut,
		})
	if !pureui.UseReducedEffects() {
		dock.Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.55))
	}

	dock.Children(func() {
		// Primary dock row: 9 tools rail | Undo/Redo/Reset rail | Actions
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(3).Gap(2).Radius(10).Background(pal.HudWell).Children(func() {
				for i, tool := range annotate.Tools {
					tip := fmt.Sprintf("%s (%d)", annotate.ToolLabel(tool), i+1)
					btn := pureui.HudIconButton(c, toolIcon(tool), annotate.ToolLabel(tool), tip, !s.pickingColor && s.tool == tool, false, false, pal)
					btn.OnClick(func() {
						s.pickingColor = false
						s.tool = tool
						s.badgeAddedOnClick = false
						s.invalidate()
					})
				}
			})

			ui.Box(c).Width(1).Height(20).Background(pal.HudDivider)

			ui.Row(c).Padding(3).Gap(2).Radius(10).Background(pal.HudWell).Children(func() {
				canUndo, canRedo := false, false
				if s.doc != nil {
					canUndo, canRedo = s.doc.CanUndo(), s.doc.CanRedo()
				}
				pureui.HudIconButton(c, pureui.IconUndo, i18n.S("撤销", "Undo"), i18n.S("撤销 (Ctrl+Z)", "Undo (Ctrl+Z)"), false, !canUndo, false, pal).OnClick(s.undo)
				pureui.HudIconButton(c, pureui.IconRedo, i18n.S("重做", "Redo"), i18n.S("重做 (Ctrl+Y)", "Redo (Ctrl+Y)"), false, !canRedo, false, pal).OnClick(s.redo)
				pureui.HudIconButton(c, pureui.IconRotateCcw, i18n.S("重选", "Reselect"), i18n.S("重新框选区域", "Reselect region"), false, false, false, pal).OnClick(s.resetSelection)
			})

			ui.Box(c).Width(1).Height(20).Background(pal.HudDivider)

			ui.Row(c).Padding(3).Gap(2).Radius(10).Background(pal.HudWell).AlignItems(ui.Center).Children(func() {
				pureui.HudIconButton(c, pureui.IconScrollLong, i18n.S("长截图", "Scroll"), i18n.S("滚动长截图 (L)", "Scrolling capture (L)"), false, false, false, pal).OnClick(s.startScrollFromSelection)
				pureui.HudIconButton(c, pureui.IconScanText, i18n.S("提取文字", "OCR"), i18n.S("提取选中区域文字 (O)", "Extract text from selection (O)"), false, false, false, pal).OnClick(s.startOCRFromSelection)
				pureui.HudIconButton(c, pureui.IconQRCode, i18n.S("识别二维码", "Scan QR"), i18n.S("识别选中区域二维码 (Q)", "Scan QR code in selection (Q)"), false, false, false, pal).OnClick(s.startQRFromSelection)
				pureui.HudIconButton(c, pureui.IconPipette, i18n.S("取色笔", "Color Picker"), i18n.S("取色笔 (I) · C 复制 · Tab 切换格式", "Color picker (I) · C copy · Tab format"), s.pickingColor, false, false, pal).OnClick(s.toggleColorPicker)
				if s.plugin != nil && s.plugin.canScreenRecord() {
					pureui.HudIconButton(c, pureui.IconVideoRec, i18n.S("录屏(测试)", "Record (Beta)"), i18n.S("录制选中区域（测试功能） (R)", "Record selected region (Beta) (R)"), false, false, false, pal).OnClick(s.startRecordFromSelection)
				}
			})

			ui.Box(c).Width(1).Height(20).Background(pal.HudDivider)

			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Padding(3).Gap(2).Radius(10).Background(pal.HudWell).AlignItems(ui.Center).Children(func() {
					pureui.HudIconButton(c, pureui.IconCopy, i18n.S("复制", "Copy"), i18n.S("复制到剪贴板 (Ctrl+C)", "Copy to clipboard (Ctrl+C)"), false, false, false, pal).OnClick(func() { s.finish("copy") })
					pureui.HudIconButton(c, pureui.IconSave, i18n.S("保存", "Save"), i18n.S("保存到文件 (Ctrl+S)", "Save to file (Ctrl+S)"), false, false, false, pal).OnClick(func() { s.finish("save") })
					pureui.HudIconButton(c, pureui.IconPin, i18n.S("贴图", "Pin"), i18n.S("贴到桌面", "Pin to screen"), false, false, false, pal).OnClick(func() { s.finish("pin") })
				})
				defLabel := captureActionLabel(s.plugin.Config().Capture.DefaultAction)
				doneBtn := ui.ButtonBase(c).Size(30, 28).Radius(8).Center().
					Label(i18n.S("完成", "Done")).Tooltip(i18n.F("完成截图 · %s (双击 / Enter)", "Finish capture · %s (Double-click / Enter)", defLabel)).
					Transition(pureui.HoverTransition)
				if !pureui.UseReducedEffects() {
					doneBtn.Shadow(0, 3, 10, 0, ui.RGBA(59, 130, 246, 0.42))
				}
				if doneBtn.Pressed() {
					doneBtn.Background(pal.AccentPressed)
				} else if doneBtn.Hovered() {
					doneBtn.Gradient(pal.AccentHover, pal.Accent, 135)
				} else {
					doneBtn.Gradient(pal.Accent, pal.AccentEnd, 135)
				}
				doneBtn.Children(func() {
					ui.Icon(c, pureui.IconCheck).Size(14, 14).TextColor(pal.AccentText)
				})
				doneBtn.OnClick(func() { s.finish("done") })
				pureui.HudIconButton(c, pureui.IconClose, i18n.S("取消", "Cancel"), i18n.S("退出截图 (Esc)", "Cancel capture (Esc)"), false, false, true, pal).OnClick(s.cancel)
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(ui.RGBA(255, 255, 255, 0.08))

		// Contextual properties sub-row
		ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(3, 6).Gap(5).Radius(999).Background(pal.HudWell).AlignItems(ui.Center).Children(func() {
				for i, col := range core.Palette {
					colUI := ui.RGBA(col.R(), col.G(), col.B(), float32(col.A())/255)
					swatch := ui.ButtonBase(c).Size(18, 18).Radius(9).Label(i18n.F("颜色 %d", "Color %d", i+1)).
						Background(colUI).Transition(pureui.HoverTransition)
					if s.color == col {
						swatch.Border(2, ui.RGB(255, 255, 255))
						if !pureui.UseReducedEffects() {
							swatch.Shadow(0, 0, 8, 0, colUI.Alpha(0.75))
						}
					} else {
						swatch.Border(1, ui.RGBA(255, 255, 255, 0.34))
					}
					swatch.OnClick(func() {
						s.color = col
						s.invalidate()
					})
				}
			})

			ui.Row(c).Padding(2, 4).Gap(2).Radius(8).Background(pal.HudWell).AlignItems(ui.Center).Children(func() {
				for _, th := range core.Thicknesses {
					active := s.thickness == th
					btn := ui.ButtonBase(c).Size(24, 24).Radius(6).Center().Label(i18n.F("粗细 %.0f", "Width %.0f", th)).
						Tooltip(i18n.F("线宽 %.0f px", "Stroke %.0f px", th)).Transition(pureui.HoverTransition)
					if active {
						btn.Background(pal.AccentSoft)
					} else if btn.Hovered() {
						btn.Background(pal.HudHover)
					}
					dotSize := clampf(float32(th)+3, 4, 14)
					btn.Children(func() {
						dotCol := pal.HudText
						if active {
							lum := 0.299*float32(s.color.R()) + 0.587*float32(s.color.G()) + 0.114*float32(s.color.B())
							if lum > 70 {
								dotCol = ui.RGBA(s.color.R(), s.color.G(), s.color.B(), 1)
							} else {
								dotCol = pal.AccentHover
							}
						}
						ui.Box(c).Size(dotSize, dotSize).Radius(dotSize / 2).Background(dotCol)
					})
					btn.OnClick(func() {
						s.thickness = th
						s.invalidate()
					})
				}
			})

			switch s.tool {
			case annotate.ToolRect, annotate.ToolEllipse:
				s.toggleChip(c, pureui.IconFill, i18n.S("填充", "Fill"), s.filled, pal, func() {
					s.filled = !s.filled
					s.invalidate()
				})
			case annotate.ToolText:
				ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
					for _, fs := range []float64{16, 20, 28, 36} {
						s.optionChip(c, fmt.Sprintf("%.0f", fs), s.resolvedFontSize() == fs, pal, func() {
							s.fontSize = fs
							s.invalidate()
						})
					}
				})
				s.toggleChip(c, pureui.IconTextBg, i18n.S("文字背景", "Text BG"), s.textHasBg, pal, func() {
					s.textHasBg = !s.textHasBg
					s.invalidate()
				})
			case annotate.ToolMosaic:
				ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
					for _, preset := range []struct {
						label string
						size  float64
					}{
						{i18n.S("细", "Fine"), 8},
						{i18n.S("中", "Med"), 12},
						{i18n.S("粗", "Coarse"), 20},
					} {
						s.optionChip(c, preset.label, s.resolvedMosaicBlock() == preset.size, pal, func() {
							s.mosaicBlock = preset.size
							s.invalidate()
						})
					}
				})
			}

			ui.Spacer(c)

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				telemetry := fmt.Sprintf("#%02X%02X%02X · %.0fpx", s.color.R(), s.color.G(), s.color.B(), s.thickness)
				ui.Text(c, telemetry).FontSize(10).FontWeight(500).SingleLine().TextColor(pal.HudMuted)
			})
		})
	})

	if b := dock.Bounds(); b.W > 0 && b.H > 0 {
		s.dockW, s.dockH = b.W, b.H
	}
}

func (s *captureSession) toggleChip(c *ui.Context, icon *ui.SVG, label string, on bool, pal pureui.Palette, fn func()) {
	b := ui.ButtonBase(c).Size(24, 24).Radius(7).Center().Label(label).Tooltip(label)
	bg := pal.HudWell
	fg := pal.HudText
	if on {
		bg = pal.AccentSoft
		fg = pal.AccentHover
	} else if b.Hovered() {
		bg = pal.HudHover
	}
	b.Background(bg)
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).TextColor(fg)
		} else {
			ui.Text(c, label).FontSize(10.5).FontWeight(500).SingleLine().TextColor(fg)
		}
	})
	b.OnClick(fn)
}

func (s *captureSession) optionChip(c *ui.Context, label string, on bool, pal pureui.Palette, fn func()) {
	b := ui.ButtonBase(c).Padding(3, 7).Radius(7).Center().Label(label)
	bg := pal.HudWell
	fg := pal.HudText
	if on {
		bg = pal.Accent
		fg = pal.AccentText
	} else if b.Hovered() {
		bg = pal.HudHover
	}
	b.Background(bg)
	b.Children(func() {
		ui.Text(c, label).FontSize(10).FontWeight(600).SingleLine().TextColor(fg)
	})
	b.OnClick(fn)
}

func (s *captureSession) textEditor(c *ui.Context, pal pureui.Palette) {
	mon := s.monitorDIPRect(s.monitorBoundsAt(s.textOrigin))
	x, y := s.toDIP(s.textOrigin.X, s.textOrigin.Y)
	const w = float32(308)
	const h = float32(128)
	x = clampf(x, mon.X+8, maxf(mon.X+8, mon.X+mon.W-w-8))
	y = clampf(y+14, mon.Y+8, maxf(mon.Y+8, mon.Y+mon.H-h-8))
	colUI := ui.RGBA(s.color.R(), s.color.G(), s.color.B(), 1)
	borderCol := ui.RGBA(s.color.R(), s.color.G(), s.color.B(), 0.85)
	editorCard := ui.Column(c).Absolute().Left(x).Top(y).Width(w).Padding(11).Gap(9).Radius(12).
		Material(pureui.HudGlass(ui.RGBA(16, 19, 27, 0.94))).
		Border(1.5, borderCol)
	if !pureui.UseReducedEffects() {
		editorCard.Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.52))
	}
	editorCard.Children(func() {
		input := ui.TextInput(c, &s.textValue).AutoFocus().Placeholder(i18n.S("输入文字，Enter 确认", "Enter text, press Enter"))
		if input.Submitted() {
			s.commitText()
			return
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(10, 10).Radius(5).Background(colUI).Border(1, ui.RGBA(255, 255, 255, 0.45))
			ui.Text(c, fmt.Sprintf("%.0f px", s.resolvedFontSize())).FontSize(10).TextColor(pal.HudMuted)
			ui.Spacer(c)
			ui.Button(c, i18n.S("取消", "Cancel")).FontSize(11).OnClick(s.cancelText)
			ui.PrimaryButton(c, i18n.S("确定", "OK")).FontSize(11).OnClick(s.commitText)
		})
	})
}

func (s *captureSession) commitText() {
	if strings.TrimSpace(s.textValue) != "" && s.doc != nil {
		text := s.textValue
		fs := s.resolvedFontSize()
		item := &annotate.Item{
			Tool: annotate.ToolText, Color: s.color, Thickness: s.thickness,
			Origin: s.rel(s.textOrigin), Text: text, FontSize: fs,
			HasBackground: s.textHasBg, Background: core.DefaultTextBackground,
			Measured: annotate.MeasureText(text, fs),
		}
		s.doc.Add(item)
	}
	s.textValue = ""
	s.textEditing = false
	s.invalidate()
}

func (s *captureSession) cancelText() {
	s.textValue = ""
	s.textEditing = false
	s.invalidate()
}

func (s *captureSession) undo() {
	if s.doc != nil {
		s.doc.Undo()
		s.invalidate()
	}
}

func (s *captureSession) redo() {
	if s.doc != nil {
		s.doc.Redo()
		s.invalidate()
	}
}

func (s *captureSession) resetSelection() {
	s.selection = core.RectI{}
	s.doc = nil
	s.draft = nil
	s.textEditing = false
	s.textValue = ""
	s.hoverHandle = handleNone
	s.activeHandle = handleNone
	s.magnifierPX = math.MinInt
	s.magnifierPY = math.MinInt
	s.status = ""
	s.invalidate()
}

func (s *captureSession) cancel() {
	s.closed = true
	if s.win != nil {
		s.win.Close()
	}
}

func (s *captureSession) finish(target string) {
	if s.finishing || !s.hasSelection() {
		return
	}
	s.finishing = true
	crop := image.Rect(
		s.selection.X-s.monitor.Bounds.X, s.selection.Y-s.monitor.Bounds.Y,
		s.selection.X-s.monitor.Bounds.X+s.selection.W, s.selection.Y-s.monitor.Bounds.Y+s.selection.H,
	)
	complete := func(res *ShotResult, err error) {
		if s.closed {
			return
		}
		if err != nil {
			s.finishing = false
			s.status = i18n.S("处理失败: ", "Processing failed: ") + err.Error()
			s.invalidate()
			return
		}
		defAction := s.plugin.Config().Capture.DefaultAction
		needSave := target == "save" ||
			(target == "done" && (defAction == config.CaptureActionSave || defAction == config.CaptureActionCopyAndSave))
		if needSave && res.SavedPath == "" {
			s.finishing = false
			s.status = i18n.S("保存失败，请检查保存目录", "Save failed, please check save folder")
			s.invalidate()
			return
		}
		if res.ShouldPin && res.PinImage != nil {
			if !s.plugin.headless() {
				s.plugin.ShowPinImage(res.PinImage)
			}
		} else if !s.plugin.headless() && res.SavedPath != "" && (target == "save" || target == "done") {
			s.plugin.notifyRich(purekit.Notification{
				Title:    i18n.S("截图已保存", "Screenshot Saved"),
				Body:     filepath.Base(res.SavedPath),
				Kind:     purekit.NotifySuccess,
				Icon:     pureui.IconCrop,
				FilePath: res.SavedPath,
			})
		}
		s.closeWindow()
	}
	if s.plugin.headless() {
		res, err := s.plugin.capture.Complete(s.frame, crop, s.doc, target)
		complete(res, err)
		return
	}
	go func() {
		res, err := s.plugin.capture.Complete(s.frame, crop, s.doc, target)
		mygo.RunOnMain(func() { complete(res, err) })
	}()
}

func captureActionLabel(action string) string {
	switch action {
	case config.CaptureActionSave:
		return i18n.S("保存到文件", "Save")
	case config.CaptureActionCopyAndSave:
		return i18n.S("复制并保存", "Copy & Save")
	case config.CaptureActionPin:
		return i18n.S("贴到桌面", "Pin")
	default:
		return i18n.S("复制到剪贴板", "Copy")
	}
}

func (s *captureSession) closeWindow() {
	s.cancelRemoteFlush()
	s.closed = true
	if s.win != nil {
		s.win.Close()
	}
}

// Close shuts down the capture overlay.
func (s *captureSession) Close() {
	s.closeWindow()
}

// CaptureWholeScreen captures the display under the cursor, copies it and
// records it without opening the overlay.
func (a *Plugin) CaptureWholeScreen() {
	mon, err := platform.MonitorAtCursor()
	if err != nil {
		if a.log() != nil {
			a.log().Errorf("整屏截图：找不到显示器: %v", err)
		}
		return
	}
	settings := a.Config()
	go func() {
		frame, err := platform.CaptureMonitor(mon, settings.Capture.IncludeCursor)
		if err != nil {
			if a.log() != nil {
				a.log().Errorf("整屏截图：冻结屏幕失败: %v", err)
			}
			mygo.RunOnMain(func() {
				a.notifyRich(purekit.Notification{
					Title: i18n.S("截图失败", "Capture Failed"),
					Body:  err.Error(),
					Kind:  purekit.NotifyError,
					Icon:  pureui.IconCrop,
				})
			})
			return
		}
		doc := annotate.NewDocument(frame.Bounds().Dx(), frame.Bounds().Dy())
		res, err := a.capture.Complete(frame, frame.Bounds(), doc, "copy")
		if err != nil && a.log() != nil {
			a.log().Errorf("整屏截图：保存失败: %v", err)
		}
		mygo.RunOnMain(func() {
			if err != nil {
				a.notifyRich(purekit.Notification{
					Title: i18n.S("截图失败", "Capture Failed"),
					Body:  err.Error(),
					Kind:  purekit.NotifyError,
					Icon:  pureui.IconCrop,
				})
				return
			}
			body := fmt.Sprintf("%d × %d", res.Width, res.Height)
			if res.SavedPath != "" {
				body = fmt.Sprintf("%d × %d · %s", res.Width, res.Height, filepath.Base(res.SavedPath))
			}
			a.notifyRich(purekit.Notification{
				Title:    i18n.S("截图已复制", "Screenshot Copied"),
				Body:     body,
				Kind:     purekit.NotifySuccess,
				Icon:     pureui.IconCrop,
				FilePath: res.SavedPath,
			})
		})
	}()
}

func (s *captureSession) invalidate() {
	if s.win != nil {
		s.win.Invalidate()
	}
}

func clampf(v, lo, hi float32) float32 {
	if lo > hi {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxf(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

func minf(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func absf(a float32) float32 {
	if a < 0 {
		return -a
	}
	return a
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func clampInt(v, lo, hi int) int {
	if lo > hi {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func toolIcon(t annotate.Tool) *ui.SVG {
	switch t {
	case annotate.ToolRect:
		return pureui.IconToolRect
	case annotate.ToolEllipse:
		return pureui.IconToolEllipse
	case annotate.ToolLine:
		return pureui.IconToolLine
	case annotate.ToolArrow:
		return pureui.IconToolArrow
	case annotate.ToolPen:
		return pureui.IconToolPen
	case annotate.ToolHighlight:
		return pureui.IconToolHighlight
	case annotate.ToolText:
		return pureui.IconToolText
	case annotate.ToolMosaic:
		return pureui.IconToolMosaic
	case annotate.ToolBadge:
		return pureui.IconToolBadge
	default:
		return pureui.IconToolRect
	}
}
