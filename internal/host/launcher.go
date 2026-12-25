package host

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

const (
	launcherWidth  = 640
	launcherHeight = 460
)

// LauncherItem represents one ranked actionable entry displayed in the global plugin launcher.
type LauncherItem struct {
	ID       string
	PluginID string
	Title    string
	Subtitle string
	Badge      string
	Shortcut   string
	Icon       *ui.SVG
	IconBitmap *ui.Bitmap
	Score      int
	IsMatch    bool
	Actions    []purekit.MatchAction
	Run        func(context.Context) error
}

type rankedLauncherItem struct {
	item  LauncherItem
	order int
}

func (a *App) launcherOpen() bool {
	if a.headless {
		return a.launcherView != nil && !a.launcherView.closed
	}
	return a.launcherWin != nil && !a.launcherWin.IsDestroyed() && a.launcherWin.IsVisible() &&
		a.launcherView != nil && !a.launcherView.closed
}

// ToggleLauncher opens the global plugin launcher, or closes it if already open.
func (a *App) ToggleLauncher() {
	if a.launcherOpen() {
		a.closeLauncher()
		return
	}
	a.ShowLauncher()
}

func (a *App) closeLauncher() {
	if a.launcherView != nil {
		a.launcherView.closeWindow()
	} else if a.launcherWin != nil && !a.launcherWin.IsDestroyed() {
		if !a.headless {
			a.launcherWin.Hide()
			a.NotifyWindowClosed()
			a.scheduleLauncherIdleRelease()
		}
	}
}

func (a *App) cancelLauncherIdleRelease() {
	a.launcherIdleMu.Lock()
	if a.launcherIdleTimer != nil {
		a.launcherIdleTimer.Stop()
		a.launcherIdleTimer = nil
	}
	a.launcherIdleMu.Unlock()
}

func (a *App) scheduleLauncherIdleRelease() {
	if a.headless || a.shuttingDown.Load() {
		return
	}
	a.launcherIdleMu.Lock()
	if a.launcherIdleTimer != nil {
		a.launcherIdleTimer.Stop()
	}
	a.launcherIdleTimer = time.AfterFunc(120*time.Second, func() {
		if a.headless || a.shuttingDown.Load() {
			return
		}
		mygo.RunOnMain(func() {
			if a.shuttingDown.Load() || a.launcherWin == nil || a.launcherWin.IsDestroyed() || a.launcherWin.IsVisible() || a.launcherView != nil {
				return
			}
			w := a.launcherWin
			a.launcherWin = nil
			w.Close()
		})
	})
	a.launcherIdleMu.Unlock()
}

// ShowLauncher captures current context (Explorer selection + clipboard + active app)
// and opens the frameless floating launcher panel.
func (a *App) ShowLauncher() {
	a.cancelLauncherIdleRelease()
	if !a.HostConfig().Launcher.Enabled {
		if a.log != nil {
			a.log.Infof("快捷启动器已在设置中禁用")
		}
		return
	}
	if a.headless {
		if a.launcherOpen() {
			return
		}
		ctx := a.captureLauncherContext()
		a.launcherView = newLauncherView(a, ctx)
		return
	}
	if a.launcherOpen() {
		a.launcherWin.Show()
		_ = platform.FocusWindow(platform.HWND(a.launcherWin.NativeHandle()))
		a.launcherWin.Focus()
		a.launcherWin.Invalidate()
		return
	}

	// Capture foreground hints synchronously (sub-ms User32/Kernel32 calls) before
	// ShowLauncher steals focus, then fetch slow COM/clipboard context asynchronously.
	prevFG := platform.ForegroundWindow()
	wasExplorer := prevFG != 0 && platform.IsExplorerForeground()
	var ctx purekit.MatchContext
	if a.launcherCtxProvider != nil {
		ctx = a.launcherCtxProvider()
	} else {
		ctx = purekit.MatchContext{ActiveApp: platform.ForegroundProcessName()}
	}

	lv := newLauncherView(a, ctx)
	lv.playEnter = true
	a.launcherView = lv
	if a.apps != nil && !isIsolatedTestInstance() {
		a.apps.EnsureFresh()
	}

	win := a.launcherWin
	if win == nil || win.IsDestroyed() {
		win = mygo.NewWindow(mygo.WindowOptions{
			Title:             i18n.S("PureUtils 快捷启动器", "PureUtils Launcher"),
			Width:             launcherWidth,
			Height:            launcherHeight,
			Hidden:            true,
			Frameless:         true,
			Transparent:       true,
			Panel:             true,
			AlwaysOnTop:       true,
			SkipTaskbar:       true,
			DisableResize:     true,
			DisableMinimize:   true,
			DisableMaximize:   true,
			DisableFullScreen: true,
			Vibrancy:          mygo.VibrancyMica,
			CornerRadius:      8,
			BackgroundColor:   "#00000000",
			Content: ui.View(func(c *ui.Context) {
				if cur := a.launcherView; cur != nil && !cur.closed {
					cur.view(c)
				}
			}),
		})
		_ = win.SetIcon(iconPNG)
		win.OnBlur(func() {
			if cur := a.launcherView; cur != nil && !cur.closed && !cur.executing {
				cur.closeWindow()
			}
		})
		win.OnClose(func(_ *mygo.CloseEvent) {
			if cur := a.launcherView; cur != nil {
				cur.closed = true
				a.launcherView = nil
			}
			if a.launcherWin == win {
				a.launcherWin = nil
			}
			a.NotifyWindowClosed()
		})
		a.launcherWin = win
	}

	lv.win = win
	placeLauncherWindow(win, launcherWidth, launcherHeight)
	win.Show()
	_ = platform.FocusWindow(platform.HWND(win.NativeHandle()))
	win.Focus()
	win.Invalidate()

	if a.launcherCtxProvider == nil && !a.shuttingDown.Load() {
		clipSvc := a.clip
		go func() {
			var files []string
			if wasExplorer {
				c, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
				files, _ = platform.ExplorerSelectedFilesForWindow(c, prevFG)
				cancel()
			}
			var clipContent *core.ClipboardContent
			if clipSvc != nil {
				if cc, err := clipSvc.Read(); err == nil && cc != nil && !cc.IsEmpty() {
					clipContent = cc
				}
			}
			if len(files) == 0 && (clipContent == nil || clipContent.IsEmpty()) {
				return
			}
			mygo.RunOnMain(func() {
				if a.launcherView == lv {
					lv.mergeAsyncContext(files, clipContent)
				}
			})
		}()
	}
}

