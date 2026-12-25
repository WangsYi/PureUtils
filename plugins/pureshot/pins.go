package pureshot

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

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

const (
	pinHUDHeight        = 36
	pinHUDStandardWidth = 208
	pinHUDOpacityWidth  = 246
	pinHUDOCRWidthDelta        = 30
	pinHUDQRWidthDelta         = 30
	pinHUDEyedropperWidthDelta = 30
	pinWheelZoomStep           = 1.10
	pinZoomSnapTolerance       = 0.045
	pinHUDGap           = 6
	pinHUDHideGrace     = 260 * time.Millisecond
)

var (
	pinZoomSpring = ui.Animation{
		Spring: ui.SpringOptions{
			Duration:  210 * time.Millisecond,
			Bounce:    0.0,
			Precision: 0.0005,
		},
	}
	pinHUDFadeTransition = ui.ElementTransition{
		Colors:   true,
		Enter:    &ui.Motion{Y: 4, Scale: 0.96},
		Exit:     &ui.Motion{Y: 4, Scale: 0.96},
		Duration: 160 * time.Millisecond,
		Ease:     ui.EaseOut,
	}
)

type pinWindow struct {
	plugin *Plugin
	win    *mygo.Window

	img                 image.Image
	bitmap              *ui.Bitmap
	text                string
	baseW               int
	baseH               int
	zoom                float64
	targetZoom          float64
	displayZoom         float64
	displayPanX         float64
	displayPanY         float64
	zoomAnchorX         float64
	zoomAnchorY         float64
	zoomNormX           float64
	zoomNormY           float64
	zoomAnimActive      bool
	zoomAnimInitialized bool
	dark                bool

	natW   int
	natH   int
	width  int
	height int
	scale  float64

	opacity     float64
	alwaysOnTop bool
	passthrough bool
	closed      bool

	dragging        bool
	dragStartCursor mygo.Point
	dragStartBounds mygo.Rectangle

	panX            float64
	panY            float64
	panning         bool
	panStartX       float32
	panStartY       float32
	panStartOffsetX float64
	panStartOffsetY float64
	maxViewportW    int
	maxViewportH    int

	hasIdealPos bool
	idealX      float64
	idealY      float64
	lastSetX    int
	lastSetY    int
	lastSetW    int
	lastSetH    int
	hasZoomRest bool
	zoomRestX   int
	zoomRestY   int

	hudWin        *mygo.Window
	hudVisible    bool
	hudW          int
	hudH          int
	hudAnchorW    int
	hudAnchorH    int
	pinHovered    bool
	hudHovered    bool
	hudSyncQueued atomic.Bool
	hudHideTimer  *time.Timer

	pickingColor       bool
	colorImg           *image.RGBA
	colorMag           *ui.Bitmap
	colorMagBuf        *image.RGBA
	colorPX            int
	colorPY            int
	colorVal           color.RGBA
	colorCopiedText    string
	colorCopiedAt      time.Time
	colorFlyout        *mygo.Window
	colorFlyoutVisible bool
	colorSyncQueued    atomic.Bool
}

// proportionalSize computes proportional dimensions from natW×natH at display
// scale and zoom factor, keeping the shorter side at least minSide when non-zero.
func proportionalSize(natW, natH int, scale, factor float64, minSide int) (int, int) {
	if natW <= 0 || natH <= 0 {
		return minSide, minSide
	}
	if scale <= 0 {
		scale = 1
	}
	w := float64(natW) / scale * factor
	h := float64(natH) / scale * factor
	if w < float64(minSide) || h < float64(minSide) {
		up := math.Max(float64(minSide)/math.Max(w, 1), float64(minSide)/math.Max(h, 1))
		w *= up
		h *= up
	}
	return int(math.Round(w)), int(math.Round(h))
}

// ShowPinImage creates a floating, always-on-top image window.
func (a *Plugin) ShowPinImage(img image.Image) {
	a.ShowPinImageAt(img, 0)
}

// ShowPinImageAt creates a floating, always-on-top image window staggered by cascade.
func (a *Plugin) ShowPinImageAt(img image.Image, cascade int) {
	if img == nil {
		return
	}
	if a.pinsHidden {
		a.TogglePins()
	}
	s := a.Config()
	b := img.Bounds()
	natW, natH := b.Dx(), b.Dy()
	scale := 1.0
	w, h := proportionalSize(natW, natH, scale, 1, 40)
	if a.headless() {
		initZ := float64(w) / math.Max(float64(natW)/scale, 1)
		p := &pinWindow{
			plugin: a, img: img,
			zoom:        initZ,
			targetZoom:  initZ,
			displayZoom: initZ,
			natW:        natW, natH: natH, width: w, height: h, scale: scale,
			opacity: s.Pins.Opacity, alwaysOnTop: s.Pins.AlwaysOnTop,
		}
		a.pins[p] = true
		a.recordPin(pinnedRecord{IsImage: true, Width: natW, Height: natH, Cascade: cascade})
		a.rebuildTray()
		return
	}
	display := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	wa := display.WorkArea
	if display.ScaleFactor > 0 {
		scale = display.ScaleFactor
		w, h = proportionalSize(natW, natH, scale, 1, 40)
	}
	maxW, maxH := wa.Width*3/4, wa.Height*3/4
	if maxW > 0 && maxH > 0 && (w > maxW || h > maxH) {
		f := math.Min(float64(maxW)/float64(w), float64(maxH)/float64(h))
		w, h = int(math.Round(float64(w)*f)), int(math.Round(float64(h)*f))
	}
	initZ := float64(w) / math.Max(float64(natW)/scale, 1)
	p := &pinWindow{
		plugin: a, img: img, bitmap: ui.NewBitmap(img),
		zoom:        initZ,
		targetZoom:  initZ,
		displayZoom: initZ,
		natW:        natW, natH: natH, width: w, height: h, scale: scale,
		opacity: s.Pins.Opacity, alwaysOnTop: s.Pins.AlwaysOnTop,
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           i18n.S("贴图", "Pin"),
		Width:           w,
		Height:          h,
		Frameless:       true,
		DisableResize:   true,
		AlwaysOnTop:     p.alwaysOnTop,
		SkipTaskbar:     true,
		CornerRadius:    10,
		BackgroundColor: "#000000",
		Content:         ui.View(p.view),
	})
	p.win = win
	win.OnClosed(p.handleClosed)
	a.pins[p] = true
	a.recordPin(pinnedRecord{IsImage: true, Width: natW, Height: natH, Cascade: cascade})
	p.placeNearCursor(cascade)
	win.Show()
	win.SetOpacity(p.opacity)
	win.SetAlwaysOnTop(p.alwaysOnTop)
	a.rebuildTray()
	if a.log() != nil {
		a.log().Infof("贴图 %dx%d", natW, natH)
	}
}

func (p *pinWindow) handleClosed() {
	hadImage := p.img != nil || p.bitmap != nil
	p.closed = true
	p.closeHUD()
	p.closeColorFlyout()
	p.colorImg = nil
	p.colorMag = nil
	p.colorMagBuf = nil
	p.img = nil
	p.bitmap = nil
	p.text = ""
	a := p.plugin
	if a == nil {
		return
	}
	delete(a.pins, p)
	if len(a.pins) == 0 {
		a.pinsHidden = false
		a.resetPinSequence()
	}
	a.rebuildTray()
	if hadImage {
		a.schedulePostCaptureTrim()
	}
	a.notifyWindowClosed()
}

// ShowPinText creates a floating, always-on-top text card window.
func (a *Plugin) ShowPinText(text string) {
	a.ShowPinTextAt(text, 0)
}

// ShowPinTextAt creates a floating text card window staggered by cascade.
func (a *Plugin) ShowPinTextAt(text string, cascade int) {
	norm := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	if strings.TrimSpace(norm) == "" {
		return
	}
	if a.pinsHidden {
		a.TogglePins()
	}
	s := a.Config()
	cw, ch := annotate.MeasureTextCard(norm, 13, 500)
	w, h := int(math.Round(cw)), int(math.Round(ch))
	if a.headless() {
		p := &pinWindow{
			plugin: a, text: norm, baseW: w, baseH: h, zoom: 1.0, targetZoom: 1.0, displayZoom: 1.0,
			width: w, height: h, scale: 1.0,
			opacity: s.Pins.Opacity, alwaysOnTop: s.Pins.AlwaysOnTop,
		}
		a.pins[p] = true
		a.recordPin(pinnedRecord{IsImage: false, Text: norm, Width: w, Height: h, Cascade: cascade})
		a.rebuildTray()
		return
	}
	display := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	wa := display.WorkArea
	scale := display.ScaleFactor
	if scale <= 0 {
		scale = 1
	}
	maxW, maxH := wa.Width*3/4, wa.Height*3/4
	if maxW > 180 && w > maxW {
		w = maxW
	}
	if maxH > 64 && h > maxH {
		h = maxH
	}
	bgHex := "#1A1E28"
	if a.host != nil && strings.EqualFold(a.host.HostConfig().Appearance.Theme, "light") {
		bgHex = "#FFFFFF"
	}
	p := &pinWindow{
		plugin: a, text: norm, baseW: w, baseH: h, zoom: 1.0, targetZoom: 1.0, displayZoom: 1.0,
		width: w, height: h, scale: scale,
		opacity: s.Pins.Opacity, alwaysOnTop: s.Pins.AlwaysOnTop,
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           i18n.S("贴图", "Pin"),
		Width:           w,
		Height:          h,
		Frameless:       true,
		DisableResize:   true,
		AlwaysOnTop:     p.alwaysOnTop,
		SkipTaskbar:     true,
		CornerRadius:    10,
		BackgroundColor: bgHex,
		Content:         ui.View(p.view),
	})
	p.win = win
	win.OnClosed(p.handleClosed)
	a.pins[p] = true
	a.recordPin(pinnedRecord{IsImage: false, Text: norm, Width: w, Height: h, Cascade: cascade})
	p.placeNearCursor(cascade)
	win.Show()
	win.SetOpacity(p.opacity)
	win.SetAlwaysOnTop(p.alwaysOnTop)
	a.rebuildTray()
	if a.log() != nil {
		a.log().Infof("文字贴图 %dx%d (%d 字符)", w, h, len([]rune(norm)))
	}
}

