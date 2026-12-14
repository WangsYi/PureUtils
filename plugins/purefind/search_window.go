//go:build windows

package purefind

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purefind/engine"
)

const (
	defaultSearchWinW = 860
	defaultSearchWinH = 560
)

type catTab struct {
	cat   engine.Category
	label func() string
}

var searchCatTabs = []catTab{
	{engine.CatAll, func() string { return i18n.S("全部", "All") }},
	{engine.CatApp, func() string { return i18n.S("应用", "Apps") }},
	{engine.CatFolder, func() string { return i18n.S("文件夹", "Folders") }},
	{engine.CatImage, func() string { return i18n.S("图片", "Images") }},
	{engine.CatVideo, func() string { return i18n.S("视频", "Videos") }},
	{engine.CatArchive, func() string { return i18n.S("压缩包", "Archives") }},
	{engine.CatDoc, func() string { return i18n.S("文档", "Docs") }},
	{engine.CatCode, func() string { return i18n.S("代码", "Code") }},
}

type findSelPill struct{}

type searchView struct {
	plugin *Plugin
	win    *mygo.Window

	query       string
	category    engine.Category
	sortBy      engine.SortField
	sortDesc    bool
	sortLabel   string
	items       []engine.SearchResult
	totalCount  int
	elapsed     time.Duration
	selected    int
	status      string
	search      ui.Handle
	list        ui.ListState
	focusSearch bool

	closed      bool
	destroying  atomic.Bool
	searchGen   atomic.Uint64
	searchTimer *time.Timer
	cancelPrev  context.CancelFunc

	pendingAction string
	pendingPath   string
}

func newSearchView(p *Plugin, cfg config.PureFindConfig, initialQuery string) *searchView {
	sortBy, sortLabel := parseSortConfig(cfg.SortBy)
	v := &searchView{
		plugin:      p,
		query:       strings.TrimSpace(initialQuery),
		category:    engine.CatAll,
		sortBy:      sortBy,
		sortDesc:    cfg.SortDesc,
		sortLabel:   sortLabel,
		focusSearch: true,
	}
	v.list.Key = func(i int) any {
		if i >= 0 && i < len(v.items) {
			return v.items[i].FullPath
		}
		return i
	}
	v.list.Label = func(i int) string {
		if i >= 0 && i < len(v.items) {
			return v.items[i].Name
		}
		return ""
	}
	v.list.Selected = &v.selected
	return v
}

func (p *Plugin) cancelIdleWindowRelease() {
	p.idleMu.Lock()
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
	p.idleMu.Unlock()
}

func (p *Plugin) scheduleIdleWindowRelease() {
	if p.headless() {
		return
	}
	p.idleMu.Lock()
	if p.idleTimer != nil {
		p.idleTimer.Stop()
	}
	p.idleTimer = time.AfterFunc(120*time.Second, func() {
		if p.headless() {
			return
		}
		mygo.RunOnMain(func() {
			p.mu.Lock()
			win := p.win
			v := p.view
			eng := p.eng
			if win == nil || win.IsDestroyed() || win.IsVisible() {
				p.mu.Unlock()
				return
			}
			p.win = nil
			p.view = nil
			p.mu.Unlock()

			if v != nil {
				v.close()
			}
			if eng != nil {
				eng.ClearMetaCache()
			}
			win.Close()
		})
	})
	p.idleMu.Unlock()
}

// OpenSearch opens or raises PureFind's standalone Windows 11 Mica search window.
func (p *Plugin) OpenSearch(initialQuery string) {
	p.cancelIdleWindowRelease()
	if p.headless() {
		p.mu.Lock()
		cfg := p.cfg.Clone()
		if p.view == nil || p.view.closed {
			p.view = newSearchView(p, cfg, initialQuery)
		} else if strings.TrimSpace(initialQuery) != "" {
			p.view.query = strings.TrimSpace(initialQuery)
			p.view.focusSearch = true
		}
		v := p.view
		p.mu.Unlock()
		v.runSearchSync()
		return
	}

	mygo.RunOnMain(func() {
		p.openSearchOnMain(initialQuery)
	})
}

