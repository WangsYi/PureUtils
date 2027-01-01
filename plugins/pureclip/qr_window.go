package pureclip

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	"pureutils/pkg/purekit/qr"
	pureui "pureutils/pkg/purekit/ui"
)

const (
	qrWindowWidth  = 460
	qrWindowHeight = 560
)

type qrWindow struct {
	plugin *Plugin
	win    *mygo.Window

	content  string
	byteSize int
	isURL    bool
	img      *image.RGBA
	pngBytes []byte
	bitmap   *ui.Bitmap
	errTitle string
	errMsg   string

	status      string
	statusIsErr bool
	copiedKind  string
	copiedAt    time.Time
	closed      bool
}

func extractQRContent(rec *Record) (text string, errTitle string, errMsg string) {
	if rec == nil {
		return "", i18n.S("记录不存在", "Entry Not Found"),
			i18n.S("未找到对应的剪贴板记录。", "The selected clipboard entry could not be found.")
	}
	if rec.Kind == core.KindImage {
		return "", i18n.S("不支持图片记录", "Images Not Supported"),
			i18n.S("图片记录无法直接生成二维码，请选择文本、富文本或文件记录。", "Image entries cannot be encoded as a QR code. Select a text, rich text, or file entry instead.")
	}
	if rec.BodyTruncated {
		return "", i18n.S("内容超出大小限制", "Content Exceeds Size Limit"),
			i18n.F("该记录内容过长并已被历史记录截断（上限 %d 字节），无法生成完整二维码。", "This entry is too large and was truncated in history (limit %d bytes), so a complete QR code cannot be generated.", qr.MaxEncodeBytes)
	}
	if rec.Kind == core.KindFiles {
		payload := DecodePayload(rec.PayloadJSON)
		lines := make([]string, 0, len(payload.Files))
		for _, f := range payload.Files {
			if s := strings.TrimSpace(f); s != "" {
				lines = append(lines, s)
			}
		}
		text = strings.Join(lines, "\n")
	} else {
		text = rec.Body
	}
	if strings.TrimSpace(text) == "" {
		return "", i18n.S("内容为空", "Empty Content"),
			i18n.S("该记录没有可用于生成二维码的文本内容。", "This entry has no text content to encode as a QR code.")
	}
	if len(text) > qr.MaxEncodeBytes {
		return "", i18n.S("内容超出大小限制", "Content Exceeds Size Limit"),
			i18n.F("当前内容 %d 字节，超出二维码生成上限 %d 字节，请精简后再试。", "Content is %d bytes, exceeding the %d-byte QR code limit. Shorten it and try again.", len(text), qr.MaxEncodeBytes)
	}
	return text, "", ""
}

// ShowQRWindowForRecord opens (or reuses) the Mica QR generator window for a single clipboard record.
func (p *Plugin) ShowQRWindowForRecord(rec *Record) {
	if p.qrWin != nil && !p.qrWin.closed {
		w := p.qrWin
		w.setRecord(rec)
		if !p.headless() && w.win != nil {
			w.win.Show()
			w.win.Focus()
			w.win.Invalidate()
		}
		return
	}

	w := &qrWindow{plugin: p}
	w.setRecord(rec)
	p.qrWin = w

	if p.headless() {
		return
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          i18n.S("二维码生成", "QR Code Generator"),
		Width:          qrWindowWidth,
		Height:         qrWindowHeight,
		MinWidth:       380,
		MinHeight:      460,
		Vibrancy:       mygo.VibrancyMica,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(w.view),
	})
	platform.ApplyWin10HiddenTitleBarFrameFix(platform.HWND(win.NativeHandle()))
	w.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		w.handleClosed()
	})
	win.Show()
	win.Focus()
}

func (w *qrWindow) setRecord(rec *Record) {
	w.content = ""
	w.byteSize = 0
	w.isURL = false
	w.img = nil
	w.pngBytes = nil
	w.bitmap = nil
	w.errTitle = ""
	w.errMsg = ""
	w.status = ""
	w.statusIsErr = false
	w.copiedKind = ""
	w.copiedAt = time.Time{}

	text, errTitle, errMsg := extractQRContent(rec)
	if errMsg != "" {
		if rec != nil && rec.Kind != core.KindImage && rec.Kind != core.KindFiles {
			w.byteSize = len(rec.Body)
		}
		w.errTitle = errTitle
		w.errMsg = errMsg
		return
	}
	w.content = text
	w.byteSize = len(text)
	w.isURL = qr.IsHTTPURL(text)

	img, pngBytes, err := qr.Encode(text, qr.DefaultImageSize)
	if err != nil {
		var szErr *qr.SizeError
		if errors.As(err, &szErr) {
			w.errTitle = i18n.S("内容超出大小限制", "Content Exceeds Size Limit")
			w.errMsg = i18n.F("当前内容 %d 字节，超出二维码生成上限 %d 字节。", "Content is %d bytes, exceeding the %d-byte QR code limit.", szErr.Size, szErr.Max)
		} else {
			w.errTitle = i18n.S("生成失败", "Generation Failed")
			w.errMsg = i18n.F("生成二维码失败：%v", "Failed to generate QR code: %v", err)
		}
		return
	}
	w.img = img
	w.pngBytes = pngBytes
	if w.plugin != nil && !w.plugin.headless() && img != nil {
		w.bitmap = ui.NewBitmap(img)
		w.bitmap.Pixelated()
	}
}