func (p *pinWindow) placeNearCursor(cascade int) {
	if p.win == nil {
		return
	}
	c := mygo.Screen.CursorScreenPoint()
	d := mygo.Screen.DisplayNearestPoint(c)
	wa := d.WorkArea
	offset := (cascade % 8) * 28
	x := int(c.X) + 24 + offset
	y := int(c.Y) + 24 + offset
	if x+p.width > wa.X+wa.Width {
		x = int(c.X) - p.width - 24 + (cascade%4)*20
	}
	if y+p.height > wa.Y+wa.Height {
		y = int(c.Y) - p.height - 24 + (cascade%4)*20
	}
	x = clampInt(x, wa.X+4, wa.X+wa.Width-p.width-4)
	y = clampInt(y, wa.Y+4, wa.Y+wa.Height-p.height-4)
	p.hasIdealPos = false
	p.hasZoomRest = false
	p.lastSetX, p.lastSetY, p.lastSetW, p.lastSetH = x, y, p.width, p.height
	p.win.SetBounds(mygo.Rectangle{X: x, Y: y, Width: p.width, Height: p.height})
}

func (p *pinWindow) view(c *ui.Context) {
	if p.closed {
		return
	}
	isText := p.text != ""
	var pal pureui.Palette
	if isText {
		pal = pureui.ApplyTheme(c)
	} else {
		pal = pureui.PaletteFor(true)
	}
	p.dark = pal.Dark

	if c.Shortcut(0, ui.KeyEscape) {
		if p.pickingColor {
			p.toggleColorPicker()
			return
		}
		p.closeWindow()
		return
	}
	if p.canPickColor() && c.Shortcut(0, ui.KeyI) {
		p.toggleColorPicker()
	}
	if p.pickingColor && c.Shortcut(0, ui.KeyC) {
		p.copyPickedColor()
	}
	if p.pickingColor && c.Shortcut(0, ui.KeyTab) {
		p.cyclePickedColorFormat()
	}
	if c.Shortcut(ui.Cmd, ui.KeyC) {
		p.copy()
	}
	if c.Shortcut(ui.Cmd, ui.KeyS) {
		p.saveAs()
	}
	if c.Shortcut(0, ui.Key0) {
		p.actualSize()
	}
	if c.Shortcut(0, ui.KeyEqual) {
		p.zoomBy(pinWheelZoomStep)
	}
	if c.Shortcut(0, ui.KeyMinus) {
		p.zoomBy(1 / pinWheelZoomStep)
	}
	if p.canOCR() && c.Shortcut(0, ui.KeyO) {
		p.ocrImage()
	}
	if p.canQR() && c.Shortcut(0, ui.KeyQ) {
		p.qrImage()
	}
	if p.canPan() {
		stepY := math.Max(60, float64(p.height)*0.8)
		switch {
		case c.Shortcut(0, ui.KeyUp):
			p.panBy(0, -60)
		case c.Shortcut(0, ui.KeyDown):
			p.panBy(0, 60)
		case c.Shortcut(0, ui.KeyLeft):
			p.panBy(-60, 0)
		case c.Shortcut(0, ui.KeyRight):
			p.panBy(60, 0)
		case c.Shortcut(0, ui.KeyPageUp):
			p.panBy(0, -stepY)
		case c.Shortcut(0, ui.KeyPageDown):
			p.panBy(0, stepY)
		case c.Shortcut(0, ui.KeyHome):
			p.panBy(0, -1e9)
		case c.Shortcut(0, ui.KeyEnd):
			p.panBy(0, 1e9)
		}
	}

	cursor := ui.CursorMove
	if p.pickingColor {
		cursor = ui.CursorCrosshair
	} else if p.panning {
		cursor = ui.CursorGrabbing
	} else if p.canPan() {
		cursor = ui.CursorGrab
	}
	root := ui.Box(c).Fill().Cursor(cursor).HandleInput(p.handleInput)
	root.ContextMenu(func(m *ui.Menu) {
		if isText {
			if m.Item(i18n.S("复制文本", "Copy Text")).Chosen() {
				p.copy()
			}
			if m.Item(i18n.S("复制为图片", "Copy as Image")).Chosen() {
				p.copyAsImage()
			}
		} else {
			if m.Item(i18n.S("复制图片", "Copy Image")).Chosen() {
				p.copy()
			}
		}
		if m.Item(i18n.S("另存为…", "Save As…")).Chosen() {
			p.saveAs()
		}
		if m.Item(i18n.S("实际大小", "Actual Size")).Chosen() {
			p.actualSize()
		}
		if !isText {
			if m.Item(i18n.S("适配屏幕", "Fit to Screen")).Chosen() {
				p.fitToScreen()
			}
		}
		if p.canOCR() {
			if m.Item(i18n.S("提取文字 (OCR)", "Extract Text (OCR)")).Shortcut(0, ui.KeyO).Chosen() {
				p.ocrImage()
			}
		}
		if p.canQR() {
			if m.Item(i18n.S("识别二维码", "Scan QR Code")).Shortcut(0, ui.KeyQ).Chosen() {
				p.qrImage()
			}
		}
		if p.canPickColor() {
			if m.Item(i18n.S("取色笔", "Color Picker")).Checked(p.pickingColor).Shortcut(0, ui.KeyI).Chosen() {
				p.toggleColorPicker()
			}
		}
		if !isText && p.plugin != nil && p.img != nil {
			if p.plugin.canPreviewImage() {
				if m.Item(i18n.S("在 PureImage 中查看", "Open in PureImage")).Chosen() {
					_ = purekit.CallImagePreviewImage(context.Background(), p.plugin.host.Bus(), i18n.S("贴图预览", "Pin Preview"), p.img)
				}
			}
		}
		m.Separator()
		if m.Item(i18n.S("鼠标穿透", "Click-Through")).Checked(p.passthrough).Chosen() {
			p.setPassthrough(!p.passthrough)
		}
		if m.Item(i18n.S("置顶", "Always on Top")).Checked(p.alwaysOnTop).Chosen() {
			p.setAlwaysOnTop(!p.alwaysOnTop)
		}
		m.Separator()
		if m.Item(i18n.S("关闭", "Close")).Shortcut(0, ui.KeyEscape).Chosen() {
			p.closeWindow()
		}
	})

	showHUD := root.Hovered()
	if showHUD != p.pinHovered {
		p.pinHovered = showHUD
		p.scheduleHUDSync()
	}
	hudAlpha := root.AnimateTo("hud", boolFloat(p.pinHovered || p.hudHovered), ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut})
	viewW, viewH := c.Size()
	if viewW <= 0 {
		viewW = float32(max(p.width, 1))
	}
	if viewH <= 0 {
		viewH = float32(max(p.height, 1))
	}
	p.stepDisplayZoom(root, float64(viewW), float64(viewH))
	panBarAlpha := root.AnimateTo("pan-bar", boolFloat(p.canPan() && (p.pinHovered || p.panning || p.zoomAnimActive)), ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut})

	root.Draw(func(painter *ui.Painter, r ui.Rect) {
		if isText {
			painter.Fill(r, pal.CardBg, 0)
			painter.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 3}, ui.LinearGradient{
				From: pal.Accent, To: pal.AccentEnd, Angle: 90,
			}, 0)
			border := p.plugin.Config().Pins.BorderThickness
			if border > 0 {
				col := p.plugin.Config().Pins.BorderColor
				painter.Stroke(r, ui.RGBA(col.R(), col.G(), col.B(), float32(col.A())/255), 0, float32(border))
			} else {
				painter.Stroke(r, pal.BorderStrong, 0, 1)
			}
		} else {
			painter.Fill(r, ui.RGB(0, 0, 0), 0)
			if p.bitmap != nil {
				src, dst := p.imageDrawRectsFor(r, p.displayZoom, p.displayPanX, p.displayPanY)
				painter.ImageRegion(p.bitmap, src, dst, ui.ImageOptions{})
			}
			if p.canPan() && panBarAlpha > 0.02 {
				baseW, baseH := p.imageBaseSize()
				sw, sh := baseW*p.displayZoom, baseH*p.displayZoom
				barCol := ui.RGBA(255, 255, 255, 0.42*panBarAlpha)
				if sh > float64(r.H)+0.5 {
					trackH := math.Max(1, float64(r.H)-12)
					thumbH := math.Max(18, trackH*(float64(r.H)/sh))
					if thumbH > trackH {
						thumbH = trackH
					}
					maxPanY := math.Max(1, sh-float64(r.H))
					ratioY := math.Max(0, math.Min(1, p.displayPanY/maxPanY))
					ty := float64(r.Y) + 6 + ratioY*(trackH-thumbH)
					painter.Fill(ui.Rect{X: r.X + r.W - 5, Y: float32(ty), W: 3, H: float32(thumbH)}, barCol, 1.5)
				}
				if sw > float64(r.W)+0.5 {
					trackW := math.Max(1, float64(r.W)-12)
					thumbW := math.Max(18, trackW*(float64(r.W)/sw))
					if thumbW > trackW {
						thumbW = trackW
					}
					maxPanX := math.Max(1, sw-float64(r.W))
					ratioX := math.Max(0, math.Min(1, p.displayPanX/maxPanX))
					tx := float64(r.X) + 6 + ratioX*(trackW-thumbW)
					painter.Fill(ui.Rect{X: float32(tx), Y: r.Y + r.H - 5, W: float32(thumbW), H: 3}, barCol, 1.5)
				}
			}
			border := p.plugin.Config().Pins.BorderThickness
			if border > 0 {
				col := p.plugin.Config().Pins.BorderColor
				painter.Stroke(r, ui.RGBA(col.R(), col.G(), col.B(), float32(col.A())/255), 0, float32(border))
			}
		}
		if hudAlpha > 0.02 {
			painter.Stroke(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, ui.RGBA(255, 255, 255, 0.22*hudAlpha), 0, 1)
		}
	})

	root.Children(func() {
		if isText {
			z := p.displayZoom
			if z <= 0 {
				z = p.zoom
			}
			if z <= 0 {
				z = 1
			}
			fs := clampf(float32(13*z), 9, 42)
			ui.Column(c).Fill().Padding(14, 16, 12, 16).PassThrough().Clip().Children(func() {
				ui.Text(c, p.text).FontSize(fs).LineHeight(1.50).TextColor(pal.Text).PassThrough()
			})
		}
	})
}

