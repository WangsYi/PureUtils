package pureshot

import (
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/qr"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/pureshot/ocr"
)

const (
	qrWindowWidth  = 700
	qrWindowHeight = 460
)

type qrWindow struct {
	plugin *Plugin
	win    *mygo.Window

	img           *image.RGBA
	previewBitmap *ui.Bitmap
	showPreview   bool

	results     []qr.Result
	loading     bool
	errMsg      string
	elapsedMs   int64
	status      string
	statusIsErr bool
	copiedIdx   int
	copiedAt    time.Time

	scanSeq uint64
	closed  bool
}

// ShowQRWindowForImage opens (or reuses) the Mica QR code recognition window for img
// and starts decoding immediately.
func (p *Plugin) ShowQRWindowForImage(img image.Image) {
	rgba := ocr.ToRGBA(img)
	if rgba == nil {
		return
	}
	if p.qrWin != nil && !p.qrWin.closed {
		w := p.qrWin
		w.setImage(rgba)
		if !p.headless() && w.win != nil {
			w.win.Show()
			w.win.Focus()
			w.win.Invalidate()
		}
		return
	}

	w := &qrWindow{
		plugin:      p,
		img:         rgba,
		showPreview: true,
		copiedIdx:   -1,
	}
	if !p.headless() {
		w.previewBitmap = ui.NewBitmap(rgba)
	}
	p.qrWin = w
	w.startScan()

	if p.headless() {
		return
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          i18n.S("二维码识别", "QR Code Recognition"),
		Width:          qrWindowWidth,
		Height:         qrWindowHeight,
		MinWidth:       500,
		MinHeight:      340,
		Vibrancy:       mygo.VibrancyMica,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(w.view),
	})
	w.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		w.handleClosed()
	})
	win.Show()
	win.Focus()
}

func (w *qrWindow) setImage(img *image.RGBA) {
	w.img = img
	if w.plugin != nil && !w.plugin.headless() && img != nil {
		w.previewBitmap = ui.NewBitmap(img)
	}
	w.results = nil
	w.errMsg = ""
	w.elapsedMs = 0
	w.status = ""
	w.statusIsErr = false
	w.copiedIdx = -1
	w.copiedAt = time.Time{}
	w.startScan()
}

func (w *qrWindow) handleClosed() {
	w.closed = true
	w.scanSeq++
	w.img = nil
	w.previewBitmap = nil
	if w.plugin != nil {
		if w.plugin.qrWin == w {
			w.plugin.qrWin = nil
		}
		w.plugin.schedulePostCaptureTrim()
		w.plugin.notifyWindowClosed()
	}
}

func (w *qrWindow) closeWindow() {
	if w.closed {
		return
	}
	w.closed = true
	w.scanSeq++
	if w.win != nil {
		w.win.Close()
		return
	}
	if w.plugin != nil && w.plugin.qrWin == w {
		w.plugin.qrWin = nil
	}
}

func (w *qrWindow) invalidate() {
	if w.win != nil && !w.closed && !w.win.IsDestroyed() {
		w.win.Invalidate()
	}
}

func (w *qrWindow) startScan() {
	w.scanSeq++
	seq := w.scanSeq
	src := w.img
	if src == nil {
		w.loading = false
		w.results = nil
		w.errMsg = ""
		return
	}

	if w.plugin == nil || w.plugin.headless() {
		start := time.Now()
		res, err := qr.Decode(src)
		w.elapsedMs = time.Since(start).Milliseconds()
		w.loading = false
		if err != nil {
			w.errMsg = err.Error()
			w.results = nil
			return
		}
		w.results = res
		w.errMsg = ""
		return
	}

	w.loading = true
	w.errMsg = ""
	w.results = nil
	w.invalidate()

	go func() {
		start := time.Now()
		res, err := qr.Decode(src)
		elapsed := time.Since(start).Milliseconds()
		mygo.RunOnMain(func() {
			if w.closed || seq != w.scanSeq {
				return
			}
			w.loading = false
			w.elapsedMs = elapsed
			if err != nil {
				w.errMsg = err.Error()
				w.results = nil
			} else {
				w.results = res
				w.errMsg = ""
			}
			w.invalidate()
		})
	}()
}

