package pureedit

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/richtext"

	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

func (ew *editorWindow) renderTabContent(c *ui.Context, pal pureui.Palette, t *ui.Theme, active *editorTab) {
	codeTheme := buildEditorTheme(pal, t)
	fontSize := max(10, min(28, ew.cfg.FontSize+ew.fontDelta))
	active.edState.Theme = codeTheme
	active.edState.Font = ui.Font{Family: ew.cfg.FontFamily, Size: fontSize}
	active.edState.ReadOnly = active.readOnly
	active.syncGutterMarks(pal.Accent)

	if !active.isMarkdown() || active.mdMode == MDModeSource {
		editor.View(c, &active.edState).Fill()
		return
	}

	active.mdOpts.Theme = buildMarkdownTheme(pal, t, codeTheme, fontSize+0.5)
	switch active.mdMode {
	case MDModePreview:
		ui.Scroll(c).Fill().Children(func() {
			ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(24, 32).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(820).Children(func() {
					markdown.View(c, active.buf.String(), &active.mdOpts)
				})
			})
		})
	case MDModeSplit:
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
				editor.View(c, &active.edState).Fill()
			})
			ui.Box(c).Width(1).FillHeight().Background(pal.Border).Shrink(0)
			// Sync proportional scroll from editor to preview.
			if sy := active.edState.ScrollY(); sy != active.lastEdScrollY {
				active.lastEdScrollY = sy
				total := active.edState.LineTop(max(0, active.buf.LineCount()))
				if total > 0 && active.mdScroll.MaxY > 0 {
					active.mdScroll.Y = float32(sy/total) * active.mdScroll.MaxY
				}
			}
			ui.Scroll(c).TrackScroll(&active.mdScroll).Grow(1).MinWidth(0).FillHeight().Children(func() {
				ui.Column(c).FillWidth().Padding(20, 26).Children(func() {
					markdown.View(c, active.buf.String(), &active.mdOpts)
				})
			})
		})
	case MDModeFocus:
		ew.renderFocusMode(c, pal, t, active, fontSize)
	}
}

func (ew *editorWindow) renderFocusMode(c *ui.Context, pal pureui.Palette, t *ui.Theme, active *editorTab, fontSize float32) {
	if active.rtDoc == nil {
		ew.enterFocusMode(active)
	}
	f := active.rtDoc.Formatting()
	ui.Column(c).Fill().Children(func() {
		// Minimal Typora-style formatting toolbar (icon-first, zero clutter).
		ui.Row(c).FillWidth().Height(34).Shrink(0).Padding(0, 16).Gap(3).AlignItems(ui.Center).
			Justify(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.Border).Children(func() {
			fmtBtn := func(icon *ui.SVG, tip string, on bool, fn func()) {
				if pureui.IconButton(c, icon, tip, tip, on, false, pal).Size(26, 24).Radius(5).Clicked() {
					fn()
					ew.scheduleSessionSave()
				}
			}
			fmtBtn(pureui.IconBold, i18n.S("粗体 (Ctrl+B)", "Bold (Ctrl+B)"), f.Bold == richtext.FormatOn, active.rtDoc.ToggleBold)
			fmtBtn(pureui.IconItalic, i18n.S("斜体 (Ctrl+I)", "Italic (Ctrl+I)"), f.Italic == richtext.FormatOn, active.rtDoc.ToggleItalic)
			fmtBtn(pureui.IconStrikethrough, i18n.S("删除线", "Strikethrough"), f.Strikethrough == richtext.FormatOn, active.rtDoc.ToggleStrikethrough)
			fmtBtn(pureui.IconCode, i18n.S("行内代码", "Inline Code"), f.Code == richtext.FormatOn, active.rtDoc.ToggleCode)
			ui.Box(c).Width(1).Height(16).Background(pal.Border).Margin(0, 4)
			for _, lvl := range []int{1, 2, 3} {
				level := lvl
				label := fmt.Sprintf("H%d", level)
				b := ui.ButtonBase(c).Height(24).Padding(0, 6).Radius(5).Center().Label(label).
					Tooltip(i18n.F("标题 %d", "Heading %d", level)).FocusRing(false)
				if f.Paragraph.Heading == level {
					b.Background(pal.AccentSoft)
				} else if b.Hovered() {
					b.Background(pal.CardHover)
				}
				b.Children(func() {
					fg := pal.TextSecondary
					if f.Paragraph.Heading == level {
						fg = pal.Accent
					}
					ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg)
				})
				if b.Clicked() {
					if f.Paragraph.Heading == level {
						active.rtDoc.SetHeading(0)
					} else {
						active.rtDoc.SetHeading(level)
					}
					ew.scheduleSessionSave()
				}
			}
			ui.Box(c).Width(1).Height(16).Background(pal.Border).Margin(0, 4)
			fmtBtn(pureui.IconList, i18n.S("无序列表", "Bullet List"), f.Paragraph.List == richtext.Bullets, func() { active.rtDoc.ToggleList(richtext.Bullets) })
			fmtBtn(pureui.IconCheckSquare, i18n.S("任务列表", "Task List"), f.Paragraph.List == richtext.Tasks, func() { active.rtDoc.ToggleList(richtext.Tasks) })
			fmtBtn(pureui.IconQuote, i18n.S("引用", "Blockquote"), f.Paragraph.Quote, active.rtDoc.ToggleQuote)
			fmtBtn(pureui.IconFileCode, i18n.S("代码块", "Code Block"), f.Paragraph.CodeBlock, active.rtDoc.ToggleCodeBlock)
		})

		// Distraction-free centered canvas using mygo's native Rope richtext engine.
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Center).Padding(20, 32).Children(func() {
			ui.Column(c).FillHeight().FillWidth().MaxWidth(780).Children(func() {
				el := richtext.EditorBase(c, active.rtDoc, richtext.EditorOptions{
					Label:       i18n.S("Markdown 专注写作", "Markdown Focus Editor"),
					Placeholder: i18n.S("直接输入 # 标题、- 列表、**粗体** 或 `代码` 实时渲染…", "Type # Heading, - List, **bold** or `code` to render live…"),
					Font:        ui.Font{Size: fontSize + 1},
					ReadOnly:    active.readOnly,
					Theme:       buildRichTextTheme(pal, t),
				}).Fill()
				if el.Changed() {
					ew.scheduleSessionSave()
				}
			})
		})
	})
}