func placeLauncherWindow(win *mygo.Window, w, h int) {
	if win == nil {
		return
	}
	p := mygo.Screen.CursorScreenPoint()
	d := mygo.Screen.DisplayNearestPoint(p)
	wa := d.WorkArea
	x := wa.X + (wa.Width-w)/2
	y := wa.Y + wa.Height/5
	x = clampInt(x, wa.X+8, wa.X+wa.Width-w-8)
	y = clampInt(y, wa.Y+8, wa.Y+wa.Height-h-8)
	win.SetBounds(mygo.Rectangle{X: x, Y: y, Width: w, Height: h})
}

func (a *App) captureLauncherContext() purekit.MatchContext {
	if a.launcherCtxProvider != nil {
		return a.launcherCtxProvider()
	}
	var ctx purekit.MatchContext
	if !a.headless {
		if files, err := platform.ExplorerSelectedFiles(); err == nil && len(files) > 0 {
			ctx.SelectedFiles = files
		}
		ctx.ActiveApp = platform.ForegroundProcessName()
	}
	if a.clip != nil {
		if c, err := a.clip.Read(); err == nil && c != nil && !c.IsEmpty() {
			ctx.Clipboard = c
		}
	}
	return ctx
}

// QueryLauncher queries all active plugins' Matchers (including AsyncMatchers)
// and Features (plus host built-ins) and returns deduplicated, ranked results
// capped by HostConfig.Launcher.MaxResults.
func (a *App) QueryLauncher(ctx purekit.MatchContext) []LauncherItem {
	return a.queryLauncherMerged(ctx, true, nil)
}

func appendLauncherMatchResults(candidates []rankedLauncherItem, seq int, q string, pathQuery bool, results []purekit.MatchResult) ([]rankedLauncherItem, int) {
	for _, res := range results {
		if res.Execute == nil {
			continue
		}
		score := res.Score
		if q != "" && !res.PreScored {
			baseSub := ""
			if res.Subtitle != "" {
				baseSub = filepath.Base(res.Subtitle)
			}
			txtScore := scoreFeatureQuery(q, []string{res.Title}, baseSub, res.Badge, res.PluginID, res.FeatureID)
			if res.PluginID != "pureclip" && !pathQuery && txtScore == 0 {
				continue
			}
			if txtScore > 0 {
				score += txtScore / 5
			}
		}
		icon := res.Icon
		if icon == nil {
			icon = pureui.IconSearch
		}
		candidates = append(candidates, rankedLauncherItem{
			order: seq,
			item: LauncherItem{
				ID:       res.FeatureID,
				PluginID: res.PluginID,
				Title:    res.Title,
				Subtitle: res.Subtitle,
				Badge:    res.Badge,
				Shortcut: res.Shortcut,
				Icon:     icon,
				Score:    score,
				IsMatch:  true,
				Actions:  res.Actions,
				Run:      res.Execute,
			},
		})
		seq++
	}
	return candidates, seq
}

func (a *App) collectAsyncMatchers() []purekit.AsyncMatcher {
	var out []purekit.AsyncMatcher
	for _, p := range a.snapshotPlugins() {
		for _, m := range p.Matchers() {
			if am, ok := m.(purekit.AsyncMatcher); ok {
				out = append(out, am)
			}
		}
	}
	return out
}