func (p *Plugin) openSearchOnMain(initialQuery string) {
	p.mu.Lock()
	cfg := p.cfg.Clone()
	v := p.view
	win := p.win
	if v == nil || v.closed {
		v = newSearchView(p, cfg, initialQuery)
		p.view = v
	} else if strings.TrimSpace(initialQuery) != "" {
		v.query = strings.TrimSpace(initialQuery)
		v.focusSearch = true
	} else {
		v.focusSearch = true
	}

	if win != nil && !win.IsDestroyed() {
		v.win = win
		p.mu.Unlock()
		v.runSearchSync()
		win.Show()
		win.Focus()
		win.Invalidate()
		return
	}

	w := cfg.WindowWidth
	h := cfg.WindowHeight
	if w <= 0 {
		w = defaultSearchWinW
	}
	if h <= 0 {
		h = defaultSearchWinH
	}

	win = mygo.NewWindow(mygo.WindowOptions{
		Title:          i18n.S("PureFind — 极速全局搜索", "PureFind — Instant Global Search"),
		Width:          w,
		Height:         h,
		MinWidth:       680,
		MinHeight:      440,
		Hidden:         true,
		StateKey:       "purefind-search",
		Vibrancy:       mygo.VibrancyMica,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(v.view),
	})
	_ = win.SetIcon(findIconPNG)
	win.OnClose(func(e *mygo.CloseEvent) {
		if !v.destroying.Load() {
			e.PreventDefault()
			v.hideWindow()
			return
		}
		v.closed = true
		if p.host != nil {
			p.host.NotifyWindowClosed()
		}
	})
	v.win = win
	p.win = win
	p.mu.Unlock()

	v.runSearchSync()
	win.Show()
	win.Focus()
	win.Invalidate()
}

func (v *searchView) hideWindow() {
	if v.searchTimer != nil {
		v.searchTimer.Stop()
		v.searchTimer = nil
	}
	if v.cancelPrev != nil {
		v.cancelPrev()
		v.cancelPrev = nil
	}
	headless := v.plugin == nil || v.plugin.headless()
	if !headless {
		v.items = nil
		v.totalCount = 0
		v.selected = -1
	}
	if v.plugin != nil && !headless && v.win != nil && !v.win.IsDestroyed() {
		v.win.Hide()
	}
	if v.plugin != nil && v.plugin.host != nil {
		v.plugin.host.NotifyWindowClosed()
	}
	if v.plugin != nil {
		v.plugin.scheduleIdleWindowRelease()
		if v.plugin.onSearchClosed != nil {
			v.plugin.onSearchClosed()
		}
	}
}

func (v *searchView) close() {
	v.destroying.Store(true)
	v.closed = true
	if v.searchTimer != nil {
		v.searchTimer.Stop()
		v.searchTimer = nil
	}
	if v.cancelPrev != nil {
		v.cancelPrev()
		v.cancelPrev = nil
	}
}

func (v *searchView) invalidate() {
	if v.win != nil && !v.win.IsDestroyed() {
		v.win.Invalidate()
	}
}

func (v *searchView) refreshFromEngine() {
	if v.closed {
		return
	}
	v.runSearchSync()
	v.invalidate()
}

func (v *searchView) scheduleSearch(immediate bool) {
	if v.plugin == nil || v.plugin.headless() || immediate {
		v.runSearchSync()
		return
	}
	gen := v.searchGen.Add(1)
	if v.searchTimer != nil {
		v.searchTimer.Stop()
	}
	v.searchTimer = time.AfterFunc(24*time.Millisecond, func() {
		if v.closed || v.searchGen.Load() != gen {
			return
		}
		mygo.RunOnMain(func() {
			if !v.closed && v.searchGen.Load() == gen {
				v.runSearchAsync(gen)
			}
		})
	})
}

