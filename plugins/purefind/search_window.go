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
	icon  *ui.SVG
}

var searchCatTabs = []catTab{
	{engine.CatAll, func() string { return i18n.S("全部", "All") }, pureui.IconLayers},
	{engine.CatApp, func() string { return i18n.S("应用", "Apps") }, pureui.IconAppWindow},
	{engine.CatFolder, func() string { return i18n.S("文件夹", "Folders") }, pureui.IconFolder},
	{engine.CatImage, func() string { return i18n.S("图片", "Images") }, pureui.IconImage},
	{engine.CatVideo, func() string { return i18n.S("视频", "Videos") }, pureui.IconFilm},
	{engine.CatArchive, func() string { return i18n.S("压缩包", "Archives") }, pureui.IconPackage},
	{engine.CatDoc, func() string { return i18n.S("文档", "Docs") }, pureui.IconFileText},
	{engine.CatCode, func() string { return i18n.S("代码", "Code") }, pureui.IconCode},
}

type findSelPill struct{}
type findSelBg struct{}
type findCatPill struct{}
type findCatBar struct{}
type findSortChev struct{}

var findSortSpring = ui.Animation{Spring: ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: 0.12}}

type findRowKey struct {
	vol  int
	node uint32
}

type searchView struct {
	plugin *Plugin
	win    *mygo.Window

	query          string
	category       engine.Category
	matchCase      bool
	matchWholeWord bool
	matchPath      bool
	useRegex       bool
	sortBy         engine.SortField
	sortDesc       bool
	items          []engine.SearchResult
	totalCount     int
	elapsed        time.Duration
	queryErr       string
	selected       int
	status         string
	search         ui.Handle
	list           ui.ListState
	focusSearch    bool

	closed             bool
	destroying         atomic.Bool
	searchGen          atomic.Uint64
	searchTimer        *time.Timer
	refreshTimer       *time.Timer
	lastRefreshAt      time.Time
	pendingResetScroll bool
	cancelPrev         context.CancelFunc

	pendingAction string
	pendingPath   string
}