func (a *App) queryLauncherMerged(ctx purekit.MatchContext, includeAsync bool, extraAsync []purekit.MatchResult) []LauncherItem {
	maxResults := a.HostConfig().Launcher.MaxResults
	if maxResults <= 0 {
		maxResults = 12
	}
	if maxResults > 50 {
		maxResults = 50
	}

	q := strings.TrimSpace(ctx.Query)
	pathQuery := looksLikePath(q)
	candidates := make([]rankedLauncherItem, 0, 24)
	seq := 0

	plugins := a.snapshotPlugins()

	// 1. Query plugin Matchers (deferring AsyncMatcher when rendering GUI interactively).
	for _, p := range plugins {
		for _, m := range p.Matchers() {
			if am, isAsync := m.(purekit.AsyncMatcher); isAsync {
				if includeAsync {
					candidates, seq = appendLauncherMatchResults(candidates, seq, q, pathQuery, am.MatchAsync(context.Background(), ctx))
				}
				continue
			}
			candidates, seq = appendLauncherMatchResults(candidates, seq, q, pathQuery, m.Match(ctx))
		}
	}
	if len(extraAsync) > 0 {
		candidates, seq = appendLauncherMatchResults(candidates, seq, q, pathQuery, extraAsync)
	}

	// 1b. Query installed desktop & Microsoft Store (UWP) apps.
	if q != "" && a.apps != nil {
		for _, appItem := range a.apps.Search(q, maxResults) {
			candidates = append(candidates, rankedLauncherItem{
				order: seq,
				item:  appItem,
			})
			seq++
		}
	}

	// 2. Collect plugin Features.
	for _, p := range plugins {
		info := p.Info()
		for _, feat := range p.Features() {
			if feat.Run == nil {
				continue
			}
			f := feat
			badge := f.Badge
			if badge == "" {
				badge = info.Name
			}
			pluginID := f.PluginID
			if pluginID == "" {
				pluginID = info.ID
			}
			score := 50
			if q != "" {
				fields := append([]string{f.Title}, f.Keywords...)
				score = scoreFeatureQuery(q, fields, f.Subtitle, badge, pluginID)
				if score == 0 {
					continue
				}
			}
			icon := f.Icon
			if icon == nil {
				icon = pureui.IconSliders
			}
			in := purekit.ActionInput{
				Query:     q,
				Text:      q,
				Files:     ctx.SelectedFiles,
				Source:    "launcher",
				Clipboard: ctx.Clipboard,
			}
			candidates = append(candidates, rankedLauncherItem{
				order: seq,
				item: LauncherItem{
					ID:       f.ID,
					PluginID: pluginID,
					Title:    f.Title,
					Subtitle: f.Subtitle,
					Badge:    badge,
					Shortcut: f.Shortcut,
					Icon:     icon,
					Score:    score,
					Run: func(runCtx context.Context) error {
						return f.Run(runCtx, in)
					},
				},
			})
			seq++
		}
	}

	// 3. Collect host built-in features.
	for _, hf := range a.hostFeatures() {
		f := hf
		score := 30
		if q != "" {
			fields := append([]string{f.Title}, f.Keywords...)
			score = scoreFeatureQuery(q, fields, f.Subtitle, f.Badge, f.PluginID)
			if score == 0 {
				continue
			}
		}
		candidates = append(candidates, rankedLauncherItem{
			order: seq,
			item: LauncherItem{
				ID:       f.ID,
				PluginID: f.PluginID,
				Title:    f.Title,
				Subtitle: f.Subtitle,
				Badge:    f.Badge,
				Shortcut: f.Shortcut,
				Icon:     f.Icon,
				Score:    score,
				Run: func(runCtx context.Context) error {
					return f.Run(runCtx, purekit.ActionInput{Query: q, Source: "launcher"})
				},
			},
		})
		seq++
	}

	// 4. Deduplicate keeping highest-scoring entry.
	deduped := make([]rankedLauncherItem, 0, len(candidates))
	seen := make(map[string]int, len(candidates))
	for _, cand := range candidates {
		key := strings.ToLower(cand.item.PluginID + "|" + cand.item.ID + "|" + cand.item.Title)
		if prevIdx, exists := seen[key]; exists {
			if cand.item.Score > deduped[prevIdx].item.Score ||
				(cand.item.Score == deduped[prevIdx].item.Score && cand.item.IsMatch && !deduped[prevIdx].item.IsMatch) {
				deduped[prevIdx] = cand
			}
			continue
		}
		seen[key] = len(deduped)
		deduped = append(deduped, cand)
	}

	// 5. Sort descending by Score, IsMatch, then deterministic order.
	sort.Slice(deduped, func(i, j int) bool {
		if deduped[i].item.Score != deduped[j].item.Score {
			return deduped[i].item.Score > deduped[j].item.Score
		}
		if deduped[i].item.IsMatch != deduped[j].item.IsMatch {
			return deduped[i].item.IsMatch
		}
		return deduped[i].order < deduped[j].order
	})

	if len(deduped) > maxResults {
		deduped = deduped[:maxResults]
	}
	out := make([]LauncherItem, len(deduped))
	for i := range deduped {
		out[i] = deduped[i].item
	}
	return out
}

func (a *App) hostFeatures() []purekit.Feature {
	return []purekit.Feature{
		{
			ID:       "host.settings",
			PluginID: "host",
			Title:    i18n.S("打开 PureUtils 设置", "Open PureUtils Settings"),
			Subtitle: i18n.S("管理外观、快捷键与插件设置", "Manage appearance, hotkeys, and plugin settings"),
			Keywords: []string{"settings", "config", "preference", "设置", "配置", "快捷键"},
			Command:  core.CmdShowSettings,
			Badge:    "PureUtils",
			Icon:     pureui.IconSettings,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				a.OpenSettings("")
				return nil
			},
		},
		{
			ID:       "host.onboarding",
			PluginID: "host",
			Title:    i18n.S("首次使用引导", "Open Setup Guide"),
			Subtitle: i18n.S("权限、服务与右键集成", "Privileges, services & shell setup"),
			Keywords: []string{"onboarding", "setup", "guide", "wizard", "first", "引导", "向导", "初始化", "组件"},
			Command:  core.CmdShowOnboarding,
			Badge:    "PureUtils",
			Icon:     pureui.IconCompass,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				a.ExecuteCommand(core.CmdShowOnboarding)
				return nil
			},
		},
		{
			ID:       "host.check_update",
			PluginID: "host",
			Title:    i18n.S("检查软件更新", "Check for Updates"),
			Subtitle: i18n.S("检查并下载最新版本", "Check & install updates"),
			Keywords: []string{"update", "upgrade", "version", "check", "更新", "升级", "版本", "检查更新"},
			Command:  core.CmdCheckUpdate,
			Badge:    "PureUtils",
			Icon:     pureui.IconDownload,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				a.ExecuteCommand(core.CmdCheckUpdate)
				return nil
			},
		},
		{
			ID:       "host.exit",
			PluginID: "host",
			Title:    i18n.S("退出 PureUtils", "Quit PureUtils"),
			Subtitle: i18n.S("关闭后台驻留与全部插件", "Quit background tray and all plugins"),
			Keywords: []string{"exit", "quit", "退出", "关闭"},
			Command:  core.CmdExit,
			Badge:    "PureUtils",
			Icon:     pureui.IconClose,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				a.Quit()
				return nil
			},
		},
	}
}

func looksLikePath(q string) bool {
	return strings.ContainsAny(q, `\/:`) || strings.HasPrefix(q, ".")
}