func (w *qrWindow) activeBadge() string {
	if w.loading {
		return i18n.S("扫描中", "Scanning")
	}
	if len(w.results) == 0 {
		return ""
	}
	if w.elapsedMs > 0 {
		return i18n.F("%d 个 · %dms", "%d found · %dms", len(w.results), w.elapsedMs)
	}
	return i18n.F("%d 个", "%d found", len(w.results))
}

func (w *qrWindow) combinedText() string {
	if len(w.results) == 0 {
		return ""
	}
	parts := make([]string, len(w.results))
	for i, r := range w.results {
		parts[i] = r.Text
	}
	return strings.Join(parts, "\n")
}

func (w *qrWindow) copyText(text string, idx int, closeAfter bool) {
	if text == "" || w.plugin == nil {
		return
	}
	if err := w.plugin.copyPinText(text); err != nil {
		w.status = i18n.F("复制失败：%v", "Copy failed: %v", err)
		w.statusIsErr = true
		w.invalidate()
		return
	}
	w.copiedIdx = idx
	w.copiedAt = time.Now()
	w.status = i18n.S("已复制到剪贴板", "Copied to clipboard")
	w.statusIsErr = false
	if closeAfter {
		w.closeWindow()
		return
	}
	w.invalidate()
}

func (w *qrWindow) openURL(raw string) {
	trimmed := strings.TrimSpace(raw)
	if !qr.IsHTTPURL(trimmed) {
		return
	}
	if w.plugin != nil && w.plugin.headless() {
		w.status = i18n.S("已打开链接", "Opened link")
		w.statusIsErr = false
		return
	}
	if err := mygo.Shell.OpenExternal(trimmed); err != nil {
		w.status = i18n.F("打开链接失败：%v", "Failed to open link: %v", err)
		w.statusIsErr = true
	} else {
		w.status = i18n.S("已在默认浏览器中打开链接", "Opened link in default browser")
		w.statusIsErr = false
	}
	w.invalidate()
}