func (w *qrWindow) handleClosed() {
	w.closed = true
	w.img = nil
	w.pngBytes = nil
	w.bitmap = nil
	if w.plugin != nil {
		if w.plugin.qrWin == w {
			w.plugin.qrWin = nil
		}
		w.plugin.notifyWindowHidden()
	}
}

func (w *qrWindow) closeWindow() {
	if w.closed {
		return
	}
	w.closed = true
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

func (w *qrWindow) badgeText() string {
	if w.errMsg != "" {
		return i18n.F("上限 %d B", "Max %d B", qr.MaxEncodeBytes)
	}
	return i18n.F("%d / %d B", "%d / %d B", w.byteSize, qr.MaxEncodeBytes)
}

func (w *qrWindow) copyImage() {
	if len(w.pngBytes) == 0 || w.plugin == nil {
		return
	}
	w.plugin.mu.RLock()
	h := w.plugin.host
	w.plugin.mu.RUnlock()
	if h == nil || h.Clipboard() == nil {
		w.status = i18n.S("剪贴板服务不可用", "Clipboard service unavailable")
		w.statusIsErr = true
		w.invalidate()
		return
	}
	if err := h.Clipboard().WriteImage(w.pngBytes, PluginID); err != nil {
		w.status = i18n.F("复制图片失败：%v", "Failed to copy image: %v", err)
		w.statusIsErr = true
		w.invalidate()
		return
	}
	w.copiedKind = "image"
	w.copiedAt = time.Now()
	w.status = i18n.S("已复制二维码图片到剪贴板", "Copied QR code image to clipboard")
	w.statusIsErr = false
	w.invalidate()
}

func (w *qrWindow) copyText() {
	if w.content == "" || w.plugin == nil {
		return
	}
	w.plugin.mu.RLock()
	h := w.plugin.host
	w.plugin.mu.RUnlock()
	if h == nil || h.Clipboard() == nil {
		w.status = i18n.S("剪贴板服务不可用", "Clipboard service unavailable")
		w.statusIsErr = true
		w.invalidate()
		return
	}
	if err := h.Clipboard().WriteText(w.content, PluginID); err != nil {
		w.status = i18n.F("复制文本失败：%v", "Failed to copy text: %v", err)
		w.statusIsErr = true
		w.invalidate()
		return
	}
	w.copiedKind = "text"
	w.copiedAt = time.Now()
	w.status = i18n.S("已复制原文到剪贴板", "Copied source text to clipboard")
	w.statusIsErr = false
	w.invalidate()
}

func (w *qrWindow) savePNG() {
	if len(w.pngBytes) == 0 || w.plugin == nil || w.plugin.headless() {
		return
	}
	data := append([]byte(nil), w.pngBytes...)
	defaultName := "pureclip-qrcode.png"
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		defaultName = filepath.Join(home, "Downloads", defaultName)
	}
	go func() {
		target, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      w.win,
			Title:       i18n.S("保存二维码图片", "Save QR Code Image"),
			DefaultPath: defaultName,
			Filters:     []mygo.FileFilter{{Name: "PNG", Extensions: []string{"png"}}},
		})
		if err != nil || target == "" {
			return
		}
		if !strings.HasSuffix(strings.ToLower(target), ".png") {
			target += ".png"
		}
		if writeErr := os.WriteFile(target, data, 0o644); writeErr != nil {
			mygo.RunOnMain(func() {
				if w.closed {
					return
				}
				w.status = i18n.F("保存失败：%v", "Save failed: %v", writeErr)
				w.statusIsErr = true
				w.invalidate()
			})
			return
		}
		mygo.RunOnMain(func() {
			if w.closed {
				return
			}
			w.status = i18n.F("已保存：%s", "Saved: %s", filepath.Base(target))
			w.statusIsErr = false
			w.invalidate()
		})
	}()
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
	if c.Shortcut(ui.Cmd, ui.KeyS) && len(w.pngBytes) > 0 {
		w.savePNG()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyC) && len(w.pngBytes) > 0 {
		w.copyImage()
		return
	}

	root := ui.Column(c).Fill()
	if pal.Vibrant {
		root.Background(ui.Transparent)
	} else {
		root.Background(pal.Bg)
	}

	root.Children(func() {
		pureui.WindowTitleBar(c, pal, pureui.IconQRCode, pal.Accent, pal.AccentEnd,
			i18n.S("二维码生成", "QR Code Generator"), w.badgeText(), 40, nil)

		ui.Box(c).Height(1).FillWidth().Background(pal.Border)

		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Padding(14, 16, 8, 16).Gap(10).Children(func() {
			if w.errMsg != "" {
				ui.Column(c).Grow(1).MinHeight(0).FillWidth().Center().Padding(24).Gap(12).Radius(12).
					Background(pal.CardBg).Border(1, winUICardBorder(pal)).
					Children(func() {
						ui.Icon(c, pureui.IconAlertCircle).Size(30, 30).TextColor(pal.Warning)
						ui.Text(c, w.errTitle).FontSize(14).FontWeight(600).TextAlign(ui.Center).TextColor(pal.Text)
						ui.Text(c, w.errMsg).FontSize(12.5).LineHeight(1.5).TextAlign(ui.Center).
							MaxWidth(320).TextColor(pal.TextSecondary)
						if w.byteSize > qr.MaxEncodeBytes {
							pureui.PillBadge(c, i18n.F("%d / %d 字节", "%d / %d bytes", w.byteSize, qr.MaxEncodeBytes), pal.Warning, pal.WarningSoft)
						}
					})
			} else {
				// Always mount the QR code on a crisp white card so cameras scan reliably in Dark Mica.
				ui.Column(c).FillWidth().Center().Padding(12).Radius(12).
					Background(pal.CardBg).Border(1, winUICardBorder(pal)).
					Children(func() {
						qrCard := ui.Box(c).Size(248, 248).Padding(10).Radius(10).
							Background(ui.RGB(255, 255, 255)).Border(1, ui.RGBA(15, 23, 42, 0.10)).Center()
						qrCard.Children(func() {
							if w.bitmap != nil {
								ui.Image(c, w.bitmap).Size(228, 228).Fit(ui.Contain)
							}
						})
					})

				ui.Column(c).Grow(1).MinHeight(64).FillWidth().Padding(10, 12).Gap(6).Radius(10).
					Background(pal.CardBg).Border(1, winUICardBorder(pal)).
					Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							if w.isURL {
								pureui.PillBadge(c, i18n.S("网址链接", "URL"), pal.Accent, pal.AccentSoft)
							} else {
								pureui.PillBadge(c, i18n.S("原文预览", "Source"), pal.TextSecondary, pal.ControlBg)
							}
						})
						ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
							ui.Text(c, w.content).FontSize(12).LineHeight(1.48).TextColor(pal.Text)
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

		ui.Row(c).FillWidth().Shrink(0).Padding(4, 16, 14, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			if w.errMsg != "" {
				ui.Spacer(c)
				ui.PrimaryButton(c, i18n.S("关闭", "Close")).Height(30).FontSize(12).OnClick(w.closeWindow)
				return
			}
			copiedText := w.copiedKind == "text" && !w.copiedAt.IsZero() && time.Since(w.copiedAt) < 1500*time.Millisecond
			textIcon := pureui.IconCopy
			textLabel := i18n.S("复制原文", "Copy Text")
			if copiedText {
				textIcon = pureui.IconCheck
				textLabel = i18n.S("已复制", "Copied")
			}
			pureui.IconButton(c, textIcon, textLabel, textLabel, copiedText, false, pal).Size(30, 30).OnClick(w.copyText)
			pureui.IconButton(c, pureui.IconSave, i18n.S("保存 PNG…", "Save PNG…"), i18n.S("保存二维码为 PNG (Ctrl+S)", "Save QR code as PNG (Ctrl+S)"), false, false, pal).
				Size(30, 30).OnClick(w.savePNG)
			ui.Spacer(c)
			copiedImg := w.copiedKind == "image" && !w.copiedAt.IsZero() && time.Since(w.copiedAt) < 1500*time.Millisecond
			imgIcon := pureui.IconCopy
			imgLabel := i18n.S("复制图片", "Copy Image")
			if copiedImg {
				imgIcon = pureui.IconCheck
				imgLabel = i18n.S("已复制", "Copied")
			}
			copyImgBtn := ui.ButtonBase(c).Height(30).Padding(0, 14).Radius(8).Gap(5).Center().
				Label(imgLabel).
				Tooltip(i18n.S("复制二维码图片 (Ctrl+C)", "Copy QR image (Ctrl+C)"))
			if copyImgBtn.Pressed() {
				copyImgBtn.Background(pal.AccentPressed)
			} else if copyImgBtn.Hovered() {
				copyImgBtn.Gradient(pal.AccentHover, pal.Accent, 135)
			} else {
				copyImgBtn.Gradient(pal.Accent, pal.AccentEnd, 135)
			}
			copyImgBtn.Children(func() {
				ui.Icon(c, imgIcon).Size(13, 13).TextColor(pal.AccentText)
				ui.Text(c, imgLabel).FontSize(11.5).FontWeight(600).SingleLine().TextColor(pal.AccentText)
			})
			copyImgBtn.OnClick(w.copyImage)
		})
	})
}