func (v *searchView) runSearchSync() {
	if v.plugin == nil {
		return
	}
	cfg := v.plugin.Config()
	if v.cancelPrev != nil {
		v.cancelPrev()
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.cancelPrev = cancel
	resp := v.plugin.Search(ctx, engine.SearchRequest{
		Query:      v.query,
		Category:   v.category,
		ShowHidden: cfg.ShowHidden,
		SortBy:     v.sortBy,
		SortDesc:   v.sortDesc,
		MaxResults: 20000,
	})
	v.applyResponse(resp)
}

func (v *searchView) runSearchAsync(gen uint64) {
	if v.plugin == nil || v.closed {
		return
	}
	cfg := v.plugin.Config()
	ctx, cancel := context.WithCancel(context.Background())
	prevCancel := v.cancelPrev
	v.cancelPrev = cancel
	if prevCancel != nil {
		prevCancel()
	}

	req := engine.SearchRequest{
		Query:      v.query,
		Category:   v.category,
		ShowHidden: cfg.ShowHidden,
		SortBy:     v.sortBy,
		SortDesc:   v.sortDesc,
		MaxResults: 20000,
	}
	go func() {
		resp := v.plugin.Search(ctx, req)
		if ctx.Err() != nil || v.closed || v.searchGen.Load() != gen {
			return
		}
		mygo.RunOnMain(func() {
			if v.closed || v.searchGen.Load() != gen {
				return
			}
			v.applyResponse(resp)
			v.invalidate()
		})
	}()
}

func (v *searchView) applyResponse(resp engine.SearchResponse) {
	v.items = resp.Results
	v.totalCount = resp.TotalMatches
	v.elapsed = resp.Elapsed
	if len(v.items) == 0 {
		v.selected = -1
		return
	}
	if v.selected < 0 || v.selected >= len(v.items) {
		v.selected = 0
	}
}

func (v *searchView) selectedItem() (engine.SearchResult, bool) {
	if v.selected < 0 || v.selected >= len(v.items) {
		return engine.SearchResult{}, false
	}
	return v.items[v.selected], true
}

func (v *searchView) moveSelection(delta int) {
	if len(v.items) == 0 {
		return
	}
	next := v.selected + delta
	if next < 0 {
		next = 0
	} else if next >= len(v.items) {
		next = len(v.items) - 1
	}
	v.selected = next
	v.list.ScrollTo(next, ui.Center)
	v.invalidate()
}

func (v *searchView) flushPendingAction() {
	if v.pendingAction == "" || v.pendingPath == "" {
		return
	}
	act := v.pendingAction
	path := v.pendingPath
	v.pendingAction = ""
	v.pendingPath = ""
	v.executeAction(act, path)
}

func (v *searchView) executeAction(act, fullPath string) {
	if v.plugin == nil || fullPath == "" {
		return
	}
	switch act {
	case "open":
		if err := v.plugin.SmartOpen(fullPath); err != nil {
			v.status = err.Error()
		}
	case "preview":
		if err := v.plugin.QuickPreview(fullPath); err != nil {
			v.status = err.Error()
		}
	case "reveal":
		if err := platform.RevealInFolder(fullPath); err != nil {
			v.status = err.Error()
		}
	case "copy-path":
		if err := v.plugin.CopyPathToClipboard(fullPath); err != nil {
			v.status = err.Error()
		} else {
			v.status = i18n.F("已复制路径: %s", "Copied path: %s", filepath.Base(fullPath))
		}
	case "copy-file":
		if err := v.plugin.CopyFileToClipboard(fullPath); err != nil {
			v.status = err.Error()
		} else {
			v.status = i18n.F("已复制文件: %s", "Copied file: %s", filepath.Base(fullPath))
		}
	case "admin":
		if err := v.plugin.RunAsAdmin(fullPath); err != nil {
			v.status = err.Error()
		}
	case "props":
		var hwnd platform.HWND
		if v.win != nil && !v.plugin.headless() {
			hwnd = platform.HWND(v.win.NativeHandle())
		}
		if err := platform.ShowFileProperties(hwnd, fullPath); err != nil {
			v.status = err.Error()
		}
	}
}

func (v *searchView) handleShortcuts(c *ui.Context) {
	if v.closed {
		return
	}
	inSearch := v.search.FocusWithin(c)
	inList := v.list.Focused(c)

	if c.Shortcut(0, ui.KeyEscape) {
		if strings.TrimSpace(v.query) != "" {
			v.query = ""
			v.focusSearch = true
			v.scheduleSearch(true)
			v.invalidate()
		} else {
			v.hideWindow()
		}
		return
	}

	if inSearch {
		if c.Shortcut(0, ui.KeyUp) {
			v.moveSelection(-1)
		}
		if c.Shortcut(0, ui.KeyDown) {
			v.moveSelection(1)
		}
	}
	if c.Shortcut(0, ui.KeyPageUp) {
		v.moveSelection(-10)
	}
	if c.Shortcut(0, ui.KeyPageDown) {
		v.moveSelection(10)
	}

	it, ok := v.selectedItem()
	if !ok {
		return
	}

	switch {
	case c.Shortcut(ui.Cmd, ui.KeyEnter):
		v.pendingAction, v.pendingPath = "reveal", it.FullPath
		v.invalidate()
	case c.Shortcut(ui.Cmd|ui.Shift, ui.KeyC):
		v.pendingAction, v.pendingPath = "copy-path", it.FullPath
		v.invalidate()
	case (inList || (inSearch && v.query == "")) && c.Shortcut(ui.Cmd, ui.KeyC):
		v.pendingAction, v.pendingPath = "copy-file", it.FullPath
		v.invalidate()
	case c.Shortcut(ui.Cmd, ui.KeySpace) || (inList && !inSearch && v.list.Shortcut(c, 0, ui.KeySpace)):
		if it.Category == engine.CatImage {
			v.pendingAction, v.pendingPath = "preview", it.FullPath
			v.invalidate()
		}
	case !inSearch && !inList && c.Shortcut(0, ui.KeyEnter):
		v.pendingAction, v.pendingPath = "open", it.FullPath
		v.invalidate()
	}
}

func (v *searchView) view(c *ui.Context) {
	v.flushPendingAction()
	v.handleShortcuts(c)

	pal := pureui.ApplyTheme(c)
	rootBg := pal.Bg
	if pal.Vibrant {
		rootBg = ui.Transparent
	}

	st := engine.Stats{Mode: engine.ModeUserFallback}
	if v.plugin != nil {
		st = v.plugin.Stats()
	}
	modeLabel, modeFG, modeBG := engineModeBadge(st)

	ui.Column(c).Fill().Background(rootBg).Children(func() {
		pureui.WindowTitleBar(c, pal, pureui.IconSearch, pal.Accent, pal.AccentEnd,
			i18n.S("PureFind — 极速全局搜索", "PureFind — Instant Search"), "", 40, func() {
				badgeBtn := ui.ButtonBase(c).Height(24).Padding(0, 10).Radius(12).Center().
					Background(modeBG).Label(modeLabel).
					Tooltip(i18n.S("点击进入 PureFind 索引设置", "Click to open PureFind index settings")).
					Transition(pureui.HoverTransition)
				badgeBtn.Children(func() {
					ui.Text(c, modeLabel).FontSize(11).FontWeight(600).SingleLine().TextColor(modeFG)
				})
				badgeBtn.OnClick(func() {
					if v.plugin != nil && v.plugin.host != nil && !v.plugin.headless() {
						v.plugin.host.OpenSettings(PluginID)
					}
				})
			})

		// Top search field + metrics pill
		ui.Row(c).Padding(6, 14, 8, 14).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.Row(c).Grow(1).MinWidth(160).Height(38).Padding(0, 10).Gap(8).Radius(10).
				Background(pal.ControlBg).Border(1, pal.BorderStrong).AlignItems(ui.Center).Children(func() {
				field := ui.SearchField(c, &v.query).
					Placeholder(i18n.S(
						"搜索全盘文件名、ext:pdf、folder:、路径 \\ 或拼音首字母…",
						"Search files, apps, ext:pdf, folder:, path \\, or Pinyin…",
					)).
					Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
					Grow(1).MinWidth(80).Bind(&v.search)
				if v.focusSearch {
					v.search.Focus()
					v.focusSearch = false
				}
				if field.Changed() {
					v.status = ""
					v.scheduleSearch(false)
				}
				if field.Submitted() {
					if it, ok := v.selectedItem(); ok {
						v.pendingAction, v.pendingPath = "open", it.FullPath
						v.invalidate()
					}
				}
				if v.query != "" {
					if pureui.IconButton(c, pureui.IconXCircle, i18n.S("清空", "Clear"), i18n.S("清空搜索词", "Clear search"), false, false, pal).
						Size(24, 24).Radius(6).Clicked() {
						v.query = ""
						v.focusSearch = true
						v.scheduleSearch(true)
						v.invalidate()
					}
				}
			})

			countText := formatStatsSummary(v.totalCount, v.elapsed, st)
			pureui.PillBadge(c, countText, pal.TextSecondary, pal.CardBg)
		})

		// Category filter pills + Sort selector
		ui.Row(c).Padding(0, 14, 8, 14).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
				for _, tab := range searchCatTabs {
					tab := tab
					active := v.category == tab.cat
					lbl := tab.label()
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("cat-%d", tab.cat))).
						Height(26).Padding(0, 10).Radius(7).Center().Shrink(0).
						Label(lbl).Transition(pureui.HoverTransition)
					bg := pal.ControlBg
					fg := pal.TextSecondary
					weight := 500
					switch {
					case active:
						bg = pal.AccentSoft
						fg = pal.Accent
						weight = 600
						btn.Border(1, pal.Accent.Alpha(0.35))
					case btn.Pressed():
						bg = pal.CardActive
						fg = pal.Text
					case btn.Hovered():
						bg = pal.CardHover
						fg = pal.Text
					}
					btn.Background(bg)
					btn.Children(func() {
						ui.Text(c, lbl).FontSize(11.5).FontWeight(weight).SingleLine().TextColor(fg)
					})
					btn.OnClick(func() {
						v.category = tab.cat
						v.scheduleSearch(true)
						v.invalidate()
					})
				}
			})

			sortOpts := localizedSortLabels()
			sel := ui.Select(c, &v.sortLabel, sortOpts).Width(116).Shrink(0).
				Label(i18n.S("排序", "Sort"))
			if sel.Changed() {
				v.sortBy = sortFieldFromLabel(v.sortLabel)
				if v.sortBy == engine.SortSize || v.sortBy == engine.SortModTime {
					v.sortDesc = true
				} else if v.sortBy == engine.SortName || v.sortBy == engine.SortPath {
					v.sortDesc = false
				} else {
					v.sortDesc = false
				}
				v.scheduleSearch(true)
				v.invalidate()
			}
		})

		// Virtualized results card
		listShellBg := pal.CardBg
		if !pal.Vibrant {
			listShellBg = pal.BgElevated
		}
		ui.Box(c).Grow(1).MinHeight(0).Padding(0, 14, 0, 14).Children(func() {
			ui.Column(c).Fill().Radius(10).Background(listShellBg).
				Border(1, pal.Border).Clip().Children(func() {
				if len(v.items) == 0 {
					v.renderEmpty(c, pal, st)
					return
				}
				v.renderResultList(c, pal)
			})
		})

		// Footer hint bar
		v.renderFooter(c, pal)
	})
}