func (p *pinWindow) canOCR() bool {
	return p.text == "" && p.img != nil && p.plugin != nil
}

func (p *pinWindow) ocrImage() {
	if !p.canOCR() {
		return
	}
	p.hideHUDImmediate()
	p.plugin.StartOCRForImage(p.img)
}

func (p *pinWindow) canQR() bool {
	return p.text == "" && p.img != nil && p.plugin != nil
}

func (p *pinWindow) qrImage() {
	if !p.canQR() {
		return
	}
	p.hideHUDImmediate()
	p.plugin.ShowQRWindowForImage(p.img)
}

func (p *pinWindow) canPickColor() bool {
	return p.text == "" && p.img != nil && p.plugin != nil
}

func (p *pinWindow) toggleColorPicker() {
	if !p.canPickColor() {
		return
	}
	p.pickingColor = !p.pickingColor
	if p.pickingColor {
		p.panning = false
		p.dragging = false
		if p.colorImg == nil {
			p.colorImg = ocr.ToRGBA(p.img)
		}
		if p.colorMagBuf == nil {
			p.colorMagBuf = image.NewRGBA(image.Rect(0, 0, magBitmapDim, magBitmapDim))
		}
		if p.colorMag == nil && !p.plugin.headless() {
			p.colorMag = ui.NewBitmap(p.colorMagBuf)
			p.colorMag.Pixelated()
		}
		p.colorPX = math.MinInt
		p.colorPY = math.MinInt
		if p.colorImg != nil {
			b := p.colorImg.Bounds()
			p.updateColorAtPixel(b.Min.X+b.Dx()/2, b.Min.Y+b.Dy()/2)
		}
		if p.win != nil && !p.plugin.headless() {
			p.win.Focus()
		}
		p.scheduleColorFlyoutSync()
	} else {
		p.hideColorFlyoutImmediate()
	}
	p.invalidate()
	p.scheduleHUDSync()
}

func (p *pinWindow) mapDIPToImagePixel(x, y float32) (int, int, bool) {
	if p.colorImg == nil || p.natW <= 0 || p.natH <= 0 {
		return 0, 0, false
	}
	src, dst := p.imageDrawRects(ui.Rect{W: float32(p.width), H: float32(p.height)})
	if dst.W <= 0 || dst.H <= 0 {
		return 0, 0, false
	}
	if x < dst.X || x >= dst.X+dst.W || y < dst.Y || y >= dst.Y+dst.H {
		return 0, 0, false
	}
	fx := float64(src.X) + (float64(x-dst.X)/float64(dst.W))*float64(src.W)
	fy := float64(src.Y) + (float64(y-dst.Y)/float64(dst.H))*float64(src.H)
	b := p.colorImg.Bounds()
	px := clampInt(int(math.Floor(fx))+b.Min.X, b.Min.X, b.Max.X-1)
	py := clampInt(int(math.Floor(fy))+b.Min.Y, b.Min.Y, b.Max.Y-1)
	return px, py, true
}

func (p *pinWindow) updateColorAtPixel(px, py int) {
	if p.colorImg == nil {
		return
	}
	if px == p.colorPX && py == p.colorPY {
		return
	}
	p.colorPX, p.colorPY = px, py
	if p.colorMagBuf == nil {
		p.colorMagBuf = image.NewRGBA(image.Rect(0, 0, magBitmapDim, magBitmapDim))
	}
	p.colorVal = fillMagnifierBuffer(p.colorImg, p.colorMagBuf, px, py)
	if p.colorMag != nil {
		p.colorMag.Update(p.colorMagBuf)
	}
	if p.colorFlyout != nil && p.colorFlyoutVisible && !p.plugin.headless() {
		p.colorFlyout.Invalidate()
	}
}

func (p *pinWindow) copyPickedColor() {
	if !p.pickingColor || p.plugin == nil {
		return
	}
	val := formatColor(p.colorVal, p.plugin.colorFormat())
	if err := p.plugin.copyEphemeralText(val); err != nil {
		return
	}
	p.colorCopiedText = val
	p.colorCopiedAt = time.Now()
	if p.colorFlyout != nil && p.colorFlyoutVisible && !p.plugin.headless() {
		p.colorFlyout.Invalidate()
	}
}

func (p *pinWindow) cyclePickedColorFormat() {
	if p.plugin == nil {
		return
	}
	p.plugin.cycleColorFormat()
	if p.colorFlyout != nil && p.colorFlyoutVisible && !p.plugin.headless() {
		p.colorFlyout.Invalidate()
	}
	p.invalidate()
}

func (p *pinWindow) colorFlyoutView(c *ui.Context) {
	if p.closed || !p.pickingColor {
		return
	}
	root := ui.Box(c).Fill().Cursor(ui.CursorPointer).OnClick(func() {
		p.cyclePickedColorFormat()
	})
	root.Draw(func(painter *ui.Painter, r ui.Rect) {
		copied := ""
		if p.colorCopiedText != "" && time.Since(p.colorCopiedAt) < 1500*time.Millisecond {
			copied = p.colorCopiedText
		}
		px, py := max(0, p.colorPX), max(0, p.colorPY)
		drawMagnifierCard(painter, r.X, r.Y, p.colorMag, p.colorVal, p.plugin.colorFormat(), px, py, copied)
	})
}

func (p *pinWindow) hideColorFlyoutImmediate() {
	p.colorFlyoutVisible = false
	if p.colorFlyout != nil && (p.plugin == nil || !p.plugin.headless()) && p.colorFlyout.IsVisible() {
		p.colorFlyout.Hide()
	}
}

func (p *pinWindow) closeColorFlyout() {
	p.colorFlyoutVisible = false
	if w := p.colorFlyout; w != nil {
		p.colorFlyout = nil
		if p.plugin == nil || !p.plugin.headless() {
			w.Close()
		}
	}
}

func (p *pinWindow) scheduleColorFlyoutSync() {
	if p.closed || p.win == nil || (p.plugin != nil && p.plugin.headless()) {
		return
	}
	if p.colorSyncQueued.Swap(true) {
		return
	}
	go func() {
		mygo.RunOnMain(func() {
			p.colorSyncQueued.Store(false)
			p.syncColorFlyout()
		})
	}()
}