func (ew *editorWindow) openDiff(target string) {
	active := ew.activeTab()
	if active == nil {
		return
	}
	ew.syncFocusDraftIfNeeded(active)
	var oldText string
	var label string
	switch {
	case target == "clipboard":
		oldText = ew.readClipboard()
		label = i18n.S("剪贴板", "Clipboard")
	case strings.HasPrefix(target, "tab:"):
		id := strings.TrimPrefix(target, "tab:")
		found := false
		for _, tb := range ew.tabs {
			if tb.id == id {
				oldText = tb.buf.String()
				label = tb.displayTitle()
				found = true
				break
			}
		}
		if !found {
			return
		}
	default:
		if active.path != "" {
			if raw, err := os.ReadFile(active.path); err == nil {
				if decoded, _, _, derr := DetectAndDecode(raw); derr == nil {
					oldText = decoded
				}
			}
			label = i18n.S("磁盘已保存版本", "Disk Saved")
		} else {
			oldText = ew.readClipboard()
			label = i18n.S("剪贴板", "Clipboard")
		}
	}
	oldBuf := editor.NewBuffer(oldText)
	if active.lang != nil {
		oldBuf.SetLanguage(active.lang)
	}
	ew.diffState.Old = oldBuf
	ew.diffState.New = active.buf
	ew.diffState.Editable = !active.readOnly
	ew.diffState.HunkActions = !active.readOnly
	ew.diffLabel = label
	ew.diffTarget = target
	ew.diffOpen = true
	ew.openPopover = popNone
	ew.invalidate()
}