func (v *searchView) renderEmpty(c *ui.Context, pal pureui.Palette, st engine.Stats) {
	title := i18n.S("输入关键词秒搜全盘文件", "Type keywords for instant file search")
	sub := i18n.F(
		"已索引 %d 个文件与 %d 个目录。支持空格分词、ext:png、folder:、!排除 与中文拼音首字母。",
		"Indexed %d files & %d folders. Supports spaces, ext:png, folder:, !exclude, and Pinyin.",
		st.TotalFiles, st.TotalDirs,
	)
	if strings.TrimSpace(v.query) != "" {
		title = i18n.S("未找到匹配文件或应用", "No matching files or apps found")
		sub = i18n.S("可尝试缩短关键词、清除分类筛选，或在设置中添加更多索引目录。", "Try shorter keywords, clear category filters, or configure scopes in Settings.")
	}
	var action func()
	if st.Mode == engine.ModeUserFallback && st.TotalFiles < 100 && v.plugin != nil && !v.plugin.headless() {
		action = func() {
			if v.plugin.host != nil {
				v.plugin.host.OpenSettings(PluginID)
			}
		}
	}
	pureui.EmptyState(c, pureui.IconSearch, title, sub, pal, action)
}

func (v *searchView) renderResultList(c *ui.Context, pal pureui.Palette) {
	listTheme := *c.Theme()
	listTheme.Accent = ui.Transparent
	listTheme.AccentText = pal.Text
	listTheme.SurfaceHover = pal.CardHover
	listTheme.Radius = 8

	selectedBg := pal.AccentSoft
	if pal.Dark {
		selectedBg = pal.Accent.Alpha(0.18)
	}

	ui.Themed(c, &listTheme).Fill().Background(ui.Transparent).Padding(4).Children(func() {
		list := ui.List(c, &v.list, len(v.items)).Gap(2).Rows(func(row ui.ListRow) {
			v.renderRow(row, pal, selectedBg)
		}).Fill()
		if list.Submitted() {
			if it, ok := v.selectedItem(); ok {
				v.pendingAction, v.pendingPath = "open", it.FullPath
				v.invalidate()
			}
		}
	})
}