func (p *pinWindow) syncColorFlyout() {
	if p.closed || p.win == nil || !p.pickingColor || (p.plugin != nil && (p.plugin.headless() || p.plugin.pinsHidden)) {
		p.hideColorFlyoutImmediate()
		return
	}
	anchor := mygo.Rectangle{X: 0, Y: 0, Width: p.width, Height: p.height}
	fwW, fwH := int(magCardW), int(magCardH)
	if p.colorFlyout == nil {
		fw := mygo.NewFlyout(mygo.FlyoutOptions{
			Parent:       p.win,
			Anchor:       anchor,
			Placement:    mygo.PlacementRight,
			Gap:          8,
			Width:        fwW,
			Height:       fwH,
			Focusable:    false,
			Hidden:       true,
			Shadow:       false,
			CornerRadius: 12,
			Content:      ui.View(p.colorFlyoutView),
		})
		fw.OnClose(func(_ *mygo.CloseEvent) {
			if p.colorFlyout == fw {
				p.colorFlyout = nil
				p.colorFlyoutVisible = false
			}
		})
		p.colorFlyout = fw
	} else {
		p.colorFlyout.SetAnchor(anchor)
	}
	if !p.colorFlyoutVisible || !p.colorFlyout.IsVisible() {
		p.colorFlyout.ShowInactive()
		p.colorFlyout.SetAlwaysOnTop(p.alwaysOnTop)
		p.colorFlyoutVisible = true
	}
	p.colorFlyout.Invalidate()
}

func (p *pinWindow) hudBadgeText() string {
	zoomPct := p.zoomPercent()
	if p.opacity < 0.995 {
		return fmt.Sprintf("%d%% · %d%%", zoomPct, int(math.Round(p.opacity*100)))
	}
	return fmt.Sprintf("%d%%", zoomPct)
}

func (p *pinWindow) hudSize() (int, int) {
	w := pinHUDStandardWidth
	baseline := 4
	if p.opacity < 0.995 {
		w = pinHUDOpacityWidth
		baseline = 10
	}
	if p.canOCR() {
		w += pinHUDOCRWidthDelta
	}
	if p.canQR() {
		w += pinHUDQRWidthDelta
	}
	if p.canPickColor() {
		w += pinHUDEyedropperWidthDelta
	}
	if extra := utf8.RuneCountInString(p.hudBadgeText()) - baseline; extra > 0 {
		w += extra * 8
	}
	return w, pinHUDHeight
}

func (p *pinWindow) hudView(c *ui.Context) {
	if p.closed {
		return
	}
	pal := pureui.PaletteFor(true)
	isText := p.text != ""
	copyLabel := i18n.S("复制图片", "Copy Image")
	copyTip := i18n.S("复制图片 (Ctrl+C)", "Copy image (Ctrl+C)")
	if isText {
		copyLabel = i18n.S("复制文本", "Copy Text")
		copyTip = i18n.S("复制文本 (Ctrl+C)", "Copy text (Ctrl+C)")
	}

	zoomPct := p.zoomPercent()
	badge := p.hudBadgeText()
	dotCol := pal.HudMuted
	if zoomPct != 100 || p.opacity < 0.995 {
		dotCol = pal.AccentHover
	}

	row := ui.Row(c.Key("pin-hud-pill")).Fill().Padding(4, 6).Gap(4).Radius(999).AlignItems(ui.Center).
		Background(ui.RGBA(16, 19, 27, 0.94)).
		Border(1, pal.HudBorder).
		InsetShadow(0, 1, 0, 0, pal.HudHighlight).
		Transition(pinHUDFadeTransition)
	hovered := row.Hovered()
	if hovered != p.hudHovered {
		p.hudHovered = hovered
		p.scheduleHUDSync()
	}
	if hovered {
		row.Background(ui.RGBA(20, 24, 34, 0.96)).Border(1, ui.RGBA(255, 255, 255, 0.22))
	}

	row.Children(func() {
		ui.Row(c).Padding(0, 4, 0, 5).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(dotCol).Transition(pureui.HoverTransition)
			ui.Text(c, badge).FontSize(10.5).FontWeight(600).SingleLine().TextColor(pal.HudText).
				ContentTransition(ui.ContentTransition{Numeric: true})
		})
		ui.Box(c).Width(1).Height(14).Background(pal.HudDivider).Shrink(0)
		ui.Spacer(c)
		ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			pureui.HudIconButton(c, pureui.IconPin, i18n.S("置顶", "Always on Top"), i18n.S("置顶 / 取消置顶", "Toggle always on top"), p.alwaysOnTop, false, false, pal).
				Size(26, 26).Radius(999).Transition(pureui.HoverTransition).OnClick(func() {
				p.setAlwaysOnTop(!p.alwaysOnTop)
			})
			pureui.HudIconButton(c, pureui.IconCopy, copyLabel, copyTip, false, false, false, pal).
				Size(26, 26).Radius(999).Transition(pureui.HoverTransition).OnClick(p.copy)
			pureui.HudIconButton(c, pureui.IconSave, i18n.S("另存为", "Save As"), i18n.S("另存为… (Ctrl+S)", "Save As… (Ctrl+S)"), false, false, false, pal).
				Size(26, 26).Radius(999).Transition(pureui.HoverTransition).OnClick(p.saveAs)
			if p.canOCR() {
				pureui.HudIconButton(c, pureui.IconScanText, i18n.S("提取文字", "Extract Text"), i18n.S("提取文字 (O)", "Extract text (O)"), false, false, false, pal).
					Size(26, 26).Radius(999).Transition(pureui.HoverTransition).OnClick(p.ocrImage)
			}
			if p.canQR() {
				pureui.HudIconButton(c, pureui.IconQRCode, i18n.S("识别二维码", "Scan QR Code"), i18n.S("识别二维码 (Q)", "Scan QR code (Q)"), false, false, false, pal).
					Size(26, 26).Radius(999).Transition(pureui.HoverTransition).OnClick(p.qrImage)
			}
			if p.canPickColor() {
				pureui.HudIconButton(c, pureui.IconPipette, i18n.S("取色笔", "Color Picker"), i18n.S("取色笔 (I) · C 复制 · Tab 切换格式", "Color picker (I) · C copy · Tab format"), p.pickingColor, false, false, pal).
					Size(26, 26).Radius(999).Transition(pureui.HoverTransition).OnClick(p.toggleColorPicker)
			}
			ui.Box(c).Width(1).Height(14).Background(pal.HudDivider)
			pureui.HudIconButton(c, pureui.IconClose, i18n.S("关闭", "Close"), i18n.S("关闭贴图 (双击 / Esc)", "Close pin (Double-click / Esc)"), false, false, true, pal).
				Size(26, 26).Radius(999).Transition(pureui.HoverTransition).OnClick(p.closeWindow)
		})
	})
}

func (p *pinWindow) cancelHUDHideTimer() {
	if p.hudHideTimer != nil {
		p.hudHideTimer.Stop()
		p.hudHideTimer = nil
	}
}

func (p *pinWindow) hideHUDImmediate() {
	p.cancelHUDHideTimer()
	p.hudHovered = false
	p.hudVisible = false
	if p.hudWin != nil && (p.plugin == nil || !p.plugin.headless()) && p.hudWin.IsVisible() {
		p.hudWin.Hide()
	}
}

func (p *pinWindow) closeHUD() {
	p.cancelHUDHideTimer()
	p.hudHovered = false
	p.hudVisible = false
	p.hudW, p.hudH, p.hudAnchorW, p.hudAnchorH = 0, 0, 0, 0
	if w := p.hudWin; w != nil {
		p.hudWin = nil
		if p.plugin == nil || !p.plugin.headless() {
			w.Close()
		}
	}
}

func (p *pinWindow) scheduleHUDSync() {
	if p.closed || p.win == nil || (p.plugin != nil && p.plugin.headless()) {
		return
	}
	if p.hudSyncQueued.Swap(true) {
		return
	}
	go func() {
		mygo.RunOnMain(func() {
			p.hudSyncQueued.Store(false)
			p.syncHUD()
		})
	}()
}

func (p *pinWindow) syncHUD() {
	if p.closed || p.win == nil || p.passthrough || p.dragging || (p.plugin != nil && (p.plugin.headless() || p.plugin.pinsHidden)) {
		p.hideHUDImmediate()
		return
	}
	if p.pinHovered || p.hudHovered {
		p.cancelHUDHideTimer()
		hw, hh := p.hudSize()
		anchor := mygo.Rectangle{X: 0, Y: 0, Width: p.width, Height: p.height}
		if p.hudWin == nil {
			fw := mygo.NewFlyout(mygo.FlyoutOptions{
				Parent:       p.win,
				Anchor:       anchor,
				Placement:    mygo.PlacementTop,
				Gap:          pinHUDGap,
				Width:        hw,
				Height:       hh,
				Focusable:    false,
				Hidden:       true,
				Shadow:       false,
				CornerRadius: hh / 2,
				Content:      ui.View(p.hudView),
			})
			fw.OnClose(func(_ *mygo.CloseEvent) {
				if p.hudWin == fw {
					p.hudWin = nil
					p.hudVisible = false
					p.hudHovered = false
					p.hudW, p.hudH, p.hudAnchorW, p.hudAnchorH = 0, 0, 0, 0
				}
			})
			p.hudWin = fw
			p.hudW, p.hudH = hw, hh
			p.hudAnchorW, p.hudAnchorH = p.width, p.height
		} else {
			if p.hudW != hw || p.hudH != hh {
				p.hudWin.SetSize(hw, hh)
				p.hudW, p.hudH = hw, hh
			}
			if p.hudAnchorW != p.width || p.hudAnchorH != p.height {
				p.hudWin.SetAnchor(anchor)
				p.hudAnchorW, p.hudAnchorH = p.width, p.height
			}
		}
		if !p.hudVisible || !p.hudWin.IsVisible() {
			p.hudWin.SetAnchor(anchor)
			p.hudAnchorW, p.hudAnchorH = p.width, p.height
			p.hudWin.ShowInactive()
			p.hudWin.SetAlwaysOnTop(p.alwaysOnTop)
			p.hudVisible = true
		}
		p.hudWin.Invalidate()
		return
	}

	if !p.hudVisible || p.hudWin == nil {
		return
	}
	if p.hudHideTimer == nil {
		p.hudHideTimer = time.AfterFunc(pinHUDHideGrace, func() {
			mygo.RunOnMain(func() {
				p.hudHideTimer = nil
				if p.closed || p.pinHovered || p.hudHovered {
					return
				}
				p.hideHUDImmediate()
			})
		})
	}
}

