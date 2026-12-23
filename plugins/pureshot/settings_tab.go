package pureshot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/pureshot/ocr"
)

type settingsTabView struct {
	plugin *Plugin
	host   purekit.Host

	saved config.PureShotConfig
	draft config.PureShotConfig

	captureActionIdx int
	opacity          float64
	borderThickness  float64
	borderColor      string
	borderUIColor    ui.Color
	scrollMaxHeight  float64
	scrollNotches    float64
	scrollDelayMs    float64
	ocrEngineIdx     int
	ocrActionIdx     int
	ocrWinLangLabel  string
	ocrLangProbing   bool
	ocrLangs         []ocr.LanguageInfo
	ocrDownloading   bool
	ocrDlDownloaded  int64
	ocrDlTotal       int64
	ocrDlSource      string
	ocrDlStage       string
	ocrDlCancel      context.CancelFunc
	ocrMsg           string
	ocrMsgIsErr      bool
	status           string
}

func newSettingsTabView(p *Plugin, host purekit.Host) *settingsTabView {
	v := &settingsTabView{
		plugin: p,
		host:   host,
	}
	v.syncFrom(p.Config())
	return v
}

func (v *settingsTabView) headless() bool {
	return v.host == nil || v.host.Headless()
}

func (v *settingsTabView) syncFrom(cfg config.PureShotConfig) {
	cfg.Normalize()
	v.saved = cfg
	v.draft = cfg
	v.syncControls()
}

func (v *settingsTabView) syncControls() {
	v.captureActionIdx = captureActionIndex(v.draft.Capture.DefaultAction)
	v.opacity = v.draft.Pins.Opacity
	v.borderThickness = float64(v.draft.Pins.BorderThickness)
	v.borderUIColor = argbToUIColor(v.draft.Pins.BorderColor)
	v.borderColor = formatUIColorHex(v.borderUIColor)
	v.scrollMaxHeight = float64(v.draft.Scroll.MaxHeightPx)
	v.scrollNotches = float64(v.draft.Scroll.StepNotches)
	v.scrollDelayMs = float64(v.draft.Scroll.StepDelayMs)
	v.ocrEngineIdx = ocrEngineIndex(v.draft.OCR.Engine)
	v.ocrActionIdx = ocrActionIndex(v.draft.OCR.AfterRecognize)
	v.ocrWinLangLabel = v.ocrLangOptionLabel(v.draft.OCR.WindowsLanguage)
}

func (v *settingsTabView) candidate() config.PureShotConfig {
	cand := v.draft
	cand.Capture.DefaultAction = captureActionFromIndex(v.captureActionIdx)
	cand.Pins.Opacity = v.opacity
	cand.Pins.BorderThickness = int(v.borderThickness)
	if col, err := parseHexColor(v.borderColor); err == nil {
		cand.Pins.BorderColor = col
	}
	cand.Scroll.MaxHeightPx = int(v.scrollMaxHeight)
	cand.Scroll.StepNotches = int(v.scrollNotches)
	cand.Scroll.StepDelayMs = int(v.scrollDelayMs)
	cand.OCR.Engine = ocrEngineFromIndex(v.ocrEngineIdx)
	cand.OCR.AfterRecognize = ocrActionFromIndex(v.ocrActionIdx)
	cand.Normalize()
	return cand
}

func (v *settingsTabView) Dirty() bool {
	return v.candidate() != v.saved
}

func (v *settingsTabView) Validate() error { return nil }

func (v *settingsTabView) Save() error {
	cand := v.candidate()
	if err := v.plugin.ApplyConfig(cand); err != nil {
		return err
	}
	v.syncFrom(v.plugin.Config())
	return nil
}

func (v *settingsTabView) ResetDefaults() {
	v.draft = config.DefaultPureShotConfig()
	v.syncControls()
}