func (v *searchView) renderRow(row ui.ListRow, pal pureui.Palette, selectedBg ui.Color) {
	it := v.items[row.Index]
	c := row.Context
	selected := row.Selected()

	var sizeText, timeText string
	if it.IsDir {
		sizeText = i18n.S("文件夹", "Folder")
	}
	meta := engine.FileMeta{Size: it.Size, ModTime: it.ModTime, IsDir: it.IsDir, OK: it.MetaLoaded}
	if !meta.OK && v.plugin != nil {
		if cached, ok := v.plugin.LookupRowMeta(it.FullPath); ok {
			meta = cached
		}
	}
	if meta.OK {
		if !meta.IsDir {
			sizeText = formatCompactBytes(meta.Size)
		}
		if !meta.ModTime.IsZero() {
			timeText = meta.ModTime.Local().Format("2006-01-02 15:04")
		}
	}

	r := ui.Row(c).Padding(5, 10, 5, 6).Gap(8).Radius(8).AlignItems(ui.Center).
		Transition(pureui.HoverTransition)
	bg := ui.Transparent
	if selected {
		bg = selectedBg
	} else if r.Hovered() {
		bg = pal.CardHover
	}
	r.Background(bg)

	r.ContextMenu(func(m *ui.Menu) {
		if m.Item(i18n.S("打开", "Open")).Chosen() {
			v.pendingAction, v.pendingPath = "open", it.FullPath
		}
		if it.Category == engine.CatImage && v.plugin != nil && v.plugin.host != nil &&
			v.plugin.host.Bus() != nil {
			if m.Item(i18n.S("空格预览", "Quick Preview")).Chosen() {
				v.pendingAction, v.pendingPath = "preview", it.FullPath
			}
		}
		if m.Item(i18n.S("在资源管理器中定位", "Reveal in Explorer")).Chosen() {
			v.pendingAction, v.pendingPath = "reveal", it.FullPath
		}
		m.Separator()
		if m.Item(i18n.S("复制完整路径", "Copy Full Path")).Chosen() {
			v.pendingAction, v.pendingPath = "copy-path", it.FullPath
		}
		if m.Item(i18n.S("复制文件", "Copy File")).Chosen() {
			v.pendingAction, v.pendingPath = "copy-file", it.FullPath
		}
		if isExecutablePath(it.FullPath) {
			if m.Item(i18n.S("以管理员身份运行", "Run as Administrator")).Chosen() {
				v.pendingAction, v.pendingPath = "admin", it.FullPath
			}
		}
		m.Separator()
		if m.Item(i18n.S("属性", "Properties")).Chosen() {
			v.pendingAction, v.pendingPath = "props", it.FullPath
		}
	})

	if r.DoubleClicked() {
		v.selected = row.Index
		v.pendingAction, v.pendingPath = "open", it.FullPath
		v.invalidate()
	}

	r.Children(func() {
		ui.Box(c).Size(3, 18).Shrink(0).Center().Children(func() {
			if selected {
				ui.Box(c.Key("find-sel-pill")).Size(3, 18).Radius(1.5).Background(pal.Accent).
					Transition(ui.ElementTransition{Match: findSelPill{}, Animation: &pureui.NavPillSpring})
			}
		})

		ui.Box(c).Size(24, 24).Radius(6).Background(pal.ControlBg).Center().Shrink(0).Children(func() {
			ui.Icon(c, categoryIcon(it.Category)).Size(14, 14).TextColor(categoryTint(it.Category, pal))
		})

		nameWeight := 500
		if selected {
			nameWeight = 600
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, it.Name).FontSize(12.5).FontWeight(nameWeight).SingleLine().Shrink(1).MinWidth(0).TextColor(pal.Text)
			ui.Text(c, it.Dir).FontSize(10.5).SingleLine().Shrink(1).MinWidth(0).TextColor(pal.TextMuted)
		})

		if sizeText != "" {
			ui.Text(c, sizeText).FontSize(11).SingleLine().Width(68).Shrink(0).TextAlign(ui.End).TextColor(pal.TextSecondary)
		}
		if timeText != "" {
			ui.Text(c, timeText).FontSize(11).SingleLine().Width(106).Shrink(0).TextAlign(ui.End).TextColor(pal.TextMuted)
		}
	})
}

