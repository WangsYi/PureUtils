package pureshot

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/pureshot/ocr"
)

const (
	ocrWindowWidth  = 740
	ocrWindowHeight = 490
)

type ocrWindow struct {
	plugin *Plugin
	win    *mygo.Window

	img           *image.RGBA
	previewBitmap *ui.Bitmap
	showPreview   bool

	engineMode string
	mergeLines bool

	result    *ocr.Result
	text      string
	loading   bool
	errMsg      string
	needDLTip   bool
	status      string
	statusIsErr bool
	copiedAt    time.Time

	downloading  bool
	dlDownloaded int64
	dlTotal      int64
	dlSource     string
	dlStage      string
	dlCancel     context.CancelFunc

	recSeq    uint64
	recCancel context.CancelFunc
	closed    bool
}

// ShowOCRWindowForImage opens (or reuses) the Mica OCR result window for img
// and starts text extraction immediately.
func (p *Plugin) ShowOCRWindowForImage(img image.Image) {
	rgba := ocr.ToRGBA(img)
	if rgba == nil {
		return
	}
	cfg := p.Config().OCR
	if p.ocrWin != nil && !p.ocrWin.closed {
		w := p.ocrWin
		w.setImage(rgba, cfg)
		if !p.headless() && w.win != nil {
			w.win.Show()
			w.win.Focus()
			w.win.Invalidate()
		}
		return
	}

	w := &ocrWindow{
		plugin:      p,
		img:         rgba,
		showPreview: true,
		engineMode:  cfg.Engine,
		mergeLines:  cfg.MergeLines,
	}
	if !p.headless() {
		w.previewBitmap = ui.NewBitmap(rgba)
	}
	p.ocrWin = w
	w.startRecognize(cfg.Engine)

	if p.headless() {
		return
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          i18n.S("文字识别", "Text Recognition"),
		Width:          ocrWindowWidth,
		Height:         ocrWindowHeight,
		MinWidth:       520,
		MinHeight:      360,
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

func (w *ocrWindow) setImage(img *image.RGBA, cfg config.OCRConfig) {
	w.cancelRecognize()
	w.img = img
	if w.plugin != nil && !w.plugin.headless() && img != nil {
		w.previewBitmap = ui.NewBitmap(img)
	}
	w.engineMode = cfg.Engine
	w.mergeLines = cfg.MergeLines
	w.result = nil
	w.text = ""
	w.errMsg = ""
	w.needDLTip = false
	w.status = ""
	w.statusIsErr = false
	w.copiedAt = time.Time{}
	w.startRecognize(cfg.Engine)
}

func (w *ocrWindow) handleClosed() {
	w.closed = true
	w.cancelRecognize()
	w.cancelDownload()
	w.img = nil
	w.previewBitmap = nil
	if w.plugin != nil {
		if w.plugin.ocrWin == w {
			w.plugin.ocrWin = nil
		}
		w.plugin.schedulePostCaptureTrim()
		w.plugin.notifyWindowClosed()
	}
}

func (w *ocrWindow) closeWindow() {
	if w.closed {
		return
	}
	w.closed = true
	w.cancelRecognize()
	w.cancelDownload()
	if w.win != nil {
		w.win.Close()
		return
	}
	if w.plugin != nil && w.plugin.ocrWin == w {
		w.plugin.ocrWin = nil
	}
}

func (w *ocrWindow) invalidate() {
	if w.win != nil {
		w.win.Invalidate()
	}
}

func (w *ocrWindow) cancelRecognize() {
	if w.recCancel != nil {
		w.recCancel()
		w.recCancel = nil
	}
}

func (w *ocrWindow) cancelDownload() {
	if w.dlCancel != nil {
		w.dlCancel()
		w.dlCancel = nil
	}
}

func (w *ocrWindow) startRecognize(mode string) {
	if w.closed || w.img == nil || w.plugin == nil || w.plugin.ocrSvc == nil {
		return
	}
	w.cancelRecognize()
	w.recSeq++
	seq := w.recSeq
	w.engineMode = mode
	w.loading = true
	w.errMsg = ""
	w.needDLTip = false
	w.status = ""
	w.statusIsErr = false

	cfg := w.plugin.Config().OCR
	opts := ocr.Options{
		EngineMode:      mode,
		WindowsLanguage: cfg.WindowsLanguage,
		MergeLines:      w.mergeLines,
	}
	img := w.img
	svc := w.plugin.ocrSvc

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	w.recCancel = cancel

	applyResult := func(res *ocr.Result, err error) {
		if w.closed || seq != w.recSeq {
			cancel()
			return
		}
		cancel()
		w.recCancel = nil
		w.loading = false
		if err != nil {
			w.result = nil
			w.needDLTip = errors.Is(err, ocr.ErrEnhancedNotInstalled) || errors.Is(err, ocr.ErrNoWindowsLanguages)
			w.errMsg = formatOCRError(err)
			w.invalidate()
			return
		}
		w.result = res
		if res != nil {
			w.text = res.Text
		} else {
			w.text = ""
		}
		if strings.TrimSpace(w.text) == "" {
			w.status = i18n.S("未识别到文字，可重试或下载 PP-OCRv5 增强引擎", "No text detected; retry or try PP-OCRv5 enhanced engine")
		}
		w.invalidate()
	}

	if w.plugin.headless() {
		res, err := svc.Recognize(ctx, img, opts)
		applyResult(res, err)
		return
	}

	go func() {
		res, err := svc.Recognize(ctx, img, opts)
		mygo.RunOnMain(func() { applyResult(res, err) })
	}()
}

func formatOCRError(err error) string {
	switch {
	case errors.Is(err, ocr.ErrEnhancedNotInstalled):
		return i18n.S("尚未安装 PP-OCRv5 增强引擎，请先下载安装或切换至 Windows 原生识别。",
			"PP-OCRv5 enhanced engine is not installed yet. Download it now or switch to Windows OCR.")
	case errors.Is(err, ocr.ErrNoWindowsLanguages):
		return i18n.S("系统未安装 Windows OCR 语言包，请在 Windows 设置中添加语言，或直接下载 PP-OCRv5 增强引擎。",
			"No Windows OCR language pack is installed. Install one in Windows Settings, or download the PP-OCRv5 enhanced engine.")
	case errors.Is(err, ocr.ErrEmptyImage):
		return i18n.S("图像为空，无法识别。", "Image is empty.")
	default:
		return i18n.S("文字识别失败: ", "OCR recognition failed: ") + err.Error()
	}
}

func (w *ocrWindow) startDownload() {
	if w.downloading || w.closed || w.plugin == nil || w.plugin.ocrSvc == nil || w.plugin.ocrSvc.Manager() == nil {
		return
	}
	if w.plugin.headless() {
		return
	}
	mgr := w.plugin.ocrSvc.Manager()
	source := "auto"
	if w.plugin.host != nil {
		if s := strings.TrimSpace(w.plugin.host.HostConfig().Update.DownloadSource); s != "" {
			source = s
		}
	}

	w.downloading = true
	w.dlDownloaded = 0
	w.dlTotal = 0
	w.dlSource = ""
	w.dlStage = ""
	w.statusIsErr = false
	w.status = i18n.S("正在通过镜像加速源下载 PP-OCRv5 增强引擎…", "Downloading PP-OCRv5 enhanced engine via mirror…")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	w.dlCancel = cancel

	go func() {
		var lastTick time.Time
		var lastStage, lastSource string
		err := mgr.DownloadWithProgress(ctx, source, "", func(pr ocr.DownloadProgress) {
			now := time.Now()
			changedStage := pr.Stage != lastStage || pr.SourceLabel != lastSource
			if !changedStage && pr.Total > 0 && pr.Downloaded < pr.Total && now.Sub(lastTick) < 120*time.Millisecond {
				return
			}
			lastTick = now
			lastStage = pr.Stage
			lastSource = pr.SourceLabel
			mygo.RunOnMain(func() {
				if w.closed {
					return
				}
				w.dlDownloaded = pr.Downloaded
				w.dlTotal = pr.Total
				w.dlSource = pr.SourceLabel
				w.dlStage = pr.Stage
				if w.downloading {
					w.status = formatOCRDownloadProgress(w.dlStage, w.dlSource, w.dlDownloaded, w.dlTotal)
				}
				w.invalidate()
			})
		})
		mygo.RunOnMain(func() {
			cancel()
			w.dlCancel = nil
			w.downloading = false
			if w.closed {
				return
			}
			if err != nil {
				w.statusIsErr = !errors.Is(err, context.Canceled)
				w.status = formatOCRDownloadError(err)
				w.invalidate()
				return
			}
			w.statusIsErr = false
			w.status = i18n.S("增强引擎已就绪，正在重新识别…", "Enhanced engine ready, re-recognizing…")
			w.startRecognize(ocr.EngineEnhanced)
		})
	}()
}

func (w *ocrWindow) toggleMergeLines() {
	w.mergeLines = !w.mergeLines
	if w.result != nil {
		w.text = ocr.FormatLines(w.result.Lines, w.mergeLines)
	}
	if w.plugin != nil {
		cfg := w.plugin.Config()
		cfg.OCR.MergeLines = w.mergeLines
		_ = w.plugin.ApplyConfig(cfg)
	}
	w.invalidate()
}

func (w *ocrWindow) copyAll(andClose bool) {
	if strings.TrimSpace(w.text) == "" || w.plugin == nil {
		return
	}
	if err := w.plugin.copyPinText(w.text); err != nil {
		w.status = i18n.S("复制失败: ", "Copy failed: ") + err.Error()
		w.invalidate()
		return
	}
	w.copiedAt = time.Now()
	if andClose {
		w.closeWindow()
		return
	}
	w.invalidate()
}

func (w *ocrWindow) pinText() {
	if strings.TrimSpace(w.text) == "" || w.plugin == nil {
		return
	}
	w.plugin.ShowPinText(w.text)
}

func (w *ocrWindow) activeBadge() string {
	if w.loading {
		return i18n.S("识别中…", "Scanning…")
	}
	if w.result != nil {
		switch w.result.EngineID {
		case ocr.EngineEnhanced:
			if w.result.ElapsedMs > 0 {
				return fmt.Sprintf("PP-OCRv5 · %dms", w.result.ElapsedMs)
			}
			return "PP-OCRv5"
		case ocr.EngineWindows:
			if w.result.ElapsedMs > 0 {
				return fmt.Sprintf("Windows OCR · %dms", w.result.ElapsedMs)
			}
			return "Windows OCR"
		}
	}
	if w.engineMode == ocr.EngineEnhanced {
		return "PP-OCRv5"
	}
	return "Windows OCR"
}

func (w *ocrWindow) view(c *ui.Context) {
	if w.closed {
		return
	}
	pal := pureui.ApplyTheme(c)

	if c.Shortcut(0, ui.KeyEscape) {
		w.closeWindow()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyEnter) {
		w.copyAll(true)
		return
	}

	winW, _ := c.Size()
	enhancedReady := w.plugin != nil && w.plugin.ocrSvc != nil && w.plugin.ocrSvc.EnhancedAvailable()

	root := ui.Column(c).Fill()
	if pal.Vibrant {
		root.Background(ui.Transparent)
	} else {
		root.Background(pal.Bg)
	}

	root.Children(func() {
		pureui.WindowTitleBar(c, pal, pureui.IconScanText, pal.Accent, pal.AccentEnd,
			i18n.S("文字识别", "Text Recognition"), w.activeBadge(), 40, func() {
				pureui.IconButton(c, pureui.IconImage, i18n.S("原图预览", "Source Preview"),
					i18n.S("显示或隐藏选区原图", "Toggle source preview"), w.showPreview, false, pal).
					OnClick(func() {
						w.showPreview = !w.showPreview
						w.invalidate()
					})
			})

		ui.Box(c).Height(1).FillWidth().Background(pal.Border)

		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Padding(10, 14, 8, 14).Gap(10).Children(func() {
			if w.showPreview && w.previewBitmap != nil && winW >= 600 {
				ui.Column(c.Key("ocr-preview")).Width(216).FillHeight().Shrink(0).Padding(8).Gap(6).Radius(10).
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
							if w.result != nil {
								meta = fmt.Sprintf("%d × %d · %d %s", b.Dx(), b.Dy(), len(w.result.Lines), i18n.S("行", "lines"))
							}
							ui.Text(c, meta).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
						}
					})
			}

			ui.Column(c).Grow(1).MinWidth(0).FillHeight().Gap(6).Children(func() {
				switch {
				case w.loading:
					ui.Column(c.Key("ocr-loading")).Grow(1).MinHeight(0).FillWidth().Center().Gap(10).Radius(10).
						Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
						Transition(ui.ElementTransition{Enter: &ui.Motion{Y: 6}, Duration: 160 * time.Millisecond, Ease: ui.EaseOut}).
						Children(func() {
							ui.Spinner(c).Label(i18n.S("正在识别", "Recognizing"))
							ui.Text(c, i18n.S("正在识别图像中的文字…", "Recognizing text in image…")).
								FontSize(12.5).TextColor(pal.TextSecondary)
						})

				case w.errMsg != "":
					ui.Column(c.Key("ocr-error")).Grow(1).MinHeight(0).FillWidth().Center().Padding(20).Gap(12).Radius(10).
						Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
						Transition(ui.ElementTransition{Enter: &ui.Motion{Y: 6}, Duration: 160 * time.Millisecond, Ease: ui.EaseOut}).
						Children(func() {
							ui.Icon(c, pureui.IconAlertCircle).Size(24, 24).TextColor(pal.Warning)
							ui.Text(c, w.errMsg).FontSize(12.5).LineHeight(1.45).TextAlign(ui.Center).
								MaxWidth(360).TextColor(pal.Text)
							ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								retryBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(7).Gap(5).AlignItems(ui.Center).
									Label(i18n.S("重试", "Retry")).Background(pal.ControlBg).Border(1, pal.Border).Transition(pureui.HoverTransition)
								if retryBtn.Hovered() {
									retryBtn.Background(pal.CardHover).Border(1, pal.BorderStrong)
								}
								retryBtn.Children(func() {
									ui.Icon(c, pureui.IconRefreshCw).Size(13, 13).TextColor(pal.TextSecondary)
									ui.Text(c, i18n.S("重试", "Retry")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
								})
								retryBtn.OnClick(func() {
									w.startRecognize(w.engineMode)
								})
								if w.engineMode != ocr.EngineWindows && w.plugin != nil && w.plugin.ocrSvc != nil && w.plugin.ocrSvc.WindowsAvailable() {
									ui.Button(c, i18n.S("使用 Windows OCR", "Use Windows OCR")).OnClick(func() {
										w.startRecognize(ocr.EngineWindows)
									}).Border(0, ui.Transparent)
								}
								if !enhancedReady && !w.downloading {
									ui.PrimaryButton(c, i18n.S("下载 PP-OCRv5 引擎", "Get PP-OCRv5 Engine")).OnClick(w.startDownload)
								}
							})
						})

				default:
					ui.Box(c.Key("ocr-result")).Grow(1).MinHeight(0).FillWidth().Padding(4).Radius(10).
						Background(pal.CardBg).Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).
						Transition(ui.ElementTransition{Enter: &ui.Motion{Y: 6}, Duration: 160 * time.Millisecond, Ease: ui.EaseOut}).
						Children(func() {
							ui.TextArea(c, &w.text).Fill().
								Label(i18n.S("识别结果文本", "Recognized OCR text")).
								Border(0, ui.Transparent).FocusRing(false)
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
			ui.Row(c).Grow(1).MinWidth(0).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				pureui.IconButton(c, pureui.IconWrapText,
					i18n.S("合并断行", "Merge Lines"),
					i18n.S("合并视觉自动换行的连续文本", "Merge visually wrapped lines into paragraphs"),
					w.mergeLines, false, pal).OnClick(w.toggleMergeLines)

				switch {
				case enhancedReady:
					curEnhanced := w.engineMode == ocr.EngineEnhanced ||
						(w.result != nil && w.result.EngineID == ocr.EngineEnhanced)
					switchLabel := i18n.S("用 PP-OCRv5 重识别", "Re-run PP-OCRv5")
					nextEngine := ocr.EngineEnhanced
					if curEnhanced {
						switchLabel = i18n.S("用 Windows OCR 重识别", "Re-run Windows OCR")
						nextEngine = ocr.EngineWindows
					}
					pureui.IconButton(c, pureui.IconRefreshCw, switchLabel, switchLabel, false, false, pal).
						Disabled(w.loading).
						OnClick(func() {
							w.startRecognize(nextEngine)
						})

				case w.downloading:
					pctText := i18n.S("下载中…", "Downloading…")
					if w.dlTotal > 0 {
						pctText = i18n.F("下载中 %d%%", "Downloading %d%%", w.dlDownloaded*100/w.dlTotal)
					} else if w.dlDownloaded > 0 {
						pctText = i18n.F("已下载 %.1f MB", "Downloaded %.1f MB", float64(w.dlDownloaded)/(1024*1024))
					}
					pureui.PillBadge(c, pctText, pal.Accent, pal.AccentSoft)
					pureui.IconButton(c, pureui.IconClose, i18n.S("取消", "Cancel"), i18n.S("取消下载", "Cancel download"), false, true, pal).
						OnClick(w.cancelDownload)

				default:
					dlBtn := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(7).Gap(5).AlignItems(ui.Center).
						Label(i18n.S("下载 PP-OCRv5 增强引擎", "Get PP-OCRv5 Engine")).
						Tooltip(i18n.S("下载约 13 MB 本地 PP-OCRv5 引擎，中英混排与代码更准", "Download ~13 MB offline PP-OCRv5 engine for higher CJK & code accuracy")).
						Background(pal.ControlBg).Border(1, pal.Border).Transition(pureui.HoverTransition)
					if dlBtn.Hovered() {
						dlBtn.Background(pal.CardHover).Border(1, pal.BorderStrong)
					}
					dlBtn.Children(func() {
						ui.Icon(c, pureui.IconDownload).Size(13, 13).TextColor(pal.TextSecondary)
						ui.Text(c, "PP-OCRv5").FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
					})
					dlBtn.OnClick(w.startDownload)
				}
			})

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				empty := strings.TrimSpace(w.text) == ""
				pureui.IconButton(c, pureui.IconPin, i18n.S("贴到桌面", "Pin"), i18n.S("贴到桌面", "Pin to screen"), false, false, pal).
					Disabled(empty).OnClick(w.pinText)

				copyLabel := i18n.S("复制全部", "Copy All")
				copyIcon := pureui.IconCopy
				if !w.copiedAt.IsZero() && time.Since(w.copiedAt) < 1500*time.Millisecond {
					copyLabel = i18n.S("已复制", "Copied")
					copyIcon = pureui.IconCheck
				}
				copyBtn := ui.ButtonBase(c).Height(28).Padding(0, 12).Radius(7).Gap(5).Center().
					Label(copyLabel).Disabled(empty).
					Tooltip(i18n.S("复制全部识别文本 (Ctrl+Enter 复制并关闭)", "Copy all text (Ctrl+Enter copy & close)")).
					Transition(pureui.HoverTransition)
				if empty {
					copyBtn.Background(pal.ControlBg)
				} else if copyBtn.Pressed() {
					copyBtn.Background(pal.AccentPressed)
				} else if copyBtn.Hovered() {
					copyBtn.Gradient(pal.AccentHover, pal.Accent, 135)
				} else {
					copyBtn.Gradient(pal.Accent, pal.AccentEnd, 135)
				}
				fg := pal.AccentText
				if empty {
					fg = pal.TextMuted
				}
				copyBtn.Children(func() {
					ui.Icon(c, copyIcon).Size(13, 13).TextColor(fg)
					ui.Text(c, copyLabel).FontSize(11.5).FontWeight(600).SingleLine().TextColor(fg).ContentTransition(ui.ContentTransition{})
				})
				copyBtn.OnClick(func() { w.copyAll(false) })
			})
		})
	})
}

func (w *ocrWindow) drawPreview(p *ui.Painter, r ui.Rect) {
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
	if w.result != nil {
		strokeCol := ui.RGBA(59, 130, 246, 0.72)
		fillCol := ui.RGBA(59, 130, 246, 0.14)
		for _, ln := range w.result.Lines {
			if ln.Box.W <= 0 || ln.Box.H <= 0 {
				continue
			}
			boxR := ui.Rect{
				X: dst.X + ln.Box.X*scale,
				Y: dst.Y + ln.Box.Y*scale,
				W: ln.Box.W * scale,
				H: ln.Box.H * scale,
			}
			p.Fill(boxR, fillCol, 2)
			p.Stroke(boxR, strokeCol, 2, 1)
		}
	}
}

func truncatePreview(s string, maxRunes int) string {
	clean := strings.Join(strings.Fields(s), " ")
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes]) + "…"
}