func scoreFeatureQuery(query string, primaryFields []string, secondaryFields ...string) int {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return 0
	}
	total := 0
	minTokenScore := 1000
	for _, tok := range tokens {
		best := 0
		for _, raw := range primaryFields {
			f := strings.ToLower(strings.TrimSpace(raw))
			if f == "" {
				continue
			}
			var s int
			switch {
			case f == tok:
				s = 120
			case strings.HasPrefix(f, tok):
				s = 100
			case strings.Contains(f, tok):
				s = 85
			case isRuneSubsequence(tok, f):
				s = 45
			}
			if s > best {
				best = s
			}
		}
		for _, raw := range secondaryFields {
			f := strings.ToLower(strings.TrimSpace(raw))
			if f != "" && strings.Contains(f, tok) && best < 65 {
				best = 65
			}
		}
		if best == 0 {
			return 0
		}
		total += best
		if best < minTokenScore {
			minTokenScore = best
		}
	}
	if len(tokens) == 1 {
		return total
	}
	return (minTokenScore + total/len(tokens)) / 2
}

func isRuneSubsequence(needle, haystack string) bool {
	if needle == "" {
		return false
	}
	nr := []rune(needle)
	ni := 0
	for _, hr := range haystack {
		if unicode.ToLower(hr) == unicode.ToLower(nr[ni]) {
			ni++
			if ni == len(nr) {
				return true
			}
		}
	}
	return false
}

type launcherView struct {
	app        *App
	win        *mygo.Window
	closed     bool
	executing  bool
	ctxCleared bool

	ctx      purekit.MatchContext
	query    string
	items    []LauncherItem
	selected int

	menuOpen     bool
	menuSelected int
	menuItemID   string

	search    ui.Handle
	list      ui.ListState
	needFocus bool

	playEnter    bool
	enterStarted bool

	asyncGen         atomic.Uint64
	asyncTimer       *time.Timer
	asyncCancel      context.CancelFunc
	lastAsyncResults []purekit.MatchResult
}

type (
	launcherSelPill   struct{}
	launcherSelBg     struct{}
	launcherMenuSelBg struct{}
)

func newLauncherView(a *App, ctx purekit.MatchContext) *launcherView {
	l := &launcherView{
		app:       a,
		ctx:       ctx,
		needFocus: true,
	}
	l.refresh()
	return l
}

func (l *launcherView) cancelAsync() {
	l.asyncGen.Add(1)
	if l.asyncTimer != nil {
		l.asyncTimer.Stop()
		l.asyncTimer = nil
	}
	if l.asyncCancel != nil {
		l.asyncCancel()
		l.asyncCancel = nil
	}
}

func (l *launcherView) refresh() {
	l.menuOpen = false
	l.menuItemID = ""
	l.menuSelected = 0
	l.lastAsyncResults = nil
	l.ctx.Query = l.query
	if l.app == nil || l.app.headless {
		if l.app != nil {
			l.items = l.app.queryLauncherMerged(l.ctx, true, nil)
		} else {
			l.items = nil
		}
		if len(l.items) == 0 {
			l.selected = -1
		} else {
			l.selected = 0
		}
		return
	}

	l.items = l.app.queryLauncherMerged(l.ctx, false, nil)
	if len(l.items) == 0 {
		l.selected = -1
	} else {
		l.selected = 0
	}

	l.cancelAsync()
	if strings.TrimSpace(l.query) == "" {
		return
	}
	asyncMatchers := l.app.collectAsyncMatchers()
	if len(asyncMatchers) == 0 {
		return
	}
	gen := l.asyncGen.Load()
	l.asyncTimer = time.AfterFunc(35*time.Millisecond, func() {
		if l.closed || l.asyncGen.Load() != gen {
			return
		}
		mygo.RunOnMain(func() {
			l.startAsyncQuery(gen)
		})
	})
}