func newSearchView(p *Plugin, cfg config.PureFindConfig, initialQuery string) *searchView {
	sortBy := parseSortConfig(cfg.SortBy)
	v := &searchView{
		plugin:      p,
		query:       strings.TrimSpace(initialQuery),
		category:    engine.CatAll,
		sortBy:      sortBy,
		sortDesc:    cfg.SortDesc,
		focusSearch: true,
	}
	v.list.Key = func(i int) any {
		if i >= 0 && i < len(v.items) {
			return findRowKey{vol: v.items[i].VolumeIdx, node: v.items[i].NodeIdx}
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
	platform.ApplyWin10HiddenTitleBarFrameFix(platform.HWND(win.NativeHandle()))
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
	if v.refreshTimer != nil {
		v.refreshTimer.Stop()
		v.refreshTimer = nil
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
	if v.refreshTimer != nil {
		v.refreshTimer.Stop()
		v.refreshTimer = nil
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
	if v.plugin == nil || v.plugin.headless() {
		v.runSearchSync()
		v.invalidate()
		return
	}
	const minRefreshInterval = 500 * time.Millisecond
	now := time.Now()
	elapsed := now.Sub(v.lastRefreshAt)
	if elapsed >= minRefreshInterval {
		if v.refreshTimer != nil {
			v.refreshTimer.Stop()
			v.refreshTimer = nil
		}
		v.lastRefreshAt = now
		v.pendingResetScroll = false
		v.scheduleSearch(true)
		return
	}
	if v.refreshTimer != nil {
		return
	}
	wait := minRefreshInterval - elapsed
	v.refreshTimer = time.AfterFunc(wait, func() {
		if v.closed {
			return
		}
		mygo.RunOnMain(func() {
			v.refreshTimer = nil
			if v.closed {
				return
			}
			v.lastRefreshAt = time.Now()
			v.pendingResetScroll = false
			v.scheduleSearch(true)
		})
	})
}

func (v *searchView) scheduleSearch(immediate bool) {
	if v.plugin == nil || v.plugin.headless() {
		v.runSearchSync()
		return
	}
	gen := v.searchGen.Add(1)
	if v.searchTimer != nil {
		v.searchTimer.Stop()
		v.searchTimer = nil
	}
	if immediate {
		v.runSearchAsync(gen)
		return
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

func (v *searchView) buildSearchRequest(cfg config.PureFindConfig) engine.SearchRequest {
	return engine.SearchRequest{
		Query:          v.query,
		Category:       v.category,
		ShowHidden:     cfg.ShowHidden,
		MatchCase:      v.matchCase,
		MatchWholeWord: v.matchWholeWord,
		MatchPath:      v.matchPath,
		UseRegex:       v.useRegex,
		SortBy:         v.sortBy,
		SortDesc:       v.sortDesc,
		MaxResults:     5000,
	}
}

func (v *searchView) toggleColumnSort(field engine.SortField, defaultDesc bool) {
	if v.sortBy == field {
		v.sortDesc = !v.sortDesc
	} else {
		v.sortBy = field
		v.sortDesc = defaultDesc
	}
	v.pendingResetScroll = true
	v.scheduleSearch(true)
	v.invalidate()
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
	resp := v.plugin.Search(ctx, v.buildSearchRequest(cfg))
	reset := v.pendingResetScroll
	v.pendingResetScroll = false
	v.applyResponse(resp, reset)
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

	req := v.buildSearchRequest(cfg)
	reset := v.pendingResetScroll
	v.pendingResetScroll = false
	go func() {
		resp := v.plugin.Search(ctx, req)
		if ctx.Err() != nil || v.closed || v.searchGen.Load() != gen {
			return
		}
		mygo.RunOnMain(func() {
			if v.closed || v.searchGen.Load() != gen {
				return
			}
			v.applyResponse(resp, reset)
			v.invalidate()
		})
	}()
}

func (v *searchView) applyResponse(resp engine.SearchResponse, resetScroll bool) {
	v.items = resp.Results
	v.totalCount = resp.TotalMatches
	v.elapsed = resp.Elapsed
	v.queryErr = resp.QueryError
	if len(v.items) == 0 {
		v.selected = -1
		return
	}
	if resetScroll {
		v.selected = 0
		v.list.ScrollTo(0, ui.Start)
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
	case "copy-name":
		name := filepath.Base(fullPath)
		if err := v.plugin.CopyPathToClipboard(name); err != nil {
			v.status = err.Error()
		} else {
			v.status = i18n.F("已复制名称: %s", "Copied name: %s", name)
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
			v.pendingResetScroll = true
			v.scheduleSearch(true)
			v.invalidate()
		} else {
			v.hideWindow()
		}
		return
	}

	if c.Shortcut(ui.Cmd, ui.KeyF) || c.Shortcut(ui.Cmd, ui.KeyL) || c.Shortcut(ui.Alt, ui.KeyD) {
		v.focusSearch = true
		v.invalidate()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyI) {
		v.matchCase = !v.matchCase
		v.pendingResetScroll = true
		v.scheduleSearch(true)
		v.invalidate()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyB) {
		v.matchWholeWord = !v.matchWholeWord
		v.pendingResetScroll = true
		v.scheduleSearch(true)
		v.invalidate()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyU) {
		v.matchPath = !v.matchPath
		v.pendingResetScroll = true
		v.scheduleSearch(true)
		v.invalidate()
		return
	}
	if c.Shortcut(ui.Cmd, ui.KeyR) {
		v.useRegex = !v.useRegex
		v.pendingResetScroll = true
		v.scheduleSearch(true)
		v.invalidate()
		return
	}
	if c.Shortcut(0, ui.KeyF5) {
		if v.plugin != nil {
			v.plugin.Reindex()
			v.status = i18n.S("正在刷新索引…", "Refreshing index…")
			v.invalidate()
		}
		return
	}
	switch {
	case c.Shortcut(ui.Cmd, ui.Key1):
		v.toggleColumnSort(engine.SortName, false)
		return
	case c.Shortcut(ui.Cmd, ui.Key2):
		v.toggleColumnSort(engine.SortPath, false)
		return
	case c.Shortcut(ui.Cmd, ui.Key3):
		v.toggleColumnSort(engine.SortExt, false)
		return
	case c.Shortcut(ui.Cmd, ui.Key4):
		v.toggleColumnSort(engine.SortSize, true)
		return
	case c.Shortcut(ui.Cmd, ui.Key5):
		v.toggleColumnSort(engine.SortModTime, true)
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
	case c.Shortcut(ui.Alt, ui.KeyEnter):
		v.pendingAction, v.pendingPath = "props", it.FullPath
		v.invalidate()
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
	modeLabel, modeFG, _ := engineModeBadge(st)

	ui.Column(c).Fill().Background(rootBg).Children(func() {
		pureui.WindowTitleBar(c, pal, pureui.IconSearch, pal.Accent, pal.AccentEnd,
			"PureFind", "", 40, func() {
				badgeBtn := ui.ButtonBase(c).Height(24).Padding(0, 8).Radius(6).Gap(6).AlignItems(ui.Center).
					Background(ui.Transparent).Label(modeLabel).
					Tooltip(i18n.S("点击进入 PureFind 索引设置", "Click to open PureFind index settings")).
					Transition(pureui.HoverTransition)
				if badgeBtn.Hovered() {
					badgeBtn.Background(pal.CardHover)
				}
				badgeBtn.Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(modeFG).Shrink(0)
					ui.Text(c, modeLabel).FontSize(11).FontWeight(500).SingleLine().TextColor(pal.TextSecondary)
				})
				badgeBtn.OnClick(func() {
					if v.plugin != nil && v.plugin.host != nil && !v.plugin.headless() {
						v.plugin.host.OpenSettings(PluginID)
					}
				})
			})

		// Top search field + inline Everything search option toggles + quiet stats
		ui.Row(c).Padding(6, 16, 8, 16).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
			borderCol := winUICardBorder(pal)
			if v.queryErr != "" {
				borderCol = pal.Danger
			} else if v.search.FocusWithin(c) {
				borderCol = pal.Accent
			}
			ui.Row(c).Grow(1).MinWidth(160).Height(38).Padding(0, 10, 0, 12).Gap(6).Radius(10).
				Background(pal.ControlBg).Border(1, borderCol).
				AlignItems(ui.Center).Transition(pureui.HoverTransition).Children(func() {
				ui.Icon(c, pureui.IconSearch).Size(15, 15).TextColor(pal.TextMuted).Shrink(0)
				field := ui.TextInputBase(c, &v.query).
					Placeholder(i18n.S(
						"搜索文件、size:>10m、dm:today 或 | …",
						"Search files, size:>10m, dm:today, or | …",
					)).
					Label(i18n.S("搜索", "Search")).
					Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
					Grow(1).MinWidth(80).Bind(&v.search)
				if v.focusSearch {
					v.search.Focus()
					v.focusSearch = false
				}
				if field.Changed() {
					v.status = ""
					v.pendingResetScroll = true
					v.scheduleSearch(false)
				}
				if field.Submitted() {
					if it, ok := v.selectedItem(); ok {
						v.pendingAction, v.pendingPath = "open", it.FullPath
						v.invalidate()
					}
				}
				if v.query != "" {
					if pureui.IconButton(c, pureui.IconXCircle, i18n.S("清空", "Clear"), i18n.S("清空搜索词 (Esc)", "Clear search (Esc)"), false, false, pal).
						Size(22, 22).Radius(5).Clicked() {
						v.query = ""
						v.focusSearch = true
						v.pendingResetScroll = true
						v.scheduleSearch(true)
						v.invalidate()
					}
				}

				v.renderSearchToggle(c, pal, "opt-case", "Aa", i18n.S("区分大小写", "Match Case"), i18n.S("区分大小写 (Ctrl+I)", "Match Case (Ctrl+I)"), v.matchCase, func() {
					v.matchCase = !v.matchCase
					v.pendingResetScroll = true
					v.scheduleSearch(true)
					v.invalidate()
				})
				v.renderSearchToggle(c, pal, "opt-word", "W", i18n.S("全字匹配", "Match Whole Word"), i18n.S("全字匹配 (Ctrl+B)", "Match Whole Word (Ctrl+B)"), v.matchWholeWord, func() {
					v.matchWholeWord = !v.matchWholeWord
					v.pendingResetScroll = true
					v.scheduleSearch(true)
					v.invalidate()
				})
				v.renderSearchToggle(c, pal, "opt-path", `\`, i18n.S("匹配路径", "Match Path"), i18n.S("匹配完整路径 (Ctrl+U)", "Match Full Path (Ctrl+U)"), v.matchPath, func() {
					v.matchPath = !v.matchPath
					v.pendingResetScroll = true
					v.scheduleSearch(true)
					v.invalidate()
				})
				v.renderSearchToggle(c, pal, "opt-regex", ".*", i18n.S("正则表达式", "Regex"), i18n.S("正则表达式 (Ctrl+R)", "Regular Expressions (Ctrl+R)"), v.useRegex, func() {
					v.useRegex = !v.useRegex
					v.pendingResetScroll = true
					v.scheduleSearch(true)
					v.invalidate()
				})

				ui.Box(c).Size(1, 14).Background(pal.Border).Margin(0, 2).Shrink(0)
				countText := formatStatsSummary(v.totalCount, v.elapsed, st)
				ui.Text(c, countText).FontSize(11).SingleLine().TextColor(pal.TextMuted).Shrink(0).
					ContentTransition(ui.ContentTransition{Numeric: true})
			})
		})

		// Icon-first category filter strip + Relevance reset & Reindex action
		pillCol := pal.Accent
		if pal.Dark {
			pillCol = pal.AccentHover
		}
		ui.Row(c).Padding(0, 16, 8, 16).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.Row(c).Padding(2).Gap(2).Radius(8).Background(pal.SidebarBg).
				Wrap().AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
				for _, tab := range searchCatTabs {
					tab := tab
					active := v.category == tab.cat
					lbl := tab.label()
					btn := ui.ButtonBase(c.Key(fmt.Sprintf("cat-%d", tab.cat))).
						Size(30, 26).Radius(6).Center().Shrink(0).
						Label(lbl).Tooltip(lbl).Transition(pureui.HoverTransition)
					bg := ui.Transparent
					fg := pal.TextMuted
					switch {
					case active:
						fg = pal.Text
					case btn.Pressed():
						bg = winUIActiveFill(pal)
						fg = pal.Text
					case btn.Hovered():
						bg = pal.CardHover
						fg = pal.TextSecondary
					}
					btn.Background(bg)
					btn.Children(func() {
						if active {
							ui.Box(c.Key("find-cat-bg")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(6).
								Background(winUIActiveFill(pal)).PassThrough().
								Transition(ui.ElementTransition{Match: findCatPill{}, Animation: &pureui.NavPillSpring})
						}
						ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().Gap(2).PassThrough().Children(func() {
							ui.Icon(c, tab.icon).Size(14, 14).TextColor(fg)
							ui.Box(c).Size(12, 3).Center().Children(func() {
								if active {
									ui.Box(c.Key("find-cat-bar")).Size(12, 3).Radius(1.5).Background(pillCol).
										Transition(ui.ElementTransition{Match: findCatBar{}, Animation: &pureui.NavPillSpring})
								}
							})
						})
					})
					btn.OnClick(func() {
						v.category = tab.cat
						v.pendingResetScroll = true
						v.scheduleSearch(true)
						v.invalidate()
					})
				}
			})
			ui.Spacer(c)

			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				relActive := v.sortBy == engine.SortRelevance
				relBtn := ui.ButtonBase(c.Key("sort-relevance")).Height(26).Padding(0, 8).Radius(6).Center().Shrink(0).
					Label(i18n.S("相关度", "Relevance")).
					Tooltip(i18n.S("按智能相关度排序", "Sort by smart relevance")).
					Transition(pureui.HoverTransition)
				relBg := ui.Transparent
				relFg := pal.TextMuted
				if relActive {
					relBg = winUIActiveFill(pal)
					relFg = pal.Text
				} else if relBtn.Pressed() {
					relBg = winUIActiveFill(pal)
					relFg = pal.Text
				} else if relBtn.Hovered() {
					relBg = pal.CardHover
					relFg = pal.TextSecondary
				}
				relBtn.Background(relBg)
				relBtn.Children(func() {
					ui.Text(c, i18n.S("相关度", "Relevance")).FontSize(11).FontWeight(500).SingleLine().TextColor(relFg)
				})
				relBtn.OnClick(func() {
					v.sortBy = engine.SortRelevance
					v.sortDesc = true
					v.pendingResetScroll = true
					v.scheduleSearch(true)
					v.invalidate()
				})

				pureui.IconButton(c, pureui.IconRefreshCw,
					i18n.S("刷新索引", "Refresh Index"),
					i18n.S("重新扫描文件索引 (F5)", "Refresh file index (F5)"),
					st.Indexing, false, pal).Size(26, 26).Radius(6).Shrink(0).OnClick(func() {
					if v.plugin != nil {
						v.plugin.Reindex()
						v.status = i18n.S("正在刷新索引…", "Refreshing index…")
						v.invalidate()
					}
				})
			})
		})

		// Virtualized Everything-style sortable table card
		listShellBg := pal.CardBg
		if !pal.Vibrant {
			listShellBg = pal.BgElevated
		}
		ui.Box(c).Grow(1).MinHeight(0).Padding(0, 16, 0, 16).Children(func() {
			ui.Column(c).Fill().Radius(10).Background(listShellBg).
				Border(1, winUICardBorder(pal)).Clip().Children(func() {
				v.renderTableHeader(c, pal)
				ui.Box(c).Height(1).FillWidth().Background(winUICardBorder(pal))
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

func (v *searchView) renderSearchToggle(c *ui.Context, pal pureui.Palette, key, glyph, label, tooltip string, active bool, onClick func()) {
	b := ui.ButtonBase(c.Key(key)).Height(22).MinWidth(24).Padding(0, 5).Radius(5).Center().Shrink(0).
		Label(label).Tooltip(tooltip).Transition(pureui.HoverTransition)
	bg := ui.Transparent
	fg := pal.TextMuted
	weight := 500
	switch {
	case active:
		bg = pal.AccentSoft
		fg = pal.Accent
		if pal.Dark {
			fg = pal.AccentHover
		}
		if b.Pressed() {
			bg = pal.Accent.Alpha(0.24)
		} else if b.Hovered() {
			bg = pal.Accent.Alpha(0.20)
		}
		weight = 600
	case b.Pressed():
		bg = winUIActiveFill(pal)
		fg = pal.Text
	case b.Hovered():
		bg = pal.CardHover
		fg = pal.TextSecondary
	}
	b.Background(bg)
	b.Children(func() {
		ui.Text(c, glyph).FontSize(10.5).FontWeight(weight).SingleLine().TextColor(fg)
	})
	b.OnClick(onClick)
}

func (v *searchView) renderTableHeader(c *ui.Context, pal pureui.Palette) {
	hdrBg := pal.SidebarBg
	if pal.Vibrant {
		hdrBg = ui.RGBA(255, 255, 255, 0.02)
		if !pal.Dark {
			hdrBg = ui.RGBA(24, 24, 27, 0.02)
		}
	}
	renderCol := func(key, title, tip string, field engine.SortField, defaultDesc bool, width float32, grow float32, minW float32, alignEnd bool) {
		active := v.sortBy == field
		b := ui.ButtonBase(c.Key(key)).Height(26).Padding(0, 4).Radius(5).AlignItems(ui.Center).Gap(3).
			Label(title).Tooltip(tip).Transition(pureui.HoverTransition)
		if width > 0 {
			b.Width(width).Shrink(0)
		} else {
			b.Grow(grow).MinWidth(minW).Shrink(1)
		}
		if alignEnd {
			b.Justify(ui.End)
		} else {
			b.Justify(ui.Start)
		}
		bg := ui.Transparent
		fg := pal.TextMuted
		weight := 500
		if active {
			fg = pal.Text
			weight = 600
		}
		if b.Pressed() {
			bg = pal.CardActive
			fg = pal.Text
		} else if b.Hovered() {
			bg = pal.CardHover
			fg = pal.Text
		}
		b.Background(bg)
		renderChevron := func() {
			ic := pureui.IconChevronUp
			if v.sortDesc {
				ic = pureui.IconChevronDown
			}
			ui.Box(c.Key("find-sort-chev")).Size(11, 11).Center().Shrink(0).
				Transition(ui.ElementTransition{
					Match:     findSortChev{},
					Enter:     &ui.Motion{Scale: 0.72},
					Exit:      &ui.Motion{Scale: 0.72},
					Animation: &findSortSpring,
				}).Children(func() {
				ui.Icon(c, ic).Size(11, 11).TextColor(pal.Accent)
			})
		}
		b.Children(func() {
			if alignEnd && active {
				renderChevron()
			}
			ui.Text(c, title).FontSize(11).FontWeight(weight).SingleLine().TextColor(fg)
			if !alignEnd && active {
				renderChevron()
			}
		})
		b.OnClick(func() {
			v.toggleColumnSort(field, defaultDesc)
		})
	}

	ui.Row(c).Height(28).Padding(0, 14, 0, 10).Gap(8).AlignItems(ui.Center).Background(hdrBg).FillWidth().Children(func() {
		// Align with row's leading 3px indicator + 20px icon box
		ui.Box(c).Width(29).Shrink(0)
		renderCol("col-name", i18n.S("名称", "Name"), i18n.S("按名称排序 (Ctrl+1)", "Sort by Name (Ctrl+1)"), engine.SortName, false, 0, 1, 140, false)
		renderCol("col-path", i18n.S("路径", "Path"), i18n.S("按路径排序 (Ctrl+2)", "Sort by Path (Ctrl+2)"), engine.SortPath, false, 0, 1, 120, false)
		renderCol("col-ext", i18n.S("类型", "Ext"), i18n.S("按扩展名排序 (Ctrl+3)", "Sort by Extension (Ctrl+3)"), engine.SortExt, false, 52, 0, 0, false)
		renderCol("col-size", i18n.S("大小", "Size"), i18n.S("按大小排序 (Ctrl+4)", "Sort by Size (Ctrl+4)"), engine.SortSize, true, 68, 0, 0, true)
		renderCol("col-mtime", i18n.S("修改时间", "Modified"), i18n.S("按修改时间排序 (Ctrl+5)", "Sort by Date Modified (Ctrl+5)"), engine.SortModTime, true, 110, 0, 0, true)
	})
}

func (v *searchView) renderEmpty(c *ui.Context, pal pureui.Palette, st engine.Stats) {
	title := i18n.S("输入关键词搜索", "Type to search")
	sub := i18n.F(
		"已索引 %d 个文件 · %d 个目录",
		"%d files · %d folders indexed",
		st.TotalFiles, st.TotalDirs,
	)
	if strings.TrimSpace(v.query) != "" {
		title = i18n.S("未找到匹配项", "No matching items")
		sub = i18n.S("缩短关键词或调整筛选条件", "Try shorter keywords or clear filters")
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

	selectedBg := winUIActiveFill(pal)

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

	var sizeText, timeText, extText string
	if it.IsDir {
		extText = i18n.S("文件夹", "Dir")
	} else {
		extText = strings.ToUpper(strings.TrimPrefix(filepath.Ext(it.Name), "."))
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

	r := ui.Box(c).Height(30).FillWidth().Radius(6).
		Tooltip(it.FullPath).Transition(pureui.HoverTransition)
	bg := ui.Transparent
	if !selected && r.Hovered() {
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
		if m.Item(i18n.S("复制文件名", "Copy Name")).Chosen() {
			v.pendingAction, v.pendingPath = "copy-name", it.FullPath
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
		if selected {
			ui.Box(c.Key("find-sel-bg")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(6).
				Background(selectedBg).PassThrough().
				Transition(ui.ElementTransition{Match: findSelBg{}, Animation: &pureui.NavPillSpring})
		}
		ui.Row(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Padding(0, 10, 0, 6).Gap(8).AlignItems(ui.Center).PassThrough().Children(func() {
			ui.Box(c).Size(3, 14).Shrink(0).Center().Children(func() {
				if selected {
					ui.Box(c.Key("find-sel-pill")).Size(3, 14).Radius(1.5).Background(pal.Accent).
						Transition(ui.ElementTransition{Match: findSelPill{}, Animation: &pureui.NavPillSpring})
				}
			})

			ui.Box(c).Size(20, 20).Radius(5).Background(pal.ControlBg).Center().Shrink(0).Children(func() {
				ui.Icon(c, categoryIcon(it.Category)).Size(12, 12).TextColor(categoryTint(it.Category, pal))
			})

			nameWeight := 500
			if selected {
				nameWeight = 600
			}
			ui.Text(c, it.Name).FontSize(12.5).FontWeight(nameWeight).SingleLine().Grow(1).MinWidth(140).Shrink(1).TextColor(pal.Text)
			ui.Text(c, it.Dir).FontSize(11).SingleLine().Grow(1).MinWidth(120).Shrink(1).TextColor(pal.TextMuted)
			ui.Text(c, extText).FontSize(10.5).SingleLine().Width(52).Shrink(0).TextColor(pal.TextMuted)
			ui.Text(c, sizeText).FontSize(11).SingleLine().Width(68).Shrink(0).TextAlign(ui.End).TextColor(pal.TextSecondary)
			ui.Text(c, timeText).FontSize(11).SingleLine().Width(110).Shrink(0).TextAlign(ui.End).TextColor(pal.TextMuted)
		})
	})
}

func (v *searchView) renderFooter(c *ui.Context, pal pureui.Palette) {
	hint := v.status
	hintCol := pal.TextMuted
	if v.queryErr != "" {
		hint = v.queryErr
		hintCol = pal.Danger
	} else if hint == "" {
		if it, ok := v.selectedItem(); ok {
			hint = it.FullPath
		} else {
			hint = i18n.S("语法: ext: · size:>10m · dm:today · a|b · !排除", "Syntax: ext: · size:>10m · dm:today · a|b · !exclude")
		}
	}
	rightHint := i18n.S("Enter 打开 · Ctrl+Enter 定位 · Alt+Enter 属性", "Enter Open · Ctrl+Enter Reveal · Alt+Enter Props")

	ui.Row(c).Padding(7, 16, 8, 16).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
		if v.queryErr != "" {
			ui.Box(c).Size(6, 6).Radius(3).Background(pal.Danger).Shrink(0)
		}
		ui.Text(c, hint).FontSize(10.5).SingleLine().Grow(1).MinWidth(0).Shrink(1).TextColor(hintCol)
		ui.Text(c, rightHint).FontSize(10.5).SingleLine().Shrink(0).TextColor(pal.TextMuted)
	})
}

func winUICardBorder(pal pureui.Palette) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			return ui.RGBA(0, 0, 0, 0.22)
		}
		return ui.RGBA(0, 0, 0, 0.36)
	}
	return ui.RGBA(0, 0, 0, 0.06)
}

func winUIActiveFill(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return ui.RGBA(255, 255, 255, 0.06)
	}
	if pal.Vibrant {
		return ui.RGBA(0, 0, 0, 0.045)
	}
	return ui.RGBA(0, 0, 0, 0.055)
}

func engineModeBadge(st engine.Stats) (label string, fg, bg ui.Color) {
	switch st.Mode {
	case engine.ModeService:
		return i18n.S("NTFS 服务", "NTFS Live"), ui.RGB(16, 185, 129), ui.RGBA(16, 185, 129, 0.14)
	case engine.ModeDirectNTFS:
		return i18n.S("NTFS 直连", "Direct NTFS"), ui.RGB(59, 130, 246), ui.RGBA(59, 130, 246, 0.14)
	case engine.ModeHelper:
		return i18n.S("提权 NTFS", "Helper NTFS"), ui.RGB(59, 130, 246), ui.RGBA(59, 130, 246, 0.14)
	default:
		return i18n.S("用户目录", "User Folders"), ui.RGB(245, 158, 11), ui.RGBA(245, 158, 11, 0.14)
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

func parseSortConfig(s string) engine.SortField {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "name":
		return engine.SortName
	case "path":
		return engine.SortPath
	case "ext":
		return engine.SortExt
	case "size":
		return engine.SortSize
	case "mtime":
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