func boolFloat(b bool) float32 {
	if b {
		return 1
	}
	return 0
}

func (p *pinWindow) imageBaseSize() (float64, float64) {
	if p.natW <= 0 || p.natH <= 0 {
		return math.Max(float64(p.width), 48), math.Max(float64(p.height), 48)
	}
	scale := p.scale
	if scale <= 0 {
		scale = 1
	}
	return math.Max(float64(p.natW)/scale, 1), math.Max(float64(p.natH)/scale, 1)
}

func (p *pinWindow) currentImageZoom() float64 {
	if p.zoom > 0 && !math.IsNaN(p.zoom) && !math.IsInf(p.zoom, 0) {
		return p.zoom
	}
	baseW, _ := p.imageBaseSize()
	if baseW <= 0 || p.width <= 0 {
		return 1
	}
	return float64(p.width) / baseW
}

func (p *pinWindow) scaledImageSize() (float64, float64) {
	baseW, baseH := p.imageBaseSize()
	z := p.currentImageZoom()
	return baseW * z, baseH * z
}

func (p *pinWindow) viewportMaxSize() (int, int) {
	if p.maxViewportW > 0 && p.maxViewportH > 0 {
		return p.maxViewportW, p.maxViewportH
	}
	if p.win != nil {
		b := p.win.Bounds()
		d := mygo.Screen.DisplayNearestPoint(mygo.Point{X: b.X, Y: b.Y})
		if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
			return max(120, d.WorkArea.Width*9/10), max(120, d.WorkArea.Height*9/10)
		}
	}
	return 1728, 972
}

func (p *pinWindow) canPan() bool {
	if p.text != "" || p.natW <= 0 || p.natH <= 0 {
		return false
	}
	sw, sh := p.scaledImageSize()
	return sw > float64(p.width)+0.5 || sh > float64(p.height)+0.5
}

func (p *pinWindow) clampPan() {
	sw, sh := p.scaledImageSize()
	maxX := math.Max(0, sw-float64(p.width))
	maxY := math.Max(0, sh-float64(p.height))
	p.panX = math.Max(0, math.Min(maxX, p.panX))
	p.panY = math.Max(0, math.Min(maxY, p.panY))
}

func (p *pinWindow) initZoomPhysicsState() {
	if p.text != "" {
		z := p.zoom
		if z <= 0 {
			z = 1
		}
		if p.displayZoom <= 0 {
			p.displayZoom = z
		}
		if p.targetZoom <= 0 {
			p.targetZoom = z
		}
		return
	}
	z := p.currentImageZoom()
	if p.displayZoom <= 0 {
		p.displayZoom = z
		p.displayPanX = p.panX
		p.displayPanY = p.panY
	}
	if p.targetZoom <= 0 {
		p.targetZoom = z
	}
}

func (p *pinWindow) stepDisplayZoom(root ui.Element, viewW, viewH float64) {
	var targetZ float64
	if p.text != "" {
		targetZ = p.zoom
		if targetZ <= 0 {
			targetZ = 1
		}
	} else {
		targetZ = p.currentImageZoom()
	}
	p.targetZoom = targetZ
	if !p.zoomAnimInitialized {
		initZ := p.displayZoom
		if initZ <= 0 {
			initZ = targetZ
		}
		p.displayZoom = initZ
		p.displayPanX = p.panX
		p.displayPanY = p.panY
		root.Jump("pin-zoom", float32(initZ))
		p.zoomAnimInitialized = true
	}
	curZ := float64(root.AnimateTo("pin-zoom", float32(targetZ), pinZoomSpring))
	if math.Abs(curZ-targetZ) <= 0.001 {
		p.displayZoom = targetZ
		p.displayPanX = p.panX
		p.displayPanY = p.panY
		p.zoomAnimActive = false
		return
	}
	p.displayZoom = curZ
	p.zoomAnimActive = true
	if p.text == "" && p.natW > 0 && p.natH > 0 {
		baseW, baseH := p.imageBaseSize()
		sw, sh := baseW*curZ, baseH*curZ
		px := p.zoomNormX*sw - p.zoomAnchorX
		py := p.zoomNormY*sh - p.zoomAnchorY
		maxX := math.Max(0, sw-viewW)
		maxY := math.Max(0, sh-viewH)
		p.displayPanX = math.Max(0, math.Min(maxX, px))
		p.displayPanY = math.Max(0, math.Min(maxY, py))
	}
}

func (p *pinWindow) panBy(dx, dy float64) {
	p.panX += dx
	p.panY += dy
	p.clampPan()
	p.displayPanX = p.panX
	p.displayPanY = p.panY
	p.invalidate()
}

func (p *pinWindow) imageDrawRects(r ui.Rect) (ui.Rect, ui.Rect) {
	return p.imageDrawRectsFor(r, p.currentImageZoom(), p.panX, p.panY)
}

func (p *pinWindow) imageDrawRectsFor(r ui.Rect, zoom, panX, panY float64) (ui.Rect, ui.Rect) {
	if zoom <= 0 || math.IsNaN(zoom) || math.IsInf(zoom, 0) {
		zoom = p.currentImageZoom()
	}
	baseW, baseH := p.imageBaseSize()
	sw, sh := baseW*zoom, baseH*zoom
	natW := float64(max(p.natW, 1))
	natH := float64(max(p.natH, 1))
	viewW := math.Max(float64(r.W), 1)
	viewH := math.Max(float64(r.H), 1)

	var srcX, srcW, dstX, dstW float64
	if sw <= viewW+0.5 {
		srcX = 0
		srcW = natW
		dstW = sw
		dstX = float64(r.X) + (viewW-sw)/2
	} else {
		px := math.Max(0, math.Min(sw-viewW, panX))
		srcX = px / sw * natW
		srcW = viewW / sw * natW
		dstX = float64(r.X)
		dstW = viewW
	}

	var srcY, srcH, dstY, dstH float64
	if sh <= viewH+0.5 {
		srcY = 0
		srcH = natH
		dstH = sh
		dstY = float64(r.Y) + (viewH-sh)/2
	} else {
		py := math.Max(0, math.Min(sh-viewH, panY))
		srcY = py / sh * natH
		srcH = viewH / sh * natH
		dstY = float64(r.Y)
		dstH = viewH
	}

	return ui.Rect{X: float32(srcX), Y: float32(srcY), W: float32(srcW), H: float32(srcH)},
		ui.Rect{X: float32(dstX), Y: float32(dstY), W: float32(dstW), H: float32(dstH)}
}

func (p *pinWindow) zoomPercent() int {
	if p.text != "" {
		z := p.zoom
		if z <= 0 {
			z = 1
		}
		return int(math.Round(z * 100))
	}
	if p.natW <= 0 {
		return 100
	}
	return int(math.Round(p.currentImageZoom() * 100))
}