func (w *qrWindow) view(c *ui.Context) {
	if w.closed {
		return
	}
	pal := pureui.ApplyTheme(c)

	if c.Shortcut(0, ui.KeyEscape) {
		w.closeWindow()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyEnter) && len(w.results) > 0 {
		w.copyText(w.combinedText(), -2, true)
		return
	}

	winW, _ := c.Size()

	root := ui.Column(c).Fill()
	if pal.Vibrant {
		root.Background(ui.Transparent)
	} else {
		root.Background(pal.Bg)
	}

	root.Children(func() {
		pureui.WindowTitleBar(c, pal, pureui.IconQRCode, pal.Accent, pal.AccentEnd,
			i18n.S("二维码识别", "QR Code Recognition"), w.activeBadge(), 40, func() {
				pureui.IconButton(c, pureui.IconImage, i18n.S("原图预览", "Source Preview"),
					i18n.S("显示或隐藏选区原图", "Toggle source preview"), w.showPreview, false, pal).
					OnClick(func() {
						w.showPreview = !w.showPreview
						w.invalidate()
					})
			})

		ui.Box(c).Height(1).FillWidth().Background(pal.Border)

		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Padding(10, 14, 8, 14).Gap(10).Children(func() {
			if w.showPreview && w.previewBitmap != nil && winW >= 580 {
				ui.Column(c.Key("qr-preview")).Width(216).FillHeight().Shrink(0).Padding(8).Gap(6).Radius(10).
					Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
					Transition(ui.ElementTransition{
						Enter:    &ui.Motion{X: -10, Collapse: true},
						Exit:     &ui.Motion{X: -10, Collapse: true},
						Duration: 180 * time.Millisecond,
						Ease:     ui.EaseOut,
					}).
					Children(func() {
						ui.Box(c).Grow(1).MinHeight(0).FillWidth().Radius(6).Clip().Draw(w.drawPreview)
						if w.img != nil {
							b := w.img.Bounds()
							meta := fmt.Sprintf("%d × %d px", b.Dx(), b.Dy())
							if len(w.results) > 0 {
								meta = fmt.Sprintf("%d × %d · %s", b.Dx(), b.Dy(), i18n.F("%d 个码", "%d QR", len(w.results)))
							}
							ui.Text(c, meta).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
						}
					})
			}

			ui.Column(c).Grow(1).MinWidth(0).FillHeight().Gap(6).Children(func() {
				switch {
				case w.loading:
					ui.Column(c.Key("qr-loading")).Grow(1).MinHeight(0).FillWidth().Center().Gap(10).Radius(10).
						Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
						Transition(ui.ElementTransition{Enter: &ui.Motion{Y: 6}, Duration: 160 * time.Millisecond, Ease: ui.EaseOut}).
						Children(func() {
							ui.Spinner(c).Label(i18n.S("正在扫描", "Scanning"))
							ui.Text(c, i18n.S("正在识别图像中的二维码…", "Scanning image for QR codes…")).
								FontSize(12.5).TextColor(pal.TextSecondary)
						})

				case w.errMsg != "":
					ui.Column(c.Key("qr-error")).Grow(1).MinHeight(0).FillWidth().Center().Padding(20).Gap(12).Radius(10).
						Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
						Transition(ui.ElementTransition{Enter: &ui.Motion{Y: 6}, Duration: 160 * time.Millisecond, Ease: ui.EaseOut}).
						Children(func() {
							ui.Icon(c, pureui.IconAlertCircle).Size(24, 24).TextColor(pal.Warning)
							ui.Text(c, w.errMsg).FontSize(12.5).LineHeight(1.45).TextAlign(ui.Center).
								MaxWidth(360).TextColor(pal.Text)
							retryBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(7).Gap(5).AlignItems(ui.Center).
								Label(i18n.S("重试", "Retry")).Background(pal.ControlBg).Border(1, pal.Border).Transition(pureui.HoverTransition)
							if retryBtn.Hovered() {
								retryBtn.Background(pal.CardHover).Border(1, pal.BorderStrong)
							}
							retryBtn.Children(func() {
								ui.Icon(c, pureui.IconRefreshCw).Size(13, 13).TextColor(pal.TextSecondary)
								ui.Text(c, i18n.S("重试", "Retry")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
							})
							retryBtn.OnClick(w.startScan)
						})

				case len(w.results) == 0:
					ui.Column(c.Key("qr-empty")).Grow(1).MinHeight(0).FillWidth().Center().Padding(20).Gap(10).Radius(10).
						Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
						Transition(ui.ElementTransition{Enter: &ui.Motion{Y: 6}, Duration: 160 * time.Millisecond, Ease: ui.EaseOut}).
						Children(func() {
							ui.Icon(c, pureui.IconQRCode).Size(28, 28).TextColor(pal.TextMuted)
							ui.Text(c, i18n.S("未检测到二维码", "No QR code detected")).
								FontSize(13.5).FontWeight(600).TextColor(pal.Text)
							ui.Text(c, i18n.S("请确保框选区域包含清晰的二维码及周围留白。", "Make sure the selection includes a clear QR code with a margin around it.")).
								FontSize(12).LineHeight(1.45).TextAlign(ui.Center).MaxWidth(340).TextColor(pal.TextSecondary)
						})

				default:
					ui.Scroll(c.Key("qr-results")).Grow(1).MinHeight(0).FillWidth().
						Transition(ui.ElementTransition{Enter: &ui.Motion{Y: 6}, Duration: 160 * time.Millisecond, Ease: ui.EaseOut}).
						Children(func() {
							ui.Column(c).FillWidth().Gap(8).Children(func() {
								for i, res := range w.results {
									w.resultCard(c, pal, i, res)
								}
							})
						})
				}

				if w.status != "" {
					statusCol := pal.TextMuted
					if w.statusIsErr {
						statusCol = pal.Danger
					}
					ui.Text(c, w.status).FontSize(11).LineHeight(1.4).TextColor(statusCol)
				}
			})
		})

		ui.Row(c).FillWidth().Shrink(0).Padding(2, 14, 12, 14).Gap(8).AlignItems(ui.Center).Children(func() {
			if len(w.results) > 0 {
				ui.Text(c, i18n.F("共 %d 个结果", "%d result(s)", len(w.results))).
					FontSize(11).SingleLine().TextColor(pal.TextMuted)
				ui.Spacer(c)
				copyLabel := i18n.S("复制内容", "Copy")
				if len(w.results) > 1 {
					copyLabel = i18n.S("复制全部", "Copy All")
				}
				copyIcon := pureui.IconCopy
				if w.copiedIdx == -2 && !w.copiedAt.IsZero() && time.Since(w.copiedAt) < 1500*time.Millisecond {
					copyLabel = i18n.S("已复制", "Copied")
					copyIcon = pureui.IconCheck
				}
				copyBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(7).Gap(5).Center().
					Label(copyLabel).
					Tooltip(i18n.S("复制并支持 Ctrl+Enter 复制关闭", "Copy (Ctrl+Enter copy & close)")).
					Transition(pureui.HoverTransition)
				if copyBtn.Pressed() {
					copyBtn.Background(pal.AccentPressed)
				} else if copyBtn.Hovered() {
					copyBtn.Gradient(pal.AccentHover, pal.Accent, 135)
				} else {
					copyBtn.Gradient(pal.Accent, pal.AccentEnd, 135)
				}
				copyBtn.Children(func() {
					ui.Icon(c, copyIcon).Size(13, 13).TextColor(pal.AccentText)
					ui.Text(c, copyLabel).FontSize(11.5).FontWeight(600).SingleLine().TextColor(pal.AccentText)
				})
				copyBtn.OnClick(func() { w.copyText(w.combinedText(), -2, false) })
				return
			}
			ui.Spacer(c)
			ui.Button(c, i18n.S("关闭", "Close")).Height(28).FontSize(11.5).
				OnClick(w.closeWindow).Border(0, ui.Transparent)
		})
	})
}

func (w *qrWindow) resultCard(c *ui.Context, pal pureui.Palette, idx int, res qr.Result) {
	ui.Column(c).FillWidth().Padding(12).Gap(8).Radius(10).
		Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
		Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if len(w.results) > 1 {
					pureui.PillBadge(c, fmt.Sprintf("#%d", idx+1), pal.TextSecondary, pal.ControlBg)
				}
				if res.IsURL {
					pureui.PillBadge(c, i18n.S("网址链接", "URL"), pal.Accent, pal.AccentSoft)
				} else {
					pureui.PillBadge(c, i18n.S("文本", "Text"), pal.TextSecondary, pal.ControlBg)
				}
				ui.Text(c, i18n.F("%d 字节", "%d bytes", len(res.Text))).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
				ui.Spacer(c)
				if res.IsURL {
					pureui.IconButton(c, pureui.IconExternalLink,
						i18n.S("打开链接", "Open Link"), i18n.S("在浏览器中打开链接", "Open link in browser"),
						false, false, pal).Size(26, 26).OnClick(func() { w.openURL(res.Text) })
				}
				copied := w.copiedIdx == idx && !w.copiedAt.IsZero() && time.Since(w.copiedAt) < 1500*time.Millisecond
				copyIcon := pureui.IconCopy
				label := i18n.S("复制", "Copy")
				if copied {
					copyIcon = pureui.IconCheck
					label = i18n.S("已复制", "Copied")
				}
				pureui.IconButton(c, copyIcon, label, label, copied, false, pal).Size(26, 26).
					OnClick(func() { w.copyText(res.Text, idx, false) })
			})

			ui.Box(c).FillWidth().Padding(10, 12).Radius(8).Background(pal.BgInset).Border(1, pal.Border).Children(func() {
				ui.Text(c, res.Text).FontSize(12.5).LineHeight(1.5).TextColor(pal.Text)
			})
		})
}

func (w *qrWindow) drawPreview(p *ui.Painter, r ui.Rect) {
	if w.previewBitmap == nil || w.img == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	b := w.img.Bounds()
	iw, ih := float32(b.Dx()), float32(b.Dy())
	if iw <= 0 || ih <= 0 {
		return
	}
	scale := minf(r.W/iw, r.H/ih)
	dw, dh := iw*scale, ih*scale
	dst := ui.Rect{
		X: r.X + (r.W-dw)/2,
		Y: r.Y + (r.H-dh)/2,
		W: dw,
		H: dh,
	}
	p.Image(w.previewBitmap, dst, ui.FillBox)
	strokeCol := ui.RGBA(59, 130, 246, 0.85)
	fillCol := ui.RGBA(59, 130, 246, 0.14)
	for _, res := range w.results {
		if res.Box.Empty() {
			continue
		}
		boxR := ui.Rect{
			X: dst.X + float32(res.Box.Min.X)*scale,
			Y: dst.Y + float32(res.Box.Min.Y)*scale,
			W: float32(res.Box.Dx()) * scale,
			H: float32(res.Box.Dy()) * scale,
		}
		p.Fill(boxR, fillCol, 3)
		p.Stroke(boxR, strokeCol, 3, 1.5)
	}
}