func (v *settingsTabView) Render(c *ui.Context, pal pureui.Palette) {
	pureui.SettingCard(c, i18n.S("默认操作与文件保存", "Default Action & File Saving"), "", pal, func() {
		pureui.SettingBlock(c, i18n.S("双击 / Enter 默认操作", "Default Finish Action (Double-Click / Enter)"), "", pal, func() {
			seg := ui.Segmented(c, &v.captureActionIdx, i18n.S("复制到剪贴板", "Copy"), i18n.S("保存到文件", "Save"), i18n.S("复制并保存", "Copy & Save"), i18n.S("贴到桌面", "Pin")).Label(i18n.S("截图默认完成操作", "Default capture action"))
			seg.Border(0, ui.Transparent)
			if seg.Changed() {
				v.draft.Capture.DefaultAction = captureActionFromIndex(v.captureActionIdx)
			}
		})
		ui.Divider(c)
		ui.Column(c).Gap(6).Children(func() {
			ui.Text(c, i18n.S("保存目录", "Save Folder")).FontSize(13).FontWeight(500).TextColor(pal.Text)
			ui.Row(c).Gap(8).Children(func() {
				ui.TextInput(c, &v.draft.Capture.SaveFolder).Grow(1).MinWidth(0).Label(i18n.S("保存目录", "Save Folder")).Border(0, ui.Transparent).FocusRing(false)
				pureui.IconButton(c, pureui.IconFolder, i18n.S("浏览…", "Browse…"), i18n.S("选择截图保存目录", "Select screenshot save folder"), false, false, pal).Shrink(0).OnClick(func() {
					if v.headless() {
						return
					}
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Title:       i18n.S("选择截图保存目录", "Select Screenshot Save Folder"),
							Directory:   true,
							DefaultPath: v.draft.Capture.SaveFolder,
						})
						mygo.RunOnMain(func() {
							if err != nil {
								v.status = i18n.S("选择目录失败: ", "Failed to select folder: ") + err.Error()
							} else if len(paths) > 0 {
								v.draft.Capture.SaveFolder = paths[0]
								v.status = i18n.S("已选择目录", "Folder selected")
							}
						})
					}()
				})
				if !v.headless() {
					pureui.IconButton(c, pureui.IconExternalLink, i18n.S("打开目录", "Open Folder"), i18n.S("打开截图保存目录", "Open screenshot save folder"), false, false, pal).Shrink(0).OnClick(func() {
						folder := strings.TrimSpace(v.draft.Capture.SaveFolder)
						if folder == "" {
							folder = config.DefaultSaveFolder()
						}
						_ = mygo.Shell.OpenPath(folder)
					})
				}
			})
		})

		ui.Divider(c)

		ui.Column(c).Gap(6).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, i18n.S("文件名模板", "Filename Template")).FontSize(13).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
					pureui.InfoTip(c, i18n.S("支持占位符：%yyyyMMdd、%HHmmss、%yyyy、%MM、%dd、%HH、%mm、%ss、%counter", "Tokens: %yyyyMMdd, %HHmmss, %yyyy, %MM, %dd, %HH, %mm, %ss, %counter"), pal)
				})
				pureui.PillBadge(c, i18n.S("预览: ", "Preview: ")+previewFileName(v.draft.Capture.FileNamePattern), pal.Accent, pal.AccentSoft)
			})
			ui.TextInput(c, &v.draft.Capture.FileNamePattern).Label(i18n.S("文件名模板", "Filename Template")).Border(0, ui.Transparent).FocusRing(false)
		})
	})

	pureui.SettingCardTip(c, i18n.S("行为与框选辅助", "Behavior & Selection Helpers"), i18n.S("区域截图在光标所在显示器铺开冻结帧；整屏截图直接复制并记录", "Region capture freezes the monitor under cursor; full-screen capture copies immediately"), pal, func() {
		pureui.SettingRow(c, i18n.S("截图后复制到剪贴板", "Copy to Clipboard After Capture"), "", pal, func() {
			ui.Switch(c, &v.draft.Capture.CopyToClipboard).Label(i18n.S("开关：截图后复制到剪贴板", "Toggle: Copy to clipboard"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("截图后自动保存到目录", "Auto-Save to Folder"), "", pal, func() {
			ui.Switch(c, &v.draft.Capture.AutoSave).Label(i18n.S("开关：截图后自动保存到目录", "Toggle: Auto-save capture"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("整屏截图包含鼠标指针", "Include Cursor in Fullscreen Shot"), "", pal, func() {
			ui.Switch(c, &v.draft.Capture.IncludeCursor).Label(i18n.S("开关：整屏截图包含鼠标指针", "Toggle: Include cursor"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("框选时吸附窗口边缘", "Snap Selection to Window Edges"), i18n.S("拖拽框选自动对齐桌面可见窗口边界，单击可快速捕获窗口", "Align drag handles to visible window edges; click to select window"), pal, func() {
			ui.Switch(c, &v.draft.Capture.SnapToWindows).Label(i18n.S("开关：框选时吸附窗口边缘", "Toggle: Snap to windows"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("显示放大镜与取色", "Show Magnifier & Color Picker"), i18n.S("光标旁展示像素放大镜、RGB/HEX 色值，按 C 复制色值", "Show pixel loupe with RGB/HEX near cursor; press C to copy color"), pal, func() {
			ui.Switch(c, &v.draft.Capture.ShowMagnifier).Label(i18n.S("开关：显示放大镜与取色", "Toggle: Show magnifier"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("显示选区尺寸", "Show Selection Dimensions"), "", pal, func() {
			ui.Switch(c, &v.draft.Capture.ShowRuler).Label(i18n.S("开关：显示选区尺寸", "Toggle: Show dimensions"))
		})
	})

	pureui.SettingCardTip(c, i18n.S("滚动长截图", "Scrolling Screenshot"), i18n.S("框选可滚动区域后点击工具栏「长截图」即可自动向下滚动并拼接长图", "Select any scrollable region and click Scroll to stitch a tall capture"), pal, func() {
		pureui.SettingRow(c, i18n.S("自动发送鼠标滚轮", "Auto-Scroll with Mouse Wheel"), "", pal, func() {
			ui.Switch(c, &v.draft.Scroll.AutoScroll).Label(i18n.S("开关：自动发送鼠标滚轮", "Toggle: Auto-scroll"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("每次滚动格数", "Wheel Notches per Step"), i18n.S("数值越小重叠越充足、拼接越稳（建议 3~5 格）", "Smaller steps leave more overlap for reliable stitching (recommended 3-5)"), pal, func() {
			if ui.NumberInput(c, &v.scrollNotches, 1, 12, 1).Label(i18n.S("数值：每次滚动格数", "Number: Wheel notches")).Changed() {
				v.draft.Scroll.StepNotches = int(v.scrollNotches)
			}
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("滚动等待间隔 (ms)", "Step Interval (ms)"), i18n.S("等待页面平滑滚动落稳后再抓帧", "Wait time after each wheel step before capturing next frame"), pal, func() {
			if ui.NumberInput(c, &v.scrollDelayMs, 120, 1500, 20).Label(i18n.S("数值：滚动等待间隔", "Number: Step delay ms")).Changed() {
				v.draft.Scroll.StepDelayMs = int(v.scrollDelayMs)
			}
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("最大拼接高度 (px)", "Maximum Height (px)"), i18n.S("单张长截图最大物理像素高度限制", "Safety cap on final stitched image height in pixels"), pal, func() {
			if ui.NumberInput(c, &v.scrollMaxHeight, 2000, 40000, 1000).Label(i18n.S("数值：最大拼接高度", "Number: Max height px")).Changed() {
				v.draft.Scroll.MaxHeightPx = int(v.scrollMaxHeight)
			}
		})
	})

	v.renderOCRCard(c, pal)

	pureui.SettingCardTip(c, i18n.S("悬浮贴图设置", "Floating Pin Settings"), i18n.S("支持滚轮缩放及 Alt+滚轮微调单个贴图透明度", "Scroll to zoom pins; Alt+Scroll to adjust opacity"), pal, func() {
		pureui.SettingRow(c, i18n.S("新贴图默认置顶", "Always on Top by Default"), "", pal, func() {
			ui.Switch(c, &v.draft.Pins.AlwaysOnTop).Label(i18n.S("开关：新贴图默认置顶", "Toggle: Pins always on top"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("默认不透明度", "Default Opacity"), "", pal, func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Slider(c, &v.opacity, 0.2, 1).Width(150).Label(i18n.S("滑块：默认不透明度", "Slider: Default opacity")).Changed() {
					v.draft.Pins.Opacity = v.opacity
				}
				pureui.PillBadge(c, fmt.Sprintf("%.0f%%", v.opacity*100), pal.Accent, pal.AccentSoft)
			})
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("边框宽度", "Border Width"), i18n.S("贴图窗口外框线像素宽度（0 表示无边框）", "Outer border thickness in pixels (0 for borderless)"), pal, func() {
			if ui.NumberInput(c, &v.borderThickness, 0, 10, 1).Label(i18n.S("数值：边框宽度", "Number: Border width")).Changed() {
				v.draft.Pins.BorderThickness = int(v.borderThickness)
			}
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("边框颜色", "Border Color"), "", pal, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				well := ui.ColorWell(c, &v.borderUIColor).Label(i18n.S("边框颜色选择器", "Border color picker"))
				if well.Changed() {
					v.borderColor = formatUIColorHex(v.borderUIColor)
					v.draft.Pins.BorderColor = uiColorToARGB(v.borderUIColor)
				}
				hexIn := ui.TextInput(c, &v.borderColor).Width(104).Placeholder("#3B7BFF").Label(i18n.S("边框颜色十六进制", "Border color hex"))
				hexIn.Border(0, ui.Transparent).FocusRing(false)
				if hexIn.Changed() {
					if col, err := parseHexColor(v.borderColor); err == nil {
						v.draft.Pins.BorderColor = col
						v.borderUIColor = argbToUIColor(col)
					}
				}
			})
		})
	})

	pureui.SettingCard(c, i18n.S("实时效果预览", "Live Pin Preview"), "", pal, func() {
		ui.Box(c).Height(112).FillWidth().Radius(10).Clip().Draw(func(p *ui.Painter, r ui.Rect) {
			tile := float32(14)
			if !p.Accelerated() {
				tile = 28
			}
			c1 := ui.RGB(28, 32, 42)
			c2 := ui.RGB(38, 43, 56)
			if !pal.Dark {
				c1 = ui.RGB(236, 240, 247)
				c2 = ui.RGB(223, 229, 239)
			}
			p.Fill(r, c1, 0)
			for row := 0; float32(row)*tile < r.H; row++ {
				for col := 0; float32(col)*tile < r.W; col++ {
					if (row+col)%2 == 1 {
						x := r.X + float32(col)*tile
						y := r.Y + float32(row)*tile
						p.Fill(ui.Rect{X: x, Y: y, W: minf(tile, r.X+r.W-x), H: minf(tile, r.Y+r.H-y)}, c2, 0)
					}
				}
			}

			pw := minf(220, r.W-48)
			ph := float32(74)
			px := r.X + (r.W-pw)/2
			py := r.Y + (r.H-ph)/2
			card := ui.Rect{X: px, Y: py, W: pw, H: ph}
			alpha := float32(v.opacity)
			if p.Accelerated() {
				p.Shadow(card, 8, 0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.28*alpha))
			}
			p.FillGradient(card, ui.LinearGradient{
				From:  ui.RGBA(42, 65, 118, alpha),
				To:    ui.RGBA(24, 34, 62, alpha),
				Angle: 135,
			}, 8)
			p.Fill(ui.Rect{X: px + 14, Y: py + 16, W: 76, H: 8}, ui.RGBA(255, 255, 255, 0.85*alpha), 4)
			p.Fill(ui.Rect{X: px + 14, Y: py + 32, W: pw - 28, H: 6}, ui.RGBA(255, 255, 255, 0.35*alpha), 3)
			p.Fill(ui.Rect{X: px + 14, Y: py + 44, W: pw - 64, H: 6}, ui.RGBA(255, 255, 255, 0.25*alpha), 3)

			if v.borderThickness > 0 {
				bc := v.borderUIColor.Alpha(alpha)
				p.Stroke(card, bc, 8, float32(v.borderThickness))
			}
		})
		if v.status != "" {
			ui.Text(c, v.status).FontSize(11.5).TextColor(pal.TextMuted)
		}
	})
}

func (v *settingsTabView) renderOCRCard(c *ui.Context, pal pureui.Palette) {
	svc := v.plugin.OCRService()
	if svc != nil && !v.headless() {
		langs, checked, probing := svc.CachedWindowsLanguages()
		v.ocrLangs = langs
		v.ocrLangProbing = probing
		if !checked && !probing {
			v.ocrLangProbing = true
			svc.ProbeWindowsLanguagesAsync(func(found []ocr.LanguageInfo) {
				mygo.RunOnMain(func() {
					v.ocrLangs = found
					v.ocrLangProbing = false
					c.Invalidate()
				})
			})
		}
	}

	pureui.SettingCardTip(c,
		i18n.S("文字识别 (OCR)", "Text Recognition (OCR)"),
		i18n.S("默认零体积调用 Windows 原生离线识别；可按需下载 PP-OCRv5 增强引擎提升中英混排与代码识别精度", "Uses built-in offline Windows OCR by default with zero bloat; optionally download PP-OCRv5 for higher accuracy"),
		pal, func() {
			pureui.SettingBlockTip(c,
				i18n.S("识别引擎", "OCR Engine"),
				i18n.S("「自动」会在已下载 PP-OCRv5 时优先使用增强引擎，否则零等待使用 Windows 原生识别", "Auto prefers PP-OCRv5 when downloaded and otherwise uses Windows native OCR"),
				pal, func() {
					seg := ui.Segmented(c, &v.ocrEngineIdx,
						i18n.S("自动", "Auto"),
						i18n.S("Windows 原生", "Windows"),
						"PP-OCRv5").Label(i18n.S("OCR 识别引擎", "OCR engine"))
					seg.Border(0, ui.Transparent)
					if seg.Changed() {
						v.draft.OCR.Engine = ocrEngineFromIndex(v.ocrEngineIdx)
					}
				})

			ui.Divider(c)
			pureui.SettingBlock(c, i18n.S("识别完成后操作", "After Recognition"), "", pal, func() {
				seg := ui.Segmented(c, &v.ocrActionIdx,
					i18n.S("打开结果窗口", "Result Window"),
					i18n.S("直接复制文本", "Copy Directly")).Label(i18n.S("识别完成后操作", "After OCR action"))
				seg.Border(0, ui.Transparent)
				if seg.Changed() {
					v.draft.OCR.AfterRecognize = ocrActionFromIndex(v.ocrActionIdx)
				}
			})

			ui.Divider(c)
			pureui.SettingRowTip(c,
				i18n.S("默认合并视觉断行", "Merge Visual Line Breaks"),
				i18n.S("将同一段落内的自动换行拼接为连续句子", "Merge soft-wrapped lines inside the same paragraph"),
				pal, func() {
					ui.Switch(c, &v.draft.OCR.MergeLines).Label(i18n.S("开关：合并视觉断行", "Toggle: Merge OCR lines"))
				})

			ui.Divider(c)
			v.ocrWinLangLabel = v.ocrLangOptionLabel(v.draft.OCR.WindowsLanguage)
			opts, tagByLabel := v.ocrLangOptions()
			pureui.SettingRowTip(c,
				i18n.S("Windows OCR 语言", "Windows OCR Language"),
				i18n.S("仅作用于 Windows 原生引擎；若系统未安装中文语言包，可下载 PP-OCRv5 增强引擎", "Applies to Windows native OCR; download PP-OCRv5 if a Windows language pack is missing"),
				pal, func() {
					sel := ui.Select(c, &v.ocrWinLangLabel, opts).Width(200).Label(i18n.S("Windows OCR 语言", "Windows OCR language"))
					if sel.Changed() {
						if tag, ok := tagByLabel[v.ocrWinLangLabel]; ok {
							v.draft.OCR.WindowsLanguage = tag
						}
					}
				})

			ui.Divider(c)
			installed := svc != nil && svc.EnhancedAvailable()
			var engineDesc string
			if installed {
				st := svc.Snapshot()
				engineDesc = i18n.F("%s · 本地离线就绪 (%.1f MB)", "%s · Ready offline (%.1f MB)",
					st.EnhancedModel, float64(st.EnhancedDiskBytes)/(1024*1024))
			} else if v.ocrDownloading {
				engineDesc = formatOCRDownloadProgress(v.ocrDlStage, v.ocrDlSource, v.ocrDlDownloaded, v.ocrDlTotal)
			} else {
				engineDesc = i18n.S("未安装（可选下载约 13 MB，仅在需要更高精度时获取）",
					"Not installed (optional ~13 MB download for higher CJK & code accuracy)")
			}

			pureui.SettingRowTip(c,
				i18n.S("PP-OCRv5 增强引擎", "PP-OCRv5 Enhanced Engine"),
				engineDesc, pal, func() {
					switch {
					case installed:
						pureui.PillBadge(c, i18n.S("已就绪", "Ready"), pal.Success, pal.SuccessSoft)
						if svc.Manager() != nil && svc.Manager().IsInstalled() {
							pureui.IconButton(c, pureui.IconTrash, i18n.S("卸载", "Remove"), i18n.S("卸载增强引擎", "Remove enhanced engine"), false, true, pal).OnClick(v.uninstallOCREngine)
						} else {
							pureui.PillBadge(c, i18n.S("已内置", "Bundled"), pal.Accent, pal.AccentSoft)
						}
					case v.ocrDownloading:
						pureui.PillBadge(c, i18n.S("下载中", "Downloading"), pal.Accent, pal.AccentSoft)
						pureui.IconButton(c, pureui.IconClose, i18n.S("取消", "Cancel"), i18n.S("取消下载", "Cancel download"), false, true, pal).OnClick(v.cancelOCRDownload)
					default:
						pureui.IconButton(c, pureui.IconDownload, i18n.S("下载增强引擎", "Download Engine"), i18n.S("下载 PP-OCRv5 增强引擎 (~13 MB)", "Download PP-OCRv5 enhanced engine (~13 MB)"), false, false, pal).OnClick(v.downloadOCREngine)
						pureui.IconButton(c, pureui.IconUpload, i18n.S("导入本地包", "Import .7z"), i18n.S("导入本地 .7z 引擎包", "Import local .7z engine package"), false, false, pal).OnClick(v.importOCREngineLocal)
					}
				})

			if v.ocrMsg != "" {
				msgCol := pal.TextMuted
				if v.ocrMsgIsErr {
					msgCol = pal.Danger
				}
				ui.Text(c, v.ocrMsg).FontSize(11).LineHeight(1.4).TextColor(msgCol)
			}
		})
}

func (v *settingsTabView) invalidateSettings() {
	if inv, ok := v.host.(purekit.SettingsInvalidator); ok && v.host != nil && !v.headless() {
		inv.InvalidateSettings()
	}
}

func (v *settingsTabView) downloadOCREngine() {
	svc := v.plugin.OCRService()
	if v.headless() || v.host == nil || svc == nil || svc.Manager() == nil || v.ocrDownloading {
		return
	}
	v.ocrDownloading = true
	v.ocrDlDownloaded = 0
	v.ocrDlTotal = 0
	v.ocrDlSource = ""
	v.ocrDlStage = ""
	v.ocrMsgIsErr = false
	v.ocrMsg = i18n.S("正在通过镜像加速源下载 pureocr-engine…", "Downloading pureocr-engine via mirror…")
	source := "auto"
	if s := strings.TrimSpace(v.host.HostConfig().Update.DownloadSource); s != "" {
		source = s
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	v.ocrDlCancel = cancel

	go func() {
		var lastTick time.Time
		var lastStage, lastSource string
		err := svc.Manager().DownloadWithProgress(ctx, source, "", func(pr ocr.DownloadProgress) {
			now := time.Now()
			changedStage := pr.Stage != lastStage || pr.SourceLabel != lastSource
			if !changedStage && pr.Total > 0 && pr.Downloaded < pr.Total && now.Sub(lastTick) < 150*time.Millisecond {
				return
			}
			lastTick = now
			lastStage = pr.Stage
			lastSource = pr.SourceLabel
			mygo.RunOnMain(func() {
				v.ocrDlDownloaded = pr.Downloaded
				v.ocrDlTotal = pr.Total
				v.ocrDlSource = pr.SourceLabel
				v.ocrDlStage = pr.Stage
				if v.ocrDownloading {
					v.ocrMsg = formatOCRDownloadProgress(v.ocrDlStage, v.ocrDlSource, v.ocrDlDownloaded, v.ocrDlTotal)
				}
				v.invalidateSettings()
			})
		})
		mygo.RunOnMain(func() {
			cancel()
			v.ocrDlCancel = nil
			v.ocrDownloading = false
			if err != nil {
				v.ocrMsgIsErr = !errors.Is(err, context.Canceled)
				v.ocrMsg = formatOCRDownloadError(err)
				v.invalidateSettings()
				return
			}
			v.ocrMsgIsErr = false
			v.ocrMsg = i18n.S("PP-OCRv5 增强引擎已安装就绪", "PP-OCRv5 enhanced engine downloaded and ready")
			v.invalidateSettings()
		})
	}()
}

func (v *settingsTabView) importOCREngineLocal() {
	svc := v.plugin.OCRService()
	if v.headless() || v.host == nil || svc == nil || svc.Manager() == nil || v.ocrDownloading {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title: i18n.S("选择本地 PP-OCRv5 引擎包 (.7z)", "Select Local PP-OCRv5 Engine Bundle (.7z)"),
			Filters: []mygo.FileFilter{
				{Name: i18n.S("PP-OCRv5 组件包 (*.7z)", "PP-OCRv5 Bundle (*.7z)"), Extensions: []string{"7z"}},
				{Name: i18n.S("所有文件", "All Files"), Extensions: []string{"*"}},
			},
		})
		if err != nil {
			mygo.RunOnMain(func() {
				v.ocrMsgIsErr = true
				v.ocrMsg = i18n.S("选择文件失败：", "Failed to open file: ") + err.Error()
				v.invalidateSettings()
			})
			return
		}
		if len(paths) == 0 {
			return
		}
		impErr := svc.Manager().ImportLocal(paths[0])
		mygo.RunOnMain(func() {
			if impErr != nil {
				v.ocrMsgIsErr = true
				v.ocrMsg = i18n.S("导入失败：", "Import failed: ") + impErr.Error()
			} else {
				v.ocrMsgIsErr = false
				v.ocrMsg = i18n.S("PP-OCRv5 增强引擎已安装就绪", "PP-OCRv5 enhanced engine imported and ready")
			}
			v.invalidateSettings()
		})
	}()
}

func (v *settingsTabView) cancelOCRDownload() {
	if v.ocrDlCancel != nil {
		v.ocrDlCancel()
		v.ocrDlCancel = nil
	}
}

func (v *settingsTabView) uninstallOCREngine() {
	svc := v.plugin.OCRService()
	if svc == nil || svc.Manager() == nil {
		return
	}
	if err := svc.Manager().Uninstall(); err != nil {
		v.ocrMsgIsErr = true
		v.ocrMsg = i18n.S("卸载失败: ", "Remove failed: ") + err.Error()
		v.invalidateSettings()
		return
	}
	v.ocrMsgIsErr = false
	v.ocrMsg = i18n.S("已移除 PP-OCRv5 增强引擎", "PP-OCRv5 enhanced engine removed")
	v.invalidateSettings()
}

func (v *settingsTabView) ocrLangOptionLabel(tag string) string {
	t := strings.TrimSpace(tag)
	if t == "" {
		return i18n.S("自动 (系统语言)", "Auto (System Profile)")
	}
	if i18n.IsZH() {
		for _, l := range v.ocrLangs {
			if strings.EqualFold(l.Tag, t) && l.DisplayName != "" {
				return fmt.Sprintf("%s · %s", l.Tag, l.DisplayName)
			}
		}
	}
	return t
}

func (v *settingsTabView) ocrLangOptions() ([]string, map[string]string) {
	autoLabel := v.ocrLangOptionLabel("")
	opts := []string{autoLabel}
	mapping := map[string]string{autoLabel: ""}
	seen := map[string]bool{"": true}

	if cur := strings.TrimSpace(v.draft.OCR.WindowsLanguage); cur != "" {
		lbl := v.ocrLangOptionLabel(cur)
		opts = append(opts, lbl)
		mapping[lbl] = cur
		seen[strings.ToLower(cur)] = true
	}
	for _, l := range v.ocrLangs {
		low := strings.ToLower(strings.TrimSpace(l.Tag))
		if low == "" || seen[low] {
			continue
		}
		seen[low] = true
		lbl := v.ocrLangOptionLabel(l.Tag)
		opts = append(opts, lbl)
		mapping[lbl] = l.Tag
	}
	return opts, mapping
}

func ocrEngineIndex(engine string) int {
	switch engine {
	case config.OCREngineWindows:
		return 1
	case config.OCREngineEnhanced:
		return 2
	default:
		return 0
	}
}

func ocrEngineFromIndex(idx int) string {
	switch idx {
	case 1:
		return config.OCREngineWindows
	case 2:
		return config.OCREngineEnhanced
	default:
		return config.OCREngineAuto
	}
}

func ocrActionIndex(action string) int {
	if action == config.OCRActionCopy {
		return 1
	}
	return 0
}

func ocrActionFromIndex(idx int) string {
	if idx == 1 {
		return config.OCRActionCopy
	}
	return config.OCRActionWindow
}

func captureActionIndex(action string) int {
	switch action {
	case config.CaptureActionSave:
		return 1
	case config.CaptureActionCopyAndSave:
		return 2
	case config.CaptureActionPin:
		return 3
	default:
		return 0
	}
}

func captureActionFromIndex(idx int) string {
	switch idx {
	case 1:
		return config.CaptureActionSave
	case 2:
		return config.CaptureActionCopyAndSave
	case 3:
		return config.CaptureActionPin
	default:
		return config.CaptureActionCopy
	}
}

func parseHexColor(s string) (core.ARGB, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "#")
	if len(s) == 6 {
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return 0, err
		}
		return core.ARGB(0xFF000000 | uint32(v)), nil
	}
	if len(s) == 8 {
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return 0, err
		}
		return core.ARGB(uint32(v)), nil
	}
	return 0, fmt.Errorf("%s", i18n.S("需要 #RRGGBB 或 #AARRGGBB", "Expected #RRGGBB or #AARRGGBB"))
}

func argbToUIColor(c core.ARGB) ui.Color {
	return ui.Color{R: c.R(), G: c.G(), B: c.B(), A: c.A()}
}

func uiColorToARGB(c ui.Color) core.ARGB {
	return core.ARGB(uint32(c.A)<<24 | uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B))
}

func formatUIColorHex(c ui.Color) string {
	if c.A == 255 {
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02X%02X%02X%02X", c.R, c.G, c.B, c.A)
}

// previewFileName expands pattern without mutating core's global file counter.
func previewFileName(pattern string) string {
	if strings.TrimSpace(pattern) == "" {
		pattern = core.DefaultCaptureFileName
	}
	now := time.Now()
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		if pattern[i] != '%' || i+1 >= len(pattern) {
			b.WriteByte(pattern[i])
			continue
		}
		rest := pattern[i+1:]
		known := []string{"yyyyMMdd", "HHmmss", "counter", "yyyy", "MM", "dd", "HH", "mm", "ss"}
		matched := false
		for _, tok := range known {
			if strings.HasPrefix(rest, tok) {
				switch tok {
				case "yyyyMMdd":
					b.WriteString(now.Format("20060102"))
				case "HHmmss":
					b.WriteString(now.Format("150405"))
				case "counter":
					b.WriteByte('1')
				case "yyyy":
					fmt.Fprintf(&b, "%d", now.Year())
				case "MM":
					b.WriteString(now.Format("01"))
				case "dd":
					b.WriteString(now.Format("02"))
				case "HH":
					b.WriteString(now.Format("15"))
				case "mm":
					b.WriteString(now.Format("04"))
				case "ss":
					b.WriteString(now.Format("05"))
				}
				i += len(tok)
				matched = true
				break
			}
		}
		if !matched {
			b.WriteByte('%')
		}
	}
	out := b.String()
	for _, ch := range `<>:"/\|?*` {
		out = strings.ReplaceAll(out, string(ch), "_")
	}
	if !strings.HasSuffix(strings.ToLower(out), ".png") {
		out += ".png"
	}
	return out
}