func (p *pinWindow) handleInput(ev ui.InputEvent) bool {
	if p.pickingColor {
		switch ev.Kind {
		case ui.InputPointerMove:
			if px, py, ok := p.mapDIPToImagePixel(ev.X, ev.Y); ok {
				p.updateColorAtPixel(px, py)
				p.invalidate()
				return true
			}
			return false
		case ui.InputPointerDown:
			if ev.Button == 0 {
				if px, py, ok := p.mapDIPToImagePixel(ev.X, ev.Y); ok {
					p.updateColorAtPixel(px, py)
				}
				p.copyPickedColor()
				return true
			}
			return false
		case ui.InputPointerUp:
			return ev.Button == 0
		}
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button == 0 && ev.Clicks >= 2 {
			p.panning = false
			p.dragging = false
			p.closeWindow()
			return true
		}
		if ev.Button == 0 && p.canPan() && ev.Mods&ui.Ctrl == 0 {
			p.panning = true
			p.hideHUDImmediate()
			p.panStartX = ev.X
			p.panStartY = ev.Y
			p.panStartOffsetX = p.panX
			p.panStartOffsetY = p.panY
			p.invalidate()
			return true
		}
		if ev.Button != 0 && ev.Button != 1 {
			return false
		}
		if p.win != nil {
			p.dragging = true
			p.hasIdealPos = false
			p.hasZoomRest = false
			p.hideHUDImmediate()
			p.dragStartCursor = mygo.Screen.CursorScreenPoint()
			p.dragStartBounds = p.win.Bounds()
		}
		return true
	case ui.InputPointerMove:
		if p.panning {
			p.panX = p.panStartOffsetX - float64(ev.X-p.panStartX)
			p.panY = p.panStartOffsetY - float64(ev.Y-p.panStartY)
			p.clampPan()
			p.displayPanX = p.panX
			p.displayPanY = p.panY
			p.invalidate()
			return true
		}
		if p.dragging && p.win != nil {
			c := mygo.Screen.CursorScreenPoint()
			dx, dy := int(c.X)-int(p.dragStartCursor.X), int(c.Y)-int(p.dragStartCursor.Y)
			nx, ny := p.dragStartBounds.X+dx, p.dragStartBounds.Y+dy
			p.hasIdealPos = false
			p.hasZoomRest = false
			p.lastSetX, p.lastSetY, p.lastSetW, p.lastSetH = nx, ny, p.width, p.height
			p.win.SetBounds(mygo.Rectangle{
				X: nx, Y: ny,
				Width: p.width, Height: p.height,
			})
			return true
		}
		return false
	case ui.InputPointerUp:
		if p.panning {
			p.panning = false
			p.invalidate()
			p.scheduleHUDSync()
			return true
		}
		if p.dragging {
			p.dragging = false
			p.scheduleHUDSync()
			return true
		}
		return false
	case ui.InputScroll:
		if ev.Mods&ui.Alt != 0 {
			p.adjustOpacity(-float64(ev.DY) * 0.001)
			return true
		}
		if ev.Mods&ui.Shift != 0 && p.canPan() {
			sw, _ := p.scaledImageSize()
			dx, dy := float64(ev.DX)*1.5, float64(ev.DY)*1.5
			if dy == 0 && dx != 0 && sw <= float64(p.width)+0.5 {
				dy, dx = dx, 0
			}
			p.panBy(dx, dy)
			return true
		}
		factor := pinWheelZoomFactor(float64(ev.DY))
		p.zoomByAt(factor, float64(ev.X), float64(ev.Y))
		return true
	case ui.InputZoom:
		if ev.Scale > 0 && ev.Scale != 1 {
			p.zoomByAt(float64(ev.Scale), float64(ev.X), float64(ev.Y))
			return true
		}
		return false
	}
	return false
}

func (p *pinWindow) adjustOpacity(delta float64) {
	p.opacity = math.Max(0.2, math.Min(1, p.opacity+delta))
	if p.win != nil {
		p.win.SetOpacity(p.opacity)
	}
	p.invalidate()
	if p.hudVisible {
		p.scheduleHUDSync()
	}
	if p.hudWin != nil && (p.plugin == nil || !p.plugin.headless()) {
		p.hudWin.Invalidate()
	}
}

func (p *pinWindow) zoomBy(factor float64) {
	p.zoomByAt(factor, -1, -1)
}

func pinWheelZoomFactor(dy float64) float64 {
	// Symmetric exponential scaling: 1 standard Windows notch (120) = ±10%.
	factor := math.Pow(pinWheelZoomStep, -dy/120.0)
	if factor < 0.65 {
		return 0.65
	}
	if factor > 1.50 {
		return 1.50
	}
	return factor
}

func snapPinZoom(oldZ, nextZ float64) float64 {
	if (oldZ > 1.0 && nextZ <= 1.0) || (oldZ < 1.0 && nextZ >= 1.0) || math.Abs(nextZ-1.0) <= pinZoomSnapTolerance {
		return 1.0
	}
	return nextZ
}

func clampRectToWorkArea(x, y, w, h int, wa mygo.Rectangle) mygo.Rectangle {
	if wa.Width > 0 && wa.Height > 0 {
		if x+w > wa.X+wa.Width {
			x = wa.X + wa.Width - w
		}
		if y+h > wa.Y+wa.Height {
			y = wa.Y + wa.Height - h
		}
		if x < wa.X {
			x = wa.X
		}
		if y < wa.Y {
			y = wa.Y
		}
	}
	return mygo.Rectangle{X: x, Y: y, Width: w, Height: h}
}

func computePinZoomBounds(baseX, baseY float64, oldW, oldH, newW, newH int, anchorX, anchorY float64, wa mygo.Rectangle) (float64, float64, mygo.Rectangle) {
	idealX := baseX
	idealY := baseY
	if oldW > 0 && newW != oldW {
		idealX = baseX + anchorX - anchorX*float64(newW)/float64(oldW)
	}
	if oldH > 0 && newH != oldH {
		idealY = baseY + anchorY - anchorY*float64(newH)/float64(oldH)
	}
	out := clampRectToWorkArea(int(math.Round(idealX)), int(math.Round(idealY)), newW, newH, wa)
	return idealX, idealY, out
}

func (p *pinWindow) zoomByAt(factor, anchorX, anchorY float64) {
	if factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		return
	}
	p.initZoomPhysicsState()
	if p.text != "" {
		oldZ := p.zoom
		if oldZ <= 0 {
			oldZ = 1
		}
		oldW, oldH := max(p.width, 1), max(p.height, 1)
		if anchorX < 0 || anchorX > float64(oldW) {
			anchorX = float64(oldW) / 2
		}
		if anchorY < 0 || anchorY > float64(oldH) {
			anchorY = float64(oldH) / 2
		}
		nextZ := math.Max(0.5, math.Min(3.0, oldZ*factor))
		nextZ = snapPinZoom(oldZ, nextZ)
		p.zoom = nextZ
		p.targetZoom = nextZ
		p.zoomAnimActive = math.Abs(p.displayZoom-p.targetZoom) > 1e-4
		bw, bh := max(p.baseW, 180), max(p.baseH, 64)
		w := max(120, int(math.Round(float64(bw)*nextZ)))
		h := max(48, int(math.Round(float64(bh)*nextZ)))
		p.setBoundsSizeAnchored(w, h, oldW, oldH, anchorX, anchorY, oldZ, nextZ)
		return
	}
	if p.natW <= 0 || p.natH <= 0 {
		w := max(48, int(math.Round(float64(p.width)*factor)))
		h := max(48, int(math.Round(float64(p.height)*factor)))
		p.setBoundsSize(w, h)
		return
	}

	oldZ := p.currentImageZoom()
	baseW, baseH := p.imageBaseSize()
	oldSW, oldSH := baseW*oldZ, baseH*oldZ
	oldW, oldH := float64(max(p.width, 1)), float64(max(p.height, 1))

	if anchorX < 0 || anchorX > oldW {
		anchorX = oldW / 2
	}
	if anchorY < 0 || anchorY > oldH {
		anchorY = oldH / 2
	}

	var normX, normY float64
	if oldSW <= oldW+0.5 {
		padX := (oldW - oldSW) / 2
		normX = (anchorX - padX) / math.Max(oldSW, 1)
	} else {
		normX = (p.panX + anchorX) / math.Max(oldSW, 1)
	}
	if oldSH <= oldH+0.5 {
		padY := (oldH - oldSH) / 2
		normY = (anchorY - padY) / math.Max(oldSH, 1)
	} else {
		normY = (p.panY + anchorY) / math.Max(oldSH, 1)
	}
	normX = math.Max(0, math.Min(1, normX))
	normY = math.Max(0, math.Min(1, normY))

	minZ := math.Min(1.0, 48.0/math.Max(math.Min(baseW, baseH), 1))
	nextZ := oldZ * factor
	if math.IsNaN(nextZ) || math.IsInf(nextZ, 0) {
		return
	}
	if nextZ < minZ {
		nextZ = minZ
	}
	nextZ = snapPinZoom(oldZ, nextZ)

	maxWinW, maxWinH := p.viewportMaxSize()
	newW := max(48, min(maxWinW, int(math.Round(baseW*nextZ))))
	newH := max(48, min(maxWinH, int(math.Round(baseH*nextZ))))
	nextSW, nextSH := baseW*nextZ, baseH*nextZ

	newAnchorX := anchorX / oldW * float64(newW)
	newAnchorY := anchorY / oldH * float64(newH)

	p.zoom = nextZ
	p.targetZoom = nextZ
	p.zoomAnchorX = newAnchorX
	p.zoomAnchorY = newAnchorY
	p.zoomNormX = normX
	p.zoomNormY = normY
	p.zoomAnimActive = math.Abs(p.displayZoom-p.targetZoom) > 1e-4
	p.setBoundsSizeAnchored(newW, newH, int(oldW), int(oldH), anchorX, anchorY, oldZ, nextZ)
	p.panX = normX*nextSW - newAnchorX
	p.panY = normY*nextSH - newAnchorY
	p.clampPan()
	if !p.zoomAnimActive {
		p.displayPanX = p.panX
		p.displayPanY = p.panY
	}
	p.invalidate()
}