func (l *launcherView) startAsyncQuery(gen uint64) {
	if l.closed || l.asyncGen.Load() != gen || l.app == nil {
		return
	}
	asyncMatchers := l.app.collectAsyncMatchers()
	if len(asyncMatchers) == 0 {
		return
	}
	if l.asyncCancel != nil {
		l.asyncCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	l.asyncCancel = cancel
	mc := l.ctx

	go func() {
		defer cancel()
		var results []purekit.MatchResult
		for _, am := range asyncMatchers {
			if ctx.Err() != nil {
				break
			}
			results = append(results, am.MatchAsync(ctx, mc)...)
		}
		if ctx.Err() != nil || l.closed || l.asyncGen.Load() != gen {
			return
		}
		mygo.RunOnMain(func() {
			if l.closed || l.asyncGen.Load() != gen || l.app == nil {
				return
			}
			l.lastAsyncResults = results
			l.items = l.app.queryLauncherMerged(l.ctx, false, results)
			if len(l.items) == 0 {
				l.selected = -1
				l.menuOpen = false
				l.menuItemID = ""
			} else if l.selected < 0 || l.selected >= len(l.items) {
				l.selected = 0
				l.menuOpen = false
				l.menuItemID = ""
			} else if l.menuOpen && l.items[l.selected].ID != l.menuItemID {
				l.menuOpen = false
				l.menuItemID = ""
			}
			l.invalidate()
		})
	}()
}

func (l *launcherView) clearContext() {
	l.ctxCleared = true
	l.ctx.SelectedFiles = nil
	l.ctx.Clipboard = nil
	l.needFocus = true
	l.refresh()
	l.invalidate()
}

func (l *launcherView) mergeAsyncContext(files []string, clip *core.ClipboardContent) {
	if l == nil || l.closed || l.ctxCleared {
		return
	}
	if len(files) == 0 && (clip == nil || clip.IsEmpty()) {
		return
	}
	if len(files) > 0 {
		l.ctx.SelectedFiles = files
	}
	if clip != nil && !clip.IsEmpty() {
		l.ctx.Clipboard = clip
	}
	l.refresh()
	l.invalidate()
}

func (l *launcherView) moveSelection(delta int) {
	if len(l.items) == 0 {
		return
	}
	next := l.selected + delta
	if next < 0 {
		next = len(l.items) - 1
	} else if next >= len(l.items) {
		next = 0
	}
	l.selected = next
	l.list.ScrollTo(next, ui.Center)
	l.invalidate()
}

func (l *launcherView) execute(idx int) {
	if l.closed || idx < 0 || idx >= len(l.items) {
		return
	}
	l.runAndClose(l.items[idx].Run)
}

func (l *launcherView) runAndClose(run func(context.Context) error) {
	if l.closed {
		return
	}
	l.executing = true
	l.menuOpen = false
	l.menuItemID = ""
	l.closeWindow()
	if run == nil {
		return
	}
	if l.app == nil || l.app.headless {
		_ = run(context.Background())
		return
	}
	mygo.RunOnMain(func() {
		_ = run(context.Background())
	})
}

func (l *launcherView) selectedActions() []purekit.MatchAction {
	if l.selected < 0 || l.selected >= len(l.items) {
		return nil
	}
	return l.items[l.selected].Actions
}

func firstSelectableAction(actions []purekit.MatchAction) int {
	for i, a := range actions {
		if !a.Separator && a.Execute != nil {
			return i
		}
	}
	return -1
}

func (l *launcherView) openActionMenu(idx int) bool {
	if l.closed || idx < 0 || idx >= len(l.items) {
		return false
	}
	first := firstSelectableAction(l.items[idx].Actions)
	if first < 0 {
		return false
	}
	l.selected = idx
	l.menuOpen = true
	l.menuSelected = first
	l.menuItemID = l.items[idx].ID
	l.invalidate()
	return true
}

func (l *launcherView) closeActionMenu() {
	if !l.menuOpen {
		return
	}
	l.menuOpen = false
	l.menuItemID = ""
	l.menuSelected = 0
	l.needFocus = true
	l.invalidate()
}

func (l *launcherView) moveActionMenuSelection(delta int) {
	actions := l.selectedActions()
	if len(actions) == 0 {
		return
	}
	n := len(actions)
	cur := l.menuSelected
	if cur < 0 || cur >= n {
		cur = firstSelectableAction(actions)
		if cur < 0 {
			return
		}
		l.menuSelected = cur
		l.invalidate()
		return
	}
	for step := 1; step <= n; step++ {
		next := (cur + delta*step) % n
		if next < 0 {
			next += n
		}
		if !actions[next].Separator && actions[next].Execute != nil {
			l.menuSelected = next
			l.invalidate()
			return
		}
	}
}

func (l *launcherView) executeActionMenu(actionIdx int) bool {
	actions := l.selectedActions()
	if l.closed || actionIdx < 0 || actionIdx >= len(actions) {
		return false
	}
	act := actions[actionIdx]
	if act.Separator || act.Execute == nil {
		return false
	}
	l.runAndClose(act.Execute)
	return true
}

func (l *launcherView) executeItemAction(itemIdx int, actionID string) bool {
	if l.closed || itemIdx < 0 || itemIdx >= len(l.items) {
		return false
	}
	for _, act := range l.items[itemIdx].Actions {
		if !act.Separator && act.ID == actionID && act.Execute != nil {
			l.runAndClose(act.Execute)
			return true
		}
	}
	return false
}

func (l *launcherView) closeWindow() {
	if l.closed {
		return
	}
	l.closed = true
	l.menuOpen = false
	l.menuItemID = ""
	l.cancelAsync()
	if l.app != nil && l.app.launcherView == l {
		l.app.launcherView = nil
	}
	win := l.win
	l.win = nil
	if win == nil {
		return
	}
	if l.app == nil {
		win.Close()
		return
	}
	if l.app.headless {
		return
	}
	if !win.IsDestroyed() {
		win.Hide()
	}
	l.app.NotifyWindowClosed()
	l.app.scheduleLauncherIdleRelease()
}

func (l *launcherView) invalidate() {
	if l.win != nil {
		l.win.Invalidate()
	}
}

func (l *launcherView) refreshAppsAndInvalidate() {
	if l == nil || l.closed || l.app == nil {
		return
	}
	if strings.TrimSpace(l.query) != "" {
		// Refresh cached items/icon bitmaps without cancelling an active async file query.
		selectedID := ""
		if l.selected >= 0 && l.selected < len(l.items) {
			selectedID = l.items[l.selected].ID
		}
		l.items = l.app.queryLauncherMerged(l.ctx, l.app.headless, l.lastAsyncResults)
		if l.menuOpen && (l.selected < 0 || l.selected >= len(l.items) || l.items[l.selected].ID != l.menuItemID) {
			l.menuOpen = false
			l.menuItemID = ""
		} else if selectedID != "" {
			for i := range l.items {
				if l.items[i].ID == selectedID {
					l.selected = i
					break
				}
			}
		}
		if len(l.items) == 0 {
			l.selected = -1
		} else if l.selected < 0 || l.selected >= len(l.items) {
			l.selected = 0
		}
	}
	l.invalidate()
}

func (l *launcherView) hasContext() bool {
	return len(l.ctx.SelectedFiles) > 0 || (l.ctx.Clipboard != nil && !l.ctx.Clipboard.IsEmpty())
}

func (l *launcherView) view(c *ui.Context) {
	pal := pureui.ApplyTheme(c)

	if l.menuOpen {
		switch {
		case c.Shortcut(0, ui.KeyEscape), c.Shortcut(ui.Alt, ui.KeyEnter):
			l.closeActionMenu()
		case c.Shortcut(0, ui.KeyUp):
			l.moveActionMenuSelection(-1)
		case c.Shortcut(0, ui.KeyDown):
			l.moveActionMenuSelection(1)
		case c.Shortcut(0, ui.KeyEnter):
			l.executeActionMenu(l.menuSelected)
			return
		}
	} else {
		if c.Shortcut(0, ui.KeyEscape) {
			if l.query != "" {
				l.query = ""
				l.refresh()
				l.needFocus = true
				l.invalidate()
			} else {
				l.closeWindow()
				return
			}
		}
		altEnter := c.Shortcut(ui.Alt, ui.KeyEnter)
		ctrlEnter := c.Shortcut(ui.Cmd, ui.KeyEnter)
		ctrlShiftC := c.Shortcut(ui.Cmd|ui.Shift, ui.KeyC)
		switch {
		case altEnter:
			l.openActionMenu(l.selected)
		case ctrlEnter:
			if l.executeItemAction(l.selected, "reveal") {
				return
			}
		case ctrlShiftC:
			if l.executeItemAction(l.selected, "copy-path") {
				return
			}
		}
		if !l.menuOpen {
			if c.Shortcut(0, ui.KeyUp) {
				l.moveSelection(-1)
			}
			if c.Shortcut(0, ui.KeyDown) {
				l.moveSelection(1)
			}
			quickKeys := [...]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
			for i, key := range quickKeys {
				if i < len(l.items) && c.Shortcut(ui.Cmd, key) {
					l.execute(i)
					return
				}
			}
		}
	}

	shellRadius := float32(14)
	shellBg := pal.BgElevated
	if pal.Vibrant {
		shellRadius = 8
		shellBg = ui.Transparent
	}

	headerBg := pal.BgElevated
	if pal.Vibrant {
		headerBg = ui.Transparent
	}

	shell := ui.Column(c.Key("launcher-shell")).Fill().Radius(shellRadius).Background(shellBg).
		Border(1, pal.BorderStrong).InsetShadow(0, 1, 0, 0, pal.Specular).Clip()
	if p := hostEnterProgress(shell, l.playEnter, hostPanelSpring, &l.enterStarted); p < 0.999 {
		scale := 0.982 + 0.018*p
		shell.Opacity(p).Translate(0, -10*(1-p)).Scale(scale, scale)
	}
	shell.Children(func() {
		// Seamless command search header
		ui.Row(c).Height(54).Padding(10, 16).Gap(10).AlignItems(ui.Center).
			Background(headerBg).DragWindow().Children(func() {
			ui.Icon(c, pureui.IconSearch).Size(16, 16).TextColor(pal.TextMuted).Shrink(0)
			field := ui.TextInputBase(c, &l.query).
				Placeholder(i18n.S("搜索应用、文件或命令…", "Search apps, files, or actions…")).
				Label(i18n.S("搜索", "Search")).
				Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
				Grow(1).MinWidth(120).Bind(&l.search).
				OnTextKey(func(k ui.TextKey) bool {
					if !l.menuOpen && k.Mods == (ui.Cmd|ui.Shift) && k.Key == ui.KeyC {
						return l.executeItemAction(l.selected, "copy-path")
					}
					return false
				})
			if l.needFocus {
				l.search.Focus()
				l.needFocus = false
			}
			if field.Changed() {
				l.refresh()
			}
			if field.Submitted() {
				if l.menuOpen {
					l.executeActionMenu(l.menuSelected)
				} else {
					l.execute(l.selected)
				}
				return
			}
			if l.query != "" {
				if pureui.IconButton(c.Key("launcher-clear-query"), pureui.IconXCircle, i18n.S("清空搜索", "Clear search"), i18n.S("清空搜索内容", "Clear search query"), false, false, pal).
					Size(24, 24).Radius(6).Transition(hostInlineFadeTransition).Clicked() {
					l.query = ""
					l.refresh()
					l.search.Focus()
					l.invalidate()
				}
			}
			ui.Text(c, "Esc").FontSize(10.5).FontWeight(500).SingleLine().TextColor(pal.TextMuted).Shrink(0)
		})

		ui.Box(c).Height(1).FillWidth().Background(pal.Border)

		// Contextual ribbon when Explorer files or clipboard items are attached
		if l.hasContext() {
			ui.Column(c.Key("launcher-ctx")).Transition(hostRibbonTransition).Children(func() {
				l.contextRibbon(c, pal)
				ui.Box(c).Height(1).FillWidth().Background(pal.Border)
			})
		}

		// Results list
		ui.Column(c).Grow(1).Fill().Background(pal.Bg).Padding(8, 10).Children(func() {
			if len(l.items) == 0 {
				pureui.EmptyState(c, pureui.IconSearch, i18n.S("未找到匹配功能", "No matching actions"), i18n.S("换个关键词试试，或按 Esc 关闭启动器", "Try a different keyword, or press Esc to close"), pal, nil)
				return
			}

			l.list.Label = func(i int) string { return l.items[i].Title }
			l.list.Selected = &l.selected

			selectedBg := pal.CardHover
			if pal.Dark || pal.Vibrant {
				selectedBg = pal.CardActive
			}
			if pal.Vibrant && !pal.Dark {
				selectedBg = pal.ControlBg
			}
			listTheme := *c.Theme()
			listTheme.Accent = ui.Transparent
			listTheme.AccentText = pal.Text
			listTheme.SurfaceHover = ui.Transparent
			listTheme.Radius = 8

			ui.Themed(c, &listTheme).Fill().Background(ui.Transparent).Children(func() {
				list := ui.List(c, &l.list, len(l.items)).Gap(2).Rows(func(row ui.ListRow) {
					l.renderRow(row, pal, selectedBg)
				}).Grow(1)
				if len(l.items) > 0 && (l.selected < 0 || l.selected >= len(l.items)) {
					l.selected = 0
				}
				if list.Submitted() {
					if l.menuOpen {
						l.executeActionMenu(l.menuSelected)
					} else {
						l.execute(l.selected)
					}
					return
				}
			})
		})

		if !l.closed && !l.executing && !l.menuOpen && c.Shortcut(0, ui.KeyEnter) {
			l.execute(l.selected)
			return
		}

		// Footer bar
		footerBg := pal.SidebarBg
		if pal.Vibrant {
			footerBg = ui.Transparent
		}
		ui.Box(c).Height(1).FillWidth().Background(pal.Border)
		ui.Row(c).Height(30).Padding(0, 16).Gap(8).AlignItems(ui.Center).Background(footerBg).Children(func() {
			hint := i18n.S("↑↓ 选择 · Enter 执行 · Ctrl+1–9 · Esc", "↑↓ Select · Enter Run · Ctrl+1–9 · Esc")
			if l.menuOpen {
				hint = i18n.S("↑↓ 选择 · Enter 执行 · Esc 返回", "↑↓ Select · Enter Run · Esc Back")
			} else if firstSelectableAction(l.selectedActions()) >= 0 {
				hint = i18n.S("↑↓ 选择 · Enter 打开 · Alt+Enter 操作 · Ctrl+Enter 定位 · Esc", "↑↓ Select · Enter Open · Alt+Enter Actions · Ctrl+Enter Reveal · Esc")
			}
			ui.Text(c, hint).
				FontSize(10.5).SingleLine().TextColor(pal.TextMuted).Grow(1).MinWidth(0).
				ContentTransition(ui.ContentTransition{})
			ui.Text(c, i18n.F("%d 项", "%d items", len(l.items))).
				FontSize(10.5).SingleLine().TextColor(pal.TextMuted).Shrink(0).
				ContentTransition(ui.ContentTransition{})
		})
	})

	l.renderActionMenu(c, pal)
}

func (l *launcherView) renderActionMenu(c *ui.Context, pal pureui.Palette) {
	var item LauncherItem
	var actions []purekit.MatchAction
	open := l.menuOpen
	if open {
		if l.selected < 0 || l.selected >= len(l.items) {
			l.menuOpen = false
			open = false
		} else {
			item = l.items[l.selected]
			actions = item.Actions
			if firstSelectableAction(actions) < 0 {
				l.menuOpen = false
				open = false
			}
		}
	}
	shadowCol := ui.RGBA(0, 0, 0, 0.36)
	backdropDim := ui.RGBA(0, 0, 0, 0.14)
	if !pal.Dark {
		shadowCol = ui.RGBA(15, 23, 42, 0.16)
		backdropDim = ui.RGBA(15, 23, 42, 0.05)
	}
	ui.Overlay(c, func() {
		if !open {
			return
		}
		// Full-window translucent backdrop captures outside clicks to dismiss the action menu.
		ui.ButtonBase(c.Key("launcher-menu-backdrop")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Background(backdropDim).FocusRing(false).Label(i18n.S("关闭操作菜单", "Close actions menu")).
			Transition(hostBackdropTransition).
			OnClick(func() {
				l.closeActionMenu()
			})

		ui.Column(c.Key("launcher-action-menu")).Absolute().Right(12).Bottom(40).Width(256).
			Padding(5).Gap(2).Radius(11).Background(pal.BgSolid).
			Border(1, pal.BorderStrong).InsetShadow(0, 1, 0, 0, pal.Specular).
			Shadow(0, 14, 34, 0, shadowCol).Transition(hostPopoverTransition).Children(func() {
			ui.Row(c).Padding(4, 9, 5, 9).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, truncateLauncherMiddle(item.Title, 28)).
					FontSize(10.5).FontWeight(600).SingleLine().TextColor(pal.TextMuted).Grow(1).MinWidth(0)
			})
			ui.Box(c).Height(1).FillWidth().Background(pal.Border).Margin(0, 4, 2, 4)

			for i, act := range actions {
				i := i
				act := act
				if act.Separator {
					ui.Box(c.Key(fmt.Sprintf("act-sep-%d", i))).Height(1).FillWidth().
						Background(pal.Border).Margin(3, 6)
					continue
				}
				if act.Execute == nil {
					continue
				}
				active := i == l.menuSelected
				row := ui.ButtonBase(c.Key(fmt.Sprintf("act-%d", i))).FillWidth().Height(31).
					Radius(7).Label(act.Label).FocusRing(false).Transition(hostHoverTransition)
				if !active && row.Hovered() {
					l.menuSelected = i
					active = true
				}
				row.Background(ui.Transparent)

				fg := pal.Text
				iconFg := pal.TextSecondary
				if active {
					iconFg = pal.Accent
					if pal.Dark {
						iconFg = pal.AccentHover
					}
				}
				row.Children(func() {
					if active {
						ui.Box(c.Key("launcher-menu-sel-bg")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
							Radius(7).Background(pal.CardActive).Border(1, pal.Border).
							InsetShadow(0, 1, 0, 0, pal.Specular).PassThrough().
							Transition(ui.ElementTransition{Match: launcherMenuSelBg{}, Animation: &hostSelectionSpring})
					}
					ui.Row(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
						Padding(0, 9).Gap(8).AlignItems(ui.Center).PassThrough().Children(func() {
						if act.Icon != nil {
							ui.Icon(c, act.Icon).Size(14, 14).TextColor(iconFg).Shrink(0)
						} else {
							ui.Box(c).Size(14, 14).Shrink(0)
						}
						ui.Text(c, act.Label).FontSize(12).FontWeight(500).SingleLine().TextColor(fg).Grow(1).MinWidth(0)
						if act.Shortcut != "" {
							ui.Text(c, act.Shortcut).FontSize(10).SingleLine().TextColor(pal.TextMuted).Shrink(0)
						}
					})
				})
				row.OnClick(func() {
					l.executeActionMenu(i)
				})
			}
		})
	})
}

func truncateLauncherMiddle(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes || maxRunes < 7 {
		return s
	}
	keep := (maxRunes - 1) / 2
	return string(r[:keep]) + "…" + string(r[len(r)-(maxRunes-1-keep):])
}

func (l *launcherView) contextRibbon(c *ui.Context, pal pureui.Palette) {
	ctxChip := func(dot ui.Color, label string) {
		ui.Row(c).Padding(2, 8).Gap(6).Radius(6).Background(pal.ControlBg).Border(1, pal.Border).
			AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(dot).Shrink(0)
			ui.Text(c, label).FontSize(10.5).FontWeight(500).SingleLine().TextColor(pal.TextSecondary).Shrink(1).MinWidth(0)
		})
	}
	ribbonBg := pal.SidebarBg
	if pal.Vibrant {
		ribbonBg = ui.Transparent
	}
	ui.Row(c).Height(32).Padding(0, 16).Gap(6).AlignItems(ui.Center).Background(ribbonBg).Children(func() {
		if len(l.ctx.SelectedFiles) > 0 {
			name := truncateLauncherMiddle(filepath.Base(l.ctx.SelectedFiles[0]), 28)
			label := i18n.S("已选中 · ", "Selected · ") + name
			if len(l.ctx.SelectedFiles) > 1 {
				label = i18n.F("已选中 %d 项 · %s", "%d selected · %s", len(l.ctx.SelectedFiles), name)
			}
			ctxChip(pal.KindFiles, label)
		}
		if l.ctx.Clipboard != nil && !l.ctx.Clipboard.IsEmpty() {
			switch l.ctx.Clipboard.PrimaryKind() {
			case core.KindImage:
				ctxChip(pal.KindImage, i18n.S("剪贴板图片", "Clipboard Image"))
			case core.KindFiles:
				ctxChip(pal.KindFiles, i18n.S("剪贴板文件", "Clipboard Files"))
			default:
				ctxChip(pal.KindText, i18n.S("剪贴板文本", "Clipboard Text"))
			}
		}
		ui.Spacer(c)
		pureui.IconButton(c, pureui.IconClose, i18n.S("清除上下文", "Clear"), i18n.S("清除当前上下文", "Clear attached context"), false, false, pal).
			Size(22, 22).Radius(6).Shrink(0).
			OnClick(func() { l.clearContext() })
	})
}