func (ew *editorWindow) renderDiffView(c *ui.Context, pal pureui.Palette, t *ui.Theme, active *editorTab) {
	ew.diffState.Theme = buildEditorTheme(pal, t)
	ew.diffState.Font = ui.Font{Family: ew.cfg.FontFamily, Size: max(10, min(28, ew.cfg.FontSize+ew.fontDelta))}
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).FillWidth().Height(32).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
			Background(pal.CardBg).BorderWidth(0, 0, 1, 0).BorderColor(pal.Border).Children(func() {
			ui.Icon(c, pureui.IconGitCompare).Size(13, 13).TextColor(pal.Accent)
			title := i18n.S("对比", "Diff")
			if active != nil {
				title = i18n.F("%s ↔ %s", "%s ↔ %s", ew.diffLabel, active.displayTitle())
			}
			ui.Text(c, title).FontSize(11.5).FontWeight(500).TextColor(pal.Text)
			ui.Spacer(c)
			layoutIdx := 0
			if ew.diffState.Layout == editor.DiffUnified {
				layoutIdx = 1
			}
			prev := layoutIdx
			ui.Segmented(c, &layoutIdx, i18n.S("并排", "Split"), i18n.S("统一", "Unified")).Label(i18n.S("对比布局", "Diff layout"))
			if layoutIdx != prev {
				if layoutIdx == 1 {
					ew.diffState.Layout = editor.DiffUnified
				} else {
					ew.diffState.Layout = editor.DiffSplit
				}
			}
			if ui.Button(c, i18n.S("对比剪贴板", "vs Clipboard")).Height(22).Padding(0, 8).Clicked() {
				ew.openDiff("clipboard")
			}
			if active != nil && active.path != "" {
				if ui.Button(c, i18n.S("对比磁盘", "vs Disk")).Height(22).Padding(0, 8).Clicked() {
					ew.openDiff("disk")
				}
			}
			if pureui.IconButton(c, pureui.IconClose, i18n.S("关闭对比", "Close Diff"), i18n.S("退出对比模式", "Exit diff view"), false, false, pal).Size(22, 22).Clicked() {
				ew.diffOpen = false
			}
		})
		editor.DiffView(c, &ew.diffState).Grow(1).MinHeight(0).FillWidth()
	})
}