func (p *pinWindow) actualSize() {
	p.initZoomPhysicsState()
	oldW, oldH := max(p.width, 1), max(p.height, 1)
	oldZ := p.zoom
	if p.text != "" {
		p.zoom = 1.0
		p.targetZoom = 1.0
		p.zoomAnimActive = math.Abs(p.displayZoom-p.targetZoom) > 1e-4
		bw, bh := max(p.baseW, 180), max(p.baseH, 64)
		p.setBoundsSizeAnchored(bw, bh, oldW, oldH, float64(oldW)/2, float64(oldH)/2, oldZ, 1.0)
		return
	}
	oldZ = p.currentImageZoom()
	p.zoom = 1.0
	p.targetZoom = 1.0
	p.panX = 0
	p.panY = 0
	baseW, baseH := p.imageBaseSize()
	maxWinW, maxWinH := p.viewportMaxSize()
	w := max(48, min(maxWinW, int(math.Round(baseW))))
	h := max(48, min(maxWinH, int(math.Round(baseH))))
	p.zoomNormX = 0.5
	p.zoomNormY = 0.5
	p.zoomAnchorX = float64(w) / 2
	p.zoomAnchorY = float64(h) / 2
	p.zoomAnimActive = math.Abs(p.displayZoom-p.targetZoom) > 1e-4
	p.setBoundsSizeAnchored(w, h, oldW, oldH, float64(oldW)/2, float64(oldH)/2, oldZ, 1.0)
	p.clampPan()
	if !p.zoomAnimActive {
		p.displayPanX = p.panX
		p.displayPanY = p.panY
	}
}

func (p *pinWindow) fitToScreen() {
	if p.text != "" {
		p.actualSize()
		return
	}
	p.initZoomPhysicsState()
	oldW, oldH := max(p.width, 1), max(p.height, 1)
	oldZ := p.currentImageZoom()
	baseW, baseH := p.imageBaseSize()
	maxWinW, maxWinH := p.viewportMaxSize()
	fitW := max(120, maxWinW*5/6)
	fitH := max(120, maxWinH*5/6)
	if p.win != nil {
		b := p.win.Bounds()
		wa := mygo.Screen.DisplayNearestPoint(mygo.Point{X: b.X, Y: b.Y}).WorkArea
		if wa.Width > 0 && wa.Height > 0 {
			fitW = max(120, wa.Width*3/4)
			fitH = max(120, wa.Height*3/4)
		}
	}
	f := 1.0
	if baseW > float64(fitW) || baseH > float64(fitH) {
		f = math.Min(float64(fitW)/baseW, float64(fitH)/baseH)
	}
	p.zoom = f
	p.targetZoom = f
	p.panX = 0
	p.panY = 0
	w := max(48, int(math.Round(baseW*f)))
	h := max(48, int(math.Round(baseH*f)))
	p.zoomNormX = 0.5
	p.zoomNormY = 0.5
	p.zoomAnchorX = float64(w) / 2
	p.zoomAnchorY = float64(h) / 2
	p.zoomAnimActive = math.Abs(p.displayZoom-p.targetZoom) > 1e-4
	p.setBoundsSizeAnchored(w, h, oldW, oldH, float64(oldW)/2, float64(oldH)/2, oldZ, f)
	p.clampPan()
	if !p.zoomAnimActive {
		p.displayPanX = p.panX
		p.displayPanY = p.panY
	}
}

func (p *pinWindow) setBoundsSize(w, h int) {
	p.width, p.height = w, h
	if p.win != nil {
		b := p.win.Bounds()
		p.lastSetX, p.lastSetY, p.lastSetW, p.lastSetH = b.X, b.Y, w, h
		p.win.SetBounds(mygo.Rectangle{X: b.X, Y: b.Y, Width: w, Height: h})
	}
	p.invalidate()
	if p.hudVisible {
		p.scheduleHUDSync()
	}
}

func (p *pinWindow) setBoundsSizeAnchored(w, h, oldW, oldH int, anchorX, anchorY, oldZ, nextZ float64) {
	p.width, p.height = w, h
	if p.win != nil {
		b := p.win.Bounds()
		// Discard cached ideal position if the window moved externally since last zoom.
		if p.hasIdealPos && (b.X != p.lastSetX || b.Y != p.lastSetY || b.Width != p.lastSetW || b.Height != p.lastSetH) {
			p.hasIdealPos = false
			p.hasZoomRest = false
		}
		baseX, baseY := float64(b.X), float64(b.Y)
		if p.hasIdealPos {
			baseX, baseY = p.idealX, p.idealY
		}
		if math.Abs(oldZ-1.0) <= 1e-6 && math.Abs(nextZ-1.0) > 1e-6 && !p.hasZoomRest {
			p.hasZoomRest = true
			p.zoomRestX = int(math.Round(baseX))
			p.zoomRestY = int(math.Round(baseY))
		}
		d := mygo.Screen.DisplayNearestPoint(mygo.Point{X: int(math.Round(baseX)), Y: int(math.Round(baseY))})
		wa := d.WorkArea

		var out mygo.Rectangle
		if math.Abs(nextZ-1.0) <= 1e-6 && p.hasZoomRest {
			p.idealX, p.idealY = float64(p.zoomRestX), float64(p.zoomRestY)
			p.hasIdealPos = true
			p.hasZoomRest = false
			out = clampRectToWorkArea(p.zoomRestX, p.zoomRestY, w, h, wa)
		} else {
			p.idealX, p.idealY, out = computePinZoomBounds(baseX, baseY, oldW, oldH, w, h, anchorX, anchorY, wa)
			p.hasIdealPos = true
		}
		p.lastSetX, p.lastSetY, p.lastSetW, p.lastSetH = out.X, out.Y, out.Width, out.Height
		p.win.SetBounds(out)
	}
	p.invalidate()
	if p.hudVisible {
		p.scheduleHUDSync()
	}
}

func (p *pinWindow) setPassthrough(v bool) {
	p.applyPassthrough(v)
	if p.plugin != nil {
		p.plugin.rebuildTray()
	}
}

func (p *pinWindow) applyPassthrough(v bool) {
	p.passthrough = v
	if v {
		p.pickingColor = false
		p.hideHUDImmediate()
		p.hideColorFlyoutImmediate()
	}
	if p.win != nil {
		p.win.SetIgnoreMouseEvents(v)
	}
	p.invalidate()
}

func (p *pinWindow) setAlwaysOnTop(v bool) {
	p.alwaysOnTop = v
	if p.win != nil {
		p.win.SetAlwaysOnTop(v)
	}
	if p.hudWin != nil && (p.plugin == nil || !p.plugin.headless()) {
		p.hudWin.SetAlwaysOnTop(v)
		p.hudWin.Invalidate()
	}
	if p.colorFlyout != nil && (p.plugin == nil || !p.plugin.headless()) {
		p.colorFlyout.SetAlwaysOnTop(v)
		p.colorFlyout.Invalidate()
	}
	p.invalidate()
}

func (p *pinWindow) closeWindow() {
	p.closed = true
	p.closeHUD()
	if p.win != nil {
		p.win.Close()
	}
}

func (p *pinWindow) invalidate() {
	if p.win != nil {
		p.win.Invalidate()
	}
}

func (p *pinWindow) copy() {
	if p.plugin == nil {
		return
	}
	if p.text != "" {
		if err := p.plugin.copyPinText(p.text); err != nil {
			p.plugin.notify(i18n.S("复制文本失败", "Failed to Copy Text"), err.Error())
			return
		}
		p.plugin.notify(i18n.S("文本已复制", "Text Copied"), i18n.F("%d 字符", "%d chars", len([]rune(p.text))))
		return
	}
	if p.img == nil {
		return
	}
	data, err := annotate.EncodePNG(p.img)
	if err != nil {
		p.plugin.notify(i18n.S("复制贴图失败", "Failed to Copy Pin"), err.Error())
		return
	}
	if err := p.plugin.copyPinImage(data); err != nil {
		p.plugin.notify(i18n.S("复制贴图失败", "Failed to Copy Pin"), err.Error())
		return
	}
	p.plugin.notify(i18n.S("贴图已复制", "Pin Copied"), fmt.Sprintf("%d × %d", p.natW, p.natH))
}

func (p *pinWindow) copyAsImage() {
	if p.text == "" || p.plugin == nil {
		return
	}
	card := annotate.RenderTextCard(p.text, p.dark)
	data, err := annotate.EncodePNG(card)
	if err != nil {
		p.plugin.notify(i18n.S("生成图片失败", "Failed to Render Image"), err.Error())
		return
	}
	if err := p.plugin.copyPinImage(data); err != nil {
		p.plugin.notify(i18n.S("复制图片失败", "Failed to Copy Image"), err.Error())
		return
	}
	b := card.Bounds()
	p.plugin.notify(i18n.S("已复制为图片", "Copied as Image"), fmt.Sprintf("%d × %d", b.Dx(), b.Dy()))
}