func launcherInlineMeta(item LauncherItem) string {
	if !item.IsMatch || item.Subtitle == "" {
		return ""
	}
	switch {
	case item.PluginID == "purefind", item.PluginID == "pureclip", item.ID == "pureshot.pin_clipboard":
		return item.Subtitle
	default:
		return ""
	}
}

func (l *launcherView) renderRow(row ui.ListRow, pal pureui.Palette, selectedBg ui.Color) {
	idx := row.Index
	item := l.items[idx]
	c := row.Context
	selected := row.Selected()

	r := ui.Box(c).Height(40).FillWidth().Radius(8).Transition(hostHoverTransition)
	if item.Subtitle != "" {
		r.Tooltip(item.Subtitle)
	}
	if !selected && r.Hovered() {
		r.Background(pal.CardHover)
	} else {
		r.Background(ui.Transparent)
	}
	if r.RightClicked() && len(item.Actions) > 0 {
		l.selected = idx
		l.openActionMenu(idx)
	} else if r.Clicked() {
		l.selected = idx
		l.execute(idx)
		return
	}

	pillCol := pal.Accent
	if pal.Dark {
		pillCol = pal.AccentHover
	}
	iconBg := pal.ControlBg
	iconFg := pal.TextSecondary
	if selected {
		iconBg = pal.AccentSoft
		iconFg = pillCol
	}
	icon := item.Icon
	if icon == nil {
		icon = pureui.IconSearch
	}
	inlineMeta := launcherInlineMeta(item)

	r.Children(func() {
		if selected {
			ui.Box(c.Key("launcher-sel-bg")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
				Radius(8).Background(selectedBg).Border(1, pal.Border).
				InsetShadow(0, 1, 0, 0, pal.Specular).PassThrough().
				Transition(ui.ElementTransition{Match: launcherSelBg{}, Animation: &hostSelectionSpring})
		}
		ui.Row(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Padding(0, 10, 0, 7).Gap(9).AlignItems(ui.Center).PassThrough().Children(func() {
			ui.Box(c).Size(3, 16).Shrink(0).Center().Children(func() {
				if selected {
					ui.Box(c.Key("launcher-sel-pill")).Size(3, 16).Radius(1.5).Background(pillCol).
						Shadow(0, 0, 8, 0, pillCol.Alpha(0.35)).
						Transition(ui.ElementTransition{Match: launcherSelPill{}, Animation: &hostSelectionSpring})
				}
			})
			if item.IconBitmap != nil {
				ui.Box(c).Size(24, 24).Radius(6).Background(ui.Transparent).Center().Shrink(0).Children(func() {
					ui.Image(c, item.IconBitmap).Fit(ui.Contain).Size(20, 20)
				})
			} else {
				ui.Box(c).Size(24, 24).Radius(6).Background(iconBg).Center().Shrink(0).
					Transition(hostHoverTransition).Children(func() {
					ui.Icon(c, icon).Size(13, 13).TextColor(iconFg)
				})
			}
			ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Baseline).Children(func() {
				weight := 500
				if selected {
					weight = 600
				}
				titleEl := ui.Text(c, item.Title).FontSize(13).FontWeight(weight).SingleLine().TextColor(pal.Text).MinWidth(0)
				if inlineMeta != "" {
					titleEl.Shrink(1)
					ui.Text(c, inlineMeta).FontSize(11).SingleLine().TextColor(pal.TextMuted).Grow(1).MinWidth(0).Shrink(2)
				} else {
					titleEl.Grow(1).Shrink(1)
				}
			})
			if item.Shortcut != "" {
				ui.Text(c, item.Shortcut).FontSize(10.5).FontWeight(500).SingleLine().TextColor(pal.TextMuted).Shrink(0)
			}
			if item.Badge != "" {
				badgeCol := pal.TextMuted
				if selected {
					badgeCol = pal.TextSecondary
				}
				ui.Text(c, item.Badge).FontSize(11).FontWeight(500).SingleLine().TextColor(badgeCol).Shrink(0)
			}
		})
	})
}