func (ew *editorWindow) runSearch() {
	ew.cancelSearch()
	if ew.searchQuery == "" {
		ew.searchMatches = nil
		ew.searchErr = ""
		return
	}
	opts := SearchOptions{
		Query:         ew.searchQuery,
		Folder:        ew.searchFolder,
		GlobFilter:    ew.searchGlob,
		Scope:         ew.searchScope,
		CaseSensitive: ew.searchCase,
		WholeWord:     ew.searchWhole,
		Regex:         ew.searchRegex,
		MaxMatches:    2000,
	}
	if opts.Scope == "tabs" {
		inputs := make([]TabSearchInput, 0, len(ew.tabs))
		for _, tb := range ew.tabs {
			inputs = append(inputs, TabSearchInput{
				ID:    tb.id,
				Path:  tb.path,
				Title: tb.displayTitle(),
				Text:  tb.buf.String(),
			})
		}
		matches, err := SearchTabs(context.Background(), inputs, opts)
		ew.searchMatches = matches
		if err != nil {
			ew.searchErr = err.Error()
		} else {
			ew.searchErr = ""
		}
		ew.invalidate()
		return
	}
	if strings.TrimSpace(opts.Folder) == "" {
		if active := ew.activeTab(); active != nil && active.path != "" {
			opts.Folder = filepathDir(active.path)
			ew.searchFolder = opts.Folder
		} else {
			ew.searchErr = i18n.S("请先选择目录", "Choose a folder first")
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ew.searchCancel = cancel
	ew.searchBusy = true
	ew.searchErr = ""
	go func() {
		matches, err := SearchFolder(ctx, opts)
		mygo.RunOnMain(func() {
			if ctx.Err() != nil {
				return
			}
			ew.searchBusy = false
			ew.searchMatches = matches
			if err != nil {
				ew.searchErr = err.Error()
			}
			ew.invalidate()
		})
	}()
}

func filepathDir(p string) string {
	idx := strings.LastIndexAny(p, `/\`)
	if idx <= 0 {
		return p
	}
	return p[:idx]
}

func (ew *editorWindow) cancelSearch() {
	if ew.searchCancel != nil {
		ew.searchCancel()
		ew.searchCancel = nil
	}
	ew.searchBusy = false
}

func (ew *editorWindow) renderSearchDrawer(c *ui.Context, pal pureui.Palette) {
	ui.Column(c).FillWidth().Height(210).Shrink(0).Background(pal.BgElevated).
		BorderWidth(1, 0, 0, 0).BorderColor(pal.Border).Children(func() {
		ui.Row(c).FillWidth().Padding(6, 10).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 1, 0).BorderColor(pal.Border).Children(func() {
			scopeIdx := 0
			if ew.searchScope == "folder" {
				scopeIdx = 1
			}
			prevScope := scopeIdx
			ui.Segmented(c, &scopeIdx, i18n.S("标签", "Tabs"), i18n.S("目录", "Folder")).Label(i18n.S("搜索范围", "Search scope"))
			if scopeIdx != prevScope {
				if scopeIdx == 1 {
					ew.searchScope = "folder"
				} else {
					ew.searchScope = "tabs"
				}
			}
			qInput := ui.TextInput(c, &ew.searchQuery).Placeholder(i18n.S("输入关键字或正则…", "Search text or regex…")).Grow(1).MinWidth(120)
			if ew.searchFocusOnce {
				qInput.Focus()
				ew.searchFocusOnce = false
			}
			if qInput.Submitted() {
				ew.runSearch()
			}
			if ew.searchScope == "folder" {
				ui.TextInput(c, &ew.searchFolder).Placeholder(i18n.S("目录路径", "Folder path")).Width(180)
				if pureui.IconButton(c, pureui.IconFolder, i18n.S("选择目录", "Pick folder"), i18n.S("选择搜索目录", "Choose search folder"), false, false, pal).Size(24, 24).Clicked() && !ew.host.Headless() && ew.win != nil {
					if dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: ew.win, Directory: true, Title: i18n.S("选择搜索目录", "Select Folder")}); err == nil && len(dirs) > 0 {
						ew.searchFolder = dirs[0]
					}
				}
				ui.TextInput(c, &ew.searchGlob).Placeholder("*.go;*.md").Width(90)
			}
			toggleFlag := func(label, tip string, ptr *bool) {
				b := ui.ButtonBase(c).Size(24, 22).Radius(4).Center().Label(tip).Tooltip(tip).FocusRing(false)
				if *ptr {
					b.Background(pal.AccentSoft)
				} else if b.Hovered() {
					b.Background(pal.CardHover)
				}
				b.Children(func() {
					fg := pal.TextMuted
					if *ptr {
						fg = pal.Accent
					}
					ui.Text(c, label).FontSize(10.5).FontWeight(600).TextColor(fg)
				})
				if b.Clicked() {
					*ptr = !*ptr
				}
			}
			toggleFlag("Aa", i18n.S("区分大小写", "Match Case"), &ew.searchCase)
			toggleFlag("W", i18n.S("全字匹配", "Whole Word"), &ew.searchWhole)
			toggleFlag(".*", i18n.S("正则表达式", "Regular Expression"), &ew.searchRegex)
			if ui.PrimaryButton(c, i18n.S("查找", "Find")).Height(24).Padding(0, 12).Clicked() {
				ew.runSearch()
			}
			if pureui.IconButton(c, pureui.IconClose, i18n.S("关闭查找栏", "Close search drawer"), "", false, false, pal).Size(22, 22).Clicked() {
				ew.cancelSearch()
				ew.searchOpen = false
			}
		})

		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Padding(4, 8).Children(func() {
			if ew.searchBusy {
				ui.Text(c, i18n.S("正在检索…", "Searching…")).FontSize(11.5).TextColor(pal.TextMuted).Padding(6, 6)
				return
			}
			if ew.searchErr != "" {
				ui.Text(c, ew.searchErr).FontSize(11.5).TextColor(pal.Danger).Padding(6, 6)
				return
			}
			if len(ew.searchMatches) == 0 {
				ui.Text(c, i18n.S("暂无匹配结果", "No matches")).FontSize(11.5).TextColor(pal.TextMuted).Padding(6, 6)
				return
			}
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				limit := min(len(ew.searchMatches), 250)
				for i := range limit {
					m := ew.searchMatches[i]
					row := ui.ButtonBase(c).FillWidth().Padding(3, 8).Radius(4).Gap(8).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false)
					if row.Hovered() {
						row.Background(pal.CardHover)
					}
					row.Children(func() {
						ui.Text(c, fmt.Sprintf("%s:%d", m.DisplayName, m.Line+1)).FontSize(11).FontWeight(500).TextColor(pal.Accent).SingleLine().Shrink(0)
						ui.Text(c, m.LineText).FontSize(11).TextColor(pal.TextSecondary).SingleLine().Grow(1).MinWidth(0)
					})
					if row.Clicked() {
						ew.jumpToSearchMatch(m)
					}
				}
			})
		})
	})
}

func (ew *editorWindow) jumpToSearchMatch(m SearchMatch) {
	var target *editorTab
	if m.TabID != "" {
		for i, tb := range ew.tabs {
			if tb.id == m.TabID {
				ew.activeIdx = i
				target = tb
				break
			}
		}
	} else if m.Path != "" {
		target = ew.openFile(m.Path)
	}
	if target != nil {
		if target.mdMode == MDModeFocus {
			ew.setMarkdownMode(target, MDModeSource)
		}
		target.edState.GoTo(editor.Pos{Line: m.Line, Col: m.Col})
		ew.invalidate()
	}
}

func (ew *editorWindow) renderActivePopover(c *ui.Context, pal pureui.Palette, active *editorTab) {
	if ew.openPopover == popNone || active == nil {
		return
	}
	pop := ew.openPopover
	ui.Overlay(c, func() {
		// Backdrop click closes popover.
		if ui.ButtonBase(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).FocusRing(false).OnClick(func() {
			ew.openPopover = popNone
		}) != (ui.Element{}) {
		}
		card := ui.Column(c).Absolute().Width(240).MaxHeight(380).Padding(6, 6).Gap(2).Radius(10).
			Background(pal.BgSolid).Border(1, pal.BorderStrong).
			InsetShadow(0, 1, 0, 0, pal.SpecularStrong).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.30)).Clip().Transition(pureui.PopoverTransition)
		switch pop {
		case popTools:
			card.Top(42).Right(42)
		case popEncoding:
			card.Bottom(30).Right(96)
		case popLanguage:
			card.Bottom(30).Right(10)
		}
		card.Children(func() {
			switch pop {
			case popTools:
				ew.renderToolsPopover(c, pal, active)
			case popEncoding:
				ew.renderEncodingPopover(c, pal, active)
			case popLanguage:
				ew.renderLanguagePopover(c, pal, active)
			}
		})
	})
}

func popItem(c *ui.Context, pal pureui.Palette, label string, onClick func()) {
	b := ui.ButtonBase(c).FillWidth().Height(28).Padding(0, 10).Radius(6).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(label)
	if b.Hovered() {
		b.Background(pal.CardHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(pal.Text).SingleLine()
	})
	if b.Clicked() {
		onClick()
	}
}

func (ew *editorWindow) renderToolsPopover(c *ui.Context, pal pureui.Palette, active *editorTab) {
	ui.Scroll(c).FillWidth().MaxHeight(350).Children(func() {
		ui.Column(c).FillWidth().Gap(1).Children(func() {
			popItem(c, pal, i18n.S("格式化 JSON", "Format JSON"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(FormatJSON, i18n.S("已格式化 JSON", "JSON formatted"))
			})
			popItem(c, pal, i18n.S("压缩 JSON", "Minify JSON"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(MinifyJSON, i18n.S("已压缩 JSON", "JSON minified"))
			})
			popItem(c, pal, i18n.S("格式化 XML", "Format XML"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(FormatXML, i18n.S("已格式化 XML", "XML formatted"))
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.Border).Margin(3, 6)
			popItem(c, pal, i18n.S("Base64 编码", "Base64 Encode"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(func(s string) (string, error) { return Base64Encode(s), nil }, i18n.S("已编码", "Encoded"))
			})
			popItem(c, pal, i18n.S("Base64 解码", "Base64 Decode"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(Base64Decode, i18n.S("已解码", "Decoded"))
			})
			popItem(c, pal, i18n.S("URL 编码", "URL Encode"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(func(s string) (string, error) { return URLEncode(s), nil }, i18n.S("已编码", "Encoded"))
			})
			popItem(c, pal, i18n.S("URL 解码", "URL Decode"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(URLDecode, i18n.S("已解码", "Decoded"))
			})
			popItem(c, pal, i18n.S("计算 MD5 / SHA-256 并复制", "Copy MD5 / SHA-256"), func() {
				ew.openPopover = popNone
				src := active.edState.SelectedText()
				if src == "" {
					src = active.buf.String()
				}
				m, sh := HashSummary(src)
				ew.writeClipboard(fmt.Sprintf("MD5: %s\nSHA256: %s", m, sh))
				ew.setToast(i18n.F("SHA256: %s…", "SHA256: %s…", sh[:12]), false)
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.Border).Margin(3, 6)
			popItem(c, pal, i18n.S("升序排列行", "Sort Lines (A→Z)"), func() {
				ew.openPopover = popNone
				active.edState.Run(editor.SortLines)
			})
			popItem(c, pal, i18n.S("降序排列行", "Sort Lines (Z→A)"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(func(s string) (string, error) { return SortLinesDesc(s), nil }, "")
			})
			popItem(c, pal, i18n.S("去重（保留顺序）", "Deduplicate (Keep Order)"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(func(s string) (string, error) { return DeduplicateLinesPreserveOrder(s), nil }, "")
			})
			popItem(c, pal, i18n.S("移除空行", "Remove Empty Lines"), func() {
				ew.openPopover = popNone
				ew.applyTextTransform(func(s string) (string, error) { return RemoveEmptyLines(s), nil }, "")
			})
			popItem(c, pal, i18n.S("清理行尾空格", "Trim Trailing Spaces"), func() {
				ew.openPopover = popNone
				active.edState.Run(editor.TrimTrailingWhitespace)
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.Border).Margin(3, 6)
			popItem(c, pal, i18n.S("切换行书签 (Ctrl+F2)", "Toggle Bookmark (Ctrl+F2)"), func() {
				ew.openPopover = popNone
				active.toggleBookmark(active.edState.CursorPos().Line)
				ew.scheduleSessionSave()
			})
			tailLabel := i18n.S("开启日志实时追踪", "Enable Log Tail")
			if active.tailLog {
				tailLabel = i18n.S("停止日志实时追踪", "Stop Log Tail")
			}
			popItem(c, pal, tailLabel, func() {
				ew.openPopover = popNone
				active.tailLog = !active.tailLog
			})
		})
	})
}

func (ew *editorWindow) renderEncodingPopover(c *ui.Context, pal pureui.Palette, active *editorTab) {
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		ui.Text(c, i18n.S("按编码重新打开", "Reopen with Encoding")).FontSize(10.5).TextColor(pal.TextMuted).Padding(4, 8)
		for _, enc := range AllEncodings {
			e := enc
			popItem(c, pal, e.Label(), func() {
				ew.openPopover = popNone
				ew.reopenTabWithEncoding(active, e)
			})
		}
		ui.Box(c).FillWidth().Height(1).Background(pal.Border).Margin(3, 6)
		ui.Text(c, i18n.S("转换保存编码", "Convert Save Encoding")).FontSize(10.5).TextColor(pal.TextMuted).Padding(4, 8)
		for _, enc := range AllEncodings {
			e := enc
			popItem(c, pal, e.Label(), func() {
				ew.openPopover = popNone
				active.enc = e
				active.savedVer = 0
				ew.setToast(i18n.F("保存编码已改为 %s", "Save encoding set to %s", e.Label()), false)
				ew.scheduleSessionSave()
			})
		}
	})
}

func (ew *editorWindow) renderLanguagePopover(c *ui.Context, pal pureui.Palette, active *editorTab) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.TextInput(c, &ew.langFilter).Placeholder(i18n.S("筛选语言…", "Filter language…")).FillWidth()
		q := strings.ToLower(strings.TrimSpace(ew.langFilter))
		ui.Scroll(c).FillWidth().MaxHeight(300).Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				if q == "" || strings.Contains("plain text", q) {
					popItem(c, pal, i18n.S("纯文本", "Plain Text"), func() {
						ew.openPopover = popNone
						active.lang = nil
						active.buf.SetLanguage(nil)
					})
				}
				for _, l := range AllLanguages() {
					lang := l
					if q != "" && !strings.Contains(strings.ToLower(lang.Name), q) {
						continue
					}
					popItem(c, pal, lang.Name, func() {
						ew.openPopover = popNone
						active.lang = lang
						if !active.largeFile {
							active.buf.SetLanguage(lang)
						}
						if active.isMarkdown() && active.mdMode == "" {
							active.mdMode = NormalizeMDMode(ew.cfg.DefaultMarkdownMode)
						}
						ew.scheduleSessionSave()
					})
				}
			})
		})
	})
}