func (p *pinWindow) saveAs() {
	if p.win == nil || (p.img == nil && p.text == "") {
		return
	}
	win := p.win
	img := p.img
	text := p.text
	isText := text != ""
	dark := p.dark
	saveFolder := config.DefaultSaveFolder()
	if p.plugin != nil {
		if cfgDir := strings.TrimSpace(p.plugin.Config().Capture.SaveFolder); cfgDir != "" {
			saveFolder = cfgDir
		}
	}
	go func() {
		opts := mygo.SaveDialogOptions{
			Parent: win, Title: i18n.S("保存贴图", "Save Pin"), DefaultPath: filepath.Join(saveFolder, "pin.png"),
			Filters: []mygo.FileFilter{{Name: i18n.S("PNG 图片", "PNG Image"), Extensions: []string{"png"}}},
		}
		if isText {
			opts.Filters = []mygo.FileFilter{
				{Name: i18n.S("PNG 图片", "PNG Image"), Extensions: []string{"png"}},
				{Name: i18n.S("文本文件", "Text File"), Extensions: []string{"txt"}},
			}
		}
		path, err := mygo.Dialog.Save(opts)
		if err != nil {
			mygo.RunOnMain(func() {
				p.plugin.notifyRich(purekit.Notification{
					Title: i18n.S("保存失败", "Save Failed"),
					Body:  err.Error(),
					Kind:  purekit.NotifyError,
					Icon:  pureui.IconPin,
				})
			})
			return
		}
		if path == "" {
			return
		}
		var data []byte
		if isText && strings.EqualFold(filepath.Ext(path), ".txt") {
			data = []byte(text)
		} else if isText {
			data, err = annotate.EncodePNG(annotate.RenderTextCard(text, dark))
		} else {
			data, err = annotate.EncodePNG(img)
		}
		if err == nil {
			if dir := filepath.Dir(path); dir != "" {
				err = os.MkdirAll(dir, 0o755)
			}
			if err == nil {
				err = os.WriteFile(path, data, 0o600)
			}
		}
		mygo.RunOnMain(func() {
			if err != nil {
				p.plugin.notifyRich(purekit.Notification{
					Title: i18n.S("保存失败", "Save Failed"),
					Body:  err.Error(),
					Kind:  purekit.NotifyError,
					Icon:  pureui.IconPin,
				})
			} else {
				p.plugin.notifyRich(purekit.Notification{
					Title:    i18n.S("贴图已保存", "Pin Saved"),
					Body:     filepath.Base(path),
					Kind:     purekit.NotifySuccess,
					Icon:     pureui.IconPin,
					FilePath: path,
				})
			}
		})
	}()
}

// TogglePins hides or shows every pin.
func (a *Plugin) TogglePins() {
	if len(a.pins) == 0 {
		return
	}
	a.pinsHidden = !a.pinsHidden
	for p := range a.pins {
		if p.win == nil {
			continue
		}
		if a.pinsHidden {
			p.hideHUDImmediate()
			p.win.Hide()
		} else {
			p.win.Show()
			p.win.SetAlwaysOnTop(p.alwaysOnTop)
		}
	}
	a.rebuildTray()
}

func (a *Plugin) passthroughPinCount() int {
	n := 0
	for p := range a.pins {
		if p.passthrough {
			n++
		}
	}
	return n
}

// SetPinsPassthrough sets mouse passthrough on every pin.
func (a *Plugin) SetPinsPassthrough(v bool) {
	for p := range a.pins {
		p.applyPassthrough(v)
	}
	a.rebuildTray()
}

type resolvedPin struct {
	img  image.Image
	text string
}

func decodeImageFile(path string) (image.Image, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return platform.DecodeImageBytes(b)
}

func resolvePinFromContent(content *core.ClipboardContent) (resolvedPin, bool) {
	if content == nil || content.IsEmpty() {
		return resolvedPin{}, false
	}
	if len(content.ImagePNG) > 0 {
		if img, err := platform.DecodeImageBytes(content.ImagePNG); err == nil {
			return resolvedPin{img: img}, true
		}
	}
	if len(content.Files) > 0 {
		for _, p := range content.Files {
			if !fileExists(p) {
				continue
			}
			if img, err := decodeImageFile(p); err == nil {
				return resolvedPin{img: img}, true
			}
		}
		joined := strings.TrimSpace(strings.Join(content.Files, "\n"))
		if joined != "" {
			return resolvedPin{text: joined}, true
		}
	}
	text := content.Text
	if text == "" && content.HTML != "" {
		text = core.StripHTML(content.HTML)
	}
	if text == "" && content.RTF != "" {
		text = core.StripRTF(content.RTF)
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return resolvedPin{}, false
	}
	if !strings.ContainsAny(trimmed, "\r\n") && fileExists(trimmed) {
		if img, err := decodeImageFile(trimmed); err == nil {
			return resolvedPin{img: img}, true
		}
	}
	return resolvedPin{text: text}, true
}

func (a *Plugin) resetPinSequence() {
	a.pinSeqMu.Lock()
	a.pinQueue = nil
	a.pinQueuePos = 0
	a.pinCascade = 0
	a.pinSeqMu.Unlock()
}

// nextPinFromHistory queries CapClipboardHistory via the Capability Bus without
// importing PureClip. Returns (content, cascade, exhausted, usedHistory, ok).
func (a *Plugin) nextPinFromHistory() (content *core.ClipboardContent, cascade int, exhausted bool, usedHistory bool, ok bool) {
	if a.host == nil || a.host.Bus() == nil || !a.host.Bus().Has(purekit.CapClipboardHistory) {
		return nil, 0, false, false, false
	}
	a.ensureHistorySubscription()

	ctx := context.Background()
	bus := a.host.Bus()
	_ = purekit.CallClipboardHistoryFlush(ctx, bus)

	a.pinSeqMu.Lock()
	if a.pinQueue == nil {
		res, err := purekit.CallClipboardHistoryListRecent(ctx, bus, 200)
		if err != nil || !res.Active || !res.Monitoring || len(res.Entries) == 0 {
			a.pinSeqMu.Unlock()
			return nil, 0, false, res.Active && res.Monitoring, false
		}
		q := make([]int64, len(res.Entries))
		for i, r := range res.Entries {
			q[i] = r.ID
		}
		a.pinQueue = q
		a.pinQueuePos = 0
	}
	for a.pinQueuePos < len(a.pinQueue) {
		id := a.pinQueue[a.pinQueuePos]
		cas := a.pinCascade
		a.pinQueuePos++
		a.pinCascade++
		a.pinSeqMu.Unlock()

		loaded, err := purekit.CallClipboardHistoryLoadContent(ctx, bus, id)
		if err == nil && loaded != nil && !loaded.IsEmpty() {
			return loaded, cas, false, true, true
		}

		a.pinSeqMu.Lock()
	}
	hasQueue := len(a.pinQueue) > 0
	a.pinSeqMu.Unlock()
	if hasQueue {
		return nil, 0, true, true, false
	}
	return nil, 0, false, true, false
}

// PinClipboard sequentially pins clipboard history entries from newest to oldest
// when CapClipboardHistory is active; falls back cleanly to host.Clipboard().Read().
func (a *Plugin) PinClipboard() {
	if a.headless() {
		a.PinClipboardSync()
		return
	}
	go a.PinClipboardSync()
}

// PinClipboardSync performs one sequential pin or live-clipboard fallback pin.
func (a *Plugin) PinClipboardSync() {
	a.pinExecMu.Lock()
	defer a.pinExecMu.Unlock()

	runPin := func(res resolvedPin, cascade int) {
		if a.headless() {
			if res.img != nil {
				a.ShowPinImageAt(res.img, cascade)
			} else {
				a.ShowPinTextAt(res.text, cascade)
			}
			return
		}
		mygo.RunOnMain(func() {
			if res.img != nil {
				a.ShowPinImageAt(res.img, cascade)
			} else {
				a.ShowPinTextAt(res.text, cascade)
			}
		})
	}
	notifyUI := func(title, body string) {
		if a.headless() {
			a.notify(title, body)
			return
		}
		mygo.RunOnMain(func() { a.notify(title, body) })
	}

	if content, cascade, exhausted, _, ok := a.nextPinFromHistory(); ok {
		if res, rok := resolvePinFromContent(content); rok {
			runPin(res, cascade)
			return
		}
	} else if exhausted {
		notifyUI(i18n.S("已贴出全部历史记录", "All History Items Pinned"), i18n.S("继续复制新内容，或关闭贴图即可重新从最新一条开始。", "Copy new content or close pins to start over from the latest entry."))
		return
	}

	if a.host != nil && a.host.Clipboard() != nil {
		if content, err := a.host.Clipboard().Read(); err == nil && content != nil {
			if res, ok := resolvePinFromContent(content); ok {
				runPin(res, 0)
				return
			}
		}
	}
	notifyUI(i18n.S("剪贴板里没有可贴的内容", "Nothing in Clipboard to Pin"), i18n.S("先复制图片、文本或文件路径。", "Copy an image, text, or file path first."))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