func (v *searchView) renderFooter(c *ui.Context, pal pureui.Palette) {
	hint := v.status
	if hint == "" {
		hint = i18n.S("语法: ext:pdf · folder: · !排除 · 双击打开", "Syntax: ext:pdf · folder: · !exclude · Double-click to open")
	}
	hk := "Alt+F"
	if v.plugin != nil {
		hk = v.plugin.openFindShortcut()
	}

	ui.Row(c).Padding(7, 14, 8, 14).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
		ui.Text(c, hint).FontSize(11).SingleLine().Grow(1).MinWidth(0).Shrink(1).TextColor(pal.TextMuted)

		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			pureui.Keycap(c, "Enter", pal)
			ui.Text(c, i18n.S("打开", "Open")).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
			pureui.Keycap(c, "Ctrl+Enter", pal)
			ui.Text(c, i18n.S("定位", "Reveal")).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
			if hk != "" {
				pureui.Keycap(c, hk, pal)
			}
		})
	})
}

func engineModeBadge(st engine.Stats) (label string, fg, bg ui.Color) {
	switch st.Mode {
	case engine.ModeService:
		return i18n.S("NTFS 服务实时同步", "NTFS Service Live"), ui.RGB(16, 185, 129), ui.RGBA(16, 185, 129, 0.14)
	case engine.ModeDirectNTFS:
		return i18n.S("NTFS 直连引擎", "Direct NTFS"), ui.RGB(59, 130, 246), ui.RGBA(59, 130, 246, 0.14)
	case engine.ModeHelper:
		return i18n.S("便携提权 NTFS", "Helper NTFS"), ui.RGB(59, 130, 246), ui.RGBA(59, 130, 246, 0.14)
	default:
		return i18n.S("用户目录模式", "User Folders"), ui.RGB(245, 158, 11), ui.RGBA(245, 158, 11, 0.14)
	}
}

func formatStatsSummary(hits int, elapsed time.Duration, st engine.Stats) string {
	ms := elapsed.Milliseconds()
	if st.Indexing && hits == 0 {
		return i18n.S("正在建索引…", "Indexing…")
	}
	if hits == 0 {
		return i18n.F("%d 个条目", "%d items", st.TotalFiles+st.TotalDirs)
	}
	return i18n.F("%d 条结果 · %d ms", "%d hits · %d ms", hits, ms)
}

func localizedSortLabels() []string {
	return []string{
		i18n.S("相关度", "Relevance"),
		i18n.S("名称", "Name"),
		i18n.S("路径", "Path"),
		i18n.S("大小", "Size"),
		i18n.S("修改时间", "Modified"),
	}
}

func parseSortConfig(s string) (engine.SortField, string) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "name":
		return engine.SortName, i18n.S("名称", "Name")
	case "path":
		return engine.SortPath, i18n.S("路径", "Path")
	case "size":
		return engine.SortSize, i18n.S("大小", "Size")
	case "mtime":
		return engine.SortModTime, i18n.S("修改时间", "Modified")
	default:
		return engine.SortRelevance, i18n.S("相关度", "Relevance")
	}
}

func sortFieldFromLabel(lbl string) engine.SortField {
	switch lbl {
	case "名称", "Name":
		return engine.SortName
	case "路径", "Path":
		return engine.SortPath
	case "大小", "Size":
		return engine.SortSize
	case "修改时间", "Modified":
		return engine.SortModTime
	default:
		return engine.SortRelevance
	}
}

func categoryTint(cat engine.Category, pal pureui.Palette) ui.Color {
	switch cat {
	case engine.CatApp:
		return pal.Accent
	case engine.CatFolder:
		return pal.Warning
	case engine.CatImage:
		return pal.Success
	case engine.CatVideo:
		return pal.AccentEnd
	default:
		return pal.TextSecondary
	}
}

func formatCompactBytes(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	if b < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(b)/1024.0)
	}
	if b < 1024*1024*1024 {
		return fmt.Sprintf("%.1f MB", float64(b)/(1024.0*1024.0))
	}
	return fmt.Sprintf("%.2f GB", float64(b)/(1024.0*1024.0*1024.0))
}

func isExecutablePath(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".exe", ".msi", ".bat", ".cmd", ".ps1":
		return true
	}
	return false
}

var _ = os.ErrNotExist
