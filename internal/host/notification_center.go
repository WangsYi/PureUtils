package host

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

const (
	toastWidth           = 364
	toastMargin          = 16
	toastGap             = 10
	maxVisibleToasts     = 4
	defaultToastDuration = 5 * time.Second
	actionToastDuration  = 7 * time.Second
)

type notificationCenter struct {
	app *App

	mu     sync.Mutex
	items  []*toastItem
	nextID uint64

	workFn       func() (core.RectI, float64)
	openFileFn   func(string)
	revealFileFn func(string)
	openFolderFn func(string)
}

type toastItem struct {
	id              uint64
	center          *notificationCenter
	notif           purekit.Notification
	bodyLines       []string
	pathHint        string
	bodyClick       func()
	resolvedActions []purekit.NotificationAction
	win             *mygo.Window
	dipW            int
	dipH            int

	mu           sync.Mutex
	hovered      bool
	dismissing   bool
	closed       bool
	timer        *time.Timer
	duration     time.Duration
	playEnter    bool
	enterStarted bool
}

func newNotificationCenter(app *App) *notificationCenter {
	return &notificationCenter{app: app}
}

func (c *notificationCenter) Show(n purekit.Notification) {
	if c == nil || c.app == nil || c.app.shuttingDown.Load() {
		return
	}
	if n.Kind == "" {
		n.Kind = purekit.NotifyInfo
	}
	if strings.TrimSpace(n.Title) == "" {
		n.Title = i18n.S("PureUtils 通知", "PureUtils Notification")
	}

	dispatch := func() {
		if c.app.shuttingDown.Load() {
			return
		}
		c.showOnMain(n)
	}
	if c.app.headless {
		dispatch()
		return
	}
	mygo.RunOnMain(dispatch)
}

func (c *notificationCenter) Active() []*toastItem {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*toastItem, len(c.items))
	copy(out, c.items)
	return out
}

func (c *notificationCenter) Reposition() {
	if c == nil || c.app == nil || c.app.headless || c.app.shuttingDown.Load() {
		return
	}
	mygo.RunOnMain(func() {
		if c.app.shuttingDown.Load() {
			return
		}
		c.repositionAll()
	})
}

func (c *notificationCenter) CloseAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	items := append([]*toastItem(nil), c.items...)
	c.items = nil
	c.mu.Unlock()

	for _, item := range items {
		item.closeWindow()
	}
}

func (c *notificationCenter) showOnMain(n purekit.Notification) {
	item := c.buildToastItem(n)

	var evicted []*toastItem
	c.mu.Lock()
	for len(c.items) >= maxVisibleToasts {
		evicted = append(evicted, c.items[0])
		c.items = c.items[1:]
	}
	c.mu.Unlock()
	for _, old := range evicted {
		old.closeWindow()
	}

	if !c.app.headless {
		c.createToastWindow(item)
	}

	c.mu.Lock()
	c.items = append(c.items, item)
	c.mu.Unlock()

	if !c.app.headless {
		c.repositionAll()
	}
	item.startTimer()
}

func (c *notificationCenter) buildToastItem(n purekit.Notification) *toastItem {
	bodyLines, pathHint, bodyClick, actions, dur := c.resolveNotification(n)
	dipW, dipH := measureToastDIPSize(n.Title, bodyLines, pathHint, actions)

	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()

	notifCopy := n
	notifCopy.Body = strings.Join(bodyLines, "\n")
	return &toastItem{
		id:              id,
		center:          c,
		notif:           notifCopy,
		bodyLines:       bodyLines,
		pathHint:        pathHint,
		bodyClick:       bodyClick,
		resolvedActions: actions,
		dipW:            dipW,
		dipH:            dipH,
		duration:        dur,
	}
}

func (c *notificationCenter) resolveNotification(n purekit.Notification) (
	bodyLines []string,
	pathHint string,
	bodyClick func(),
	actions []purekit.NotificationAction,
	dur time.Duration,
) {
	filePath := strings.TrimSpace(n.FilePath)
	folderPath := strings.TrimSpace(n.FolderPath)
	if filePath != "" {
		if info, err := os.Stat(filePath); err == nil && info.IsDir() {
			if folderPath == "" {
				folderPath = filePath
			}
			filePath = ""
		}
	}

	actions = append([]purekit.NotificationAction(nil), n.Actions...)
	bodyClick = n.OnClick

	switch {
	case filePath != "":
		if bodyClick == nil {
			fp := filePath
			bodyClick = func() { c.openFile(fp) }
		}
		if len(actions) == 0 {
			fp := filePath
			actions = []purekit.NotificationAction{
				{
					ID:      "open_file",
					Label:   i18n.S("打开文件", "Open File"),
					Primary: true,
					OnClick: func() { c.openFile(fp) },
				},
				{
					ID:    "show_folder",
					Label: i18n.S("打开所在文件夹", "Show in Folder"),
					OnClick: func() {
						c.revealFile(fp)
					},
				},
			}
		}
		pathHint = compactNotificationPath(filePath, 44)
	case folderPath != "":
		if bodyClick == nil {
			dp := folderPath
			bodyClick = func() { c.openFolder(dp) }
		}
		if len(actions) == 0 {
			dp := folderPath
			actions = []purekit.NotificationAction{
				{
					ID:      "open_folder",
					Label:   i18n.S("打开文件夹", "Open Folder"),
					Primary: true,
					OnClick: func() { c.openFolder(dp) },
				},
			}
		}
		pathHint = compactNotificationPath(folderPath, 44)
	case strings.TrimSpace(n.SettingsTab) != "":
		tab := strings.TrimSpace(n.SettingsTab)
		if bodyClick == nil {
			bodyClick = func() { c.app.OpenSettings(tab) }
		}
		if len(actions) == 0 {
			actions = []purekit.NotificationAction{
				{
					ID:      "open_settings",
					Label:   i18n.S("前往设置", "Open Settings"),
					Primary: true,
					OnClick: func() { c.app.OpenSettings(tab) },
				},
			}
		}
	}

	bodyText := strings.TrimSpace(n.Body)
	if bodyText != "" {
		lines, _, trunc := pureui.WrapTextLines(bodyText, 11.5, 290, 3)
		if trunc && len(lines) > 0 {
			last := lines[len(lines)-1]
			if !strings.HasSuffix(last, "…") {
				lines[len(lines)-1] = last + "…"
			}
		}
		bodyLines = lines
	}

	dur = n.Duration
	if dur <= 0 {
		if bodyClick != nil || len(actions) > 0 {
			dur = actionToastDuration
		} else {
			dur = defaultToastDuration
		}
	}
	return bodyLines, pathHint, bodyClick, actions, dur
}

func (c *notificationCenter) createToastWindow(item *toastItem) {
	item.playEnter = true
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             item.notif.Title,
		Width:             item.dipW,
		Height:            item.dipH,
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
		Content: ui.View(func(ctx *ui.Context) {
			item.view(ctx)
		}),
	})
	item.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		item.markClosed()
		c.removeItem(item)
		c.repositionAll()
	})
}

func (c *notificationCenter) workArea() (core.RectI, float64) {
	if c.workFn != nil {
		return c.workFn()
	}
	mon, err := platform.PrimaryMonitor()
	if err != nil || mon.Work.W <= 0 || mon.Work.H <= 0 {
		return core.RectI{X: 0, Y: 0, W: 1920, H: 1032}, 1.0
	}
	scale := mon.Scale
	if scale <= 0 {
		scale = 1.0
	}
	return mon.Work, scale
}

func (c *notificationCenter) repositionAll() {
	if c == nil || c.app == nil || c.app.headless {
		return
	}
	c.mu.Lock()
	items := append([]*toastItem(nil), c.items...)
	c.mu.Unlock()
	if len(items) == 0 {
		return
	}

	work, scale := c.workArea()
	heights := make([]int, len(items))
	for i, it := range items {
		heights[i] = it.dipH
	}
	bounds := computeToastStackPhysicalBounds(work, scale, heights)

	for i, it := range items {
		if it.win == nil || it.win.IsDestroyed() {
			continue
		}
		it.mu.Lock()
		closed := it.closed
		it.mu.Unlock()
		if closed {
			continue
		}
		hwnd := platform.HWND(it.win.NativeHandle())
		platform.SetWindowNoActivate(hwnd)
		wasVisible := it.win.IsVisible()
		platform.SetWindowBoundsPhysical(hwnd, bounds[i], true)
		if !wasVisible {
			it.win.Show()
			if got, ok := platform.WindowRectPhysical(hwnd); !ok || got != bounds[i] {
				platform.SetWindowBoundsPhysical(hwnd, bounds[i], true)
			}
			it.win.SetAlwaysOnTop(true)
			it.win.Invalidate()
		}
	}
}

func (c *notificationCenter) dismiss(item *toastItem) {
	if c == nil || item == nil {
		return
	}
	c.removeItem(item)
	if c.app != nil && !c.app.headless {
		c.repositionAll()
	}
	if c.app == nil || c.app.headless || item.win == nil || item.win.IsDestroyed() {
		item.closeWindow()
		return
	}
	item.mu.Lock()
	if item.closed || item.dismissing {
		item.mu.Unlock()
		return
	}
	item.dismissing = true
	if item.timer != nil {
		item.timer.Stop()
		item.timer = nil
	}
	win := item.win
	item.mu.Unlock()

	if win != nil && !win.IsDestroyed() {
		win.Invalidate()
	}
	time.AfterFunc(190*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			item.closeWindow()
		})
	})
}

func (c *notificationCenter) removeItem(item *toastItem) {
	c.mu.Lock()
	for i, existing := range c.items {
		if existing == item {
			c.items = append(c.items[:i], c.items[i+1:]...)
			break
		}
	}
	c.mu.Unlock()
}

func (c *notificationCenter) openFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if c.openFileFn != nil {
		c.openFileFn(path)
		return
	}
	a := c.app
	if a.isImageByMatchers(path) && a.ModuleEnabled(core.ModuleViewer) {
		a.ExecuteCommand(core.CmdOpenViewer, path)
		return
	}
	if a.isVideoByMatchers(path) && a.ModuleEnabled(core.ModuleVideo) {
		a.ExecuteCommand(core.CmdOpenVideo, path)
		return
	}
	if a.isArchiveByMatchers(path) && a.ModuleEnabled(core.ModuleZip) {
		a.ExecuteCommand(core.CmdOpenZip, path)
		return
	}
	if a.headless {
		return
	}
	if err := mygo.Shell.OpenPath(path); err != nil {
		_ = platform.OpenPath(path)
	}
}

func (c *notificationCenter) revealFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if c.revealFileFn != nil {
		c.revealFileFn(path)
		return
	}
	if c.app.headless {
		return
	}
	if err := platform.RevealInFolder(path); err != nil {
		dir := filepath.Dir(path)
		if dir != "" && dir != "." {
			c.openFolder(dir)
		}
	}
}

func (c *notificationCenter) openFolder(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	if c.openFolderFn != nil {
		c.openFolderFn(dir)
		return
	}
	if c.app.headless {
		return
	}
	if err := mygo.Shell.OpenPath(dir); err != nil {
		_ = platform.OpenPath(dir)
	}
}

func (t *toastItem) startTimer() {
	if t.center == nil || t.center.app == nil || t.center.app.headless {
		return
	}
	t.resetTimer(t.duration)
}

func (t *toastItem) resetTimer(d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if d <= 0 {
		return
	}
	t.timer = time.AfterFunc(d, func() {
		t.mu.Lock()
		isClosed := t.closed
		isHovered := t.hovered
		t.mu.Unlock()
		if isClosed || isHovered || t.center == nil || t.center.app == nil || t.center.app.shuttingDown.Load() {
			return
		}
		mygo.RunOnMain(func() {
			t.center.dismiss(t)
		})
	})
}

func (t *toastItem) setHovered(hovered bool) {
	t.mu.Lock()
	if t.closed || t.hovered == hovered {
		t.mu.Unlock()
		return
	}
	t.hovered = hovered
	if hovered {
		if t.timer != nil {
			t.timer.Stop()
			t.timer = nil
		}
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()
	if t.center != nil && t.center.app != nil && !t.center.app.headless {
		t.resetTimer(2500 * time.Millisecond)
	}
}

func (t *toastItem) markClosed() {
	t.mu.Lock()
	t.closed = true
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.mu.Unlock()
}

func (t *toastItem) closeWindow() {
	t.markClosed()
	if t.win != nil && !t.win.IsDestroyed() {
		w := t.win
		t.win = nil
		w.Close()
	}
}

func (t *toastItem) triggerBody() {
	fn := t.bodyClick
	t.center.dismiss(t)
	if fn != nil {
		fn()
	}
}

func (t *toastItem) triggerAction(act purekit.NotificationAction) {
	t.center.dismiss(t)
	if act.OnClick != nil {
		act.OnClick()
	}
}

func (t *toastItem) view(c *ui.Context) {
	t.mu.Lock()
	closed := t.closed
	dismissing := t.dismissing
	t.mu.Unlock()
	if closed {
		return
	}

	pal := pureui.ApplyTheme(c)
	bg := pal.BgElevated
	if pal.Vibrant {
		bg = ui.Transparent
	}
	accentFg, accentBg, icon := toastStyle(t.notif.Kind, t.notif.Icon, pal)

	anyHovered := false
	ui.Box(c).Fill().Background(ui.Transparent).Children(func() {
		if dismissing {
			return
		}
		card := ui.Row(c.Key(fmt.Sprintf("toast-card-%d", t.id))).Fill().Radius(8).Background(bg).
			Border(1, pal.BorderStrong).InsetShadow(0, 1, 0, 0, pal.Specular).Clip().
			Transition(hostToastExitTransition)
		if p := hostEnterProgress(card, t.playEnter, hostToastSpring, &t.enterStarted); p < 0.999 {
			scale := 0.97 + 0.03*p
			card.Opacity(p).Translate(26*(1-p), 0).Scale(scale, scale)
		}
		card.Children(func() {
			// Sleek floating Fluent 2 accent pill along the left edge.
			ui.Box(c).Width(3).FillHeight().Margin(10, 0, 10, 8).Radius(1.5).
				Background(accentFg).Shadow(0, 0, 8, 0, accentFg.Alpha(0.35)).Shrink(0)

			ui.Column(c).Grow(1).MinWidth(0).Padding(10, 12, 10, 10).Gap(6).Children(func() {
				// Header row: icon badge + title + dismiss button (separate from clickable body).
				ui.Row(c).AlignItems(ui.Center).Gap(8).FillWidth().Children(func() {
					ui.Box(c).Size(24, 24).Radius(7).Background(accentBg).
						InsetShadow(0, 1, 0, 0, pal.Specular).Center().Shrink(0).Children(func() {
						ui.Icon(c, icon).Size(13, 13).TextColor(accentFg)
					})
					ui.Text(c, t.notif.Title).FontSize(13).FontWeight(600).SingleLine().TextColor(pal.Text).Grow(1).MinWidth(0)
					closeBtn := pureui.IconButton(c.Key("toast-close"), pureui.IconClose, i18n.S("关闭通知", "Dismiss"), "", false, false, pal).Shrink(0)
					if closeBtn.Hovered() {
						anyHovered = true
					}
					closeBtn.OnClick(func() {
						t.center.dismiss(t)
					})
				})

				if len(t.bodyLines) > 0 || t.pathHint != "" {
					renderBody := func() {
						for _, line := range t.bodyLines {
							ui.Text(c, line).FontSize(11.5).LineHeight(1.38).TextColor(pal.TextSecondary)
						}
						if t.pathHint != "" {
							ui.Text(c, t.pathHint).FontSize(10.5).SingleLine().TextColor(pal.TextMuted).MinWidth(0)
						}
					}
					if t.bodyClick != nil {
						bodyBtn := ui.ButtonBase(c.Key("toast-body")).FillWidth().Padding(4, 6).Radius(7).
							Gap(2).Label(t.notif.Title).FocusRing(false).Transition(hostHoverTransition)
						if bodyBtn.Hovered() {
							anyHovered = true
						}
						switch {
						case bodyBtn.Pressed():
							bodyBtn.Background(pal.CardActive)
						case bodyBtn.Hovered():
							bodyBtn.Background(pal.CardHover)
						default:
							bodyBtn.Background(ui.Transparent)
						}
						bodyBtn.Children(func() {
							ui.Column(c).FillWidth().Gap(2).Children(renderBody)
						})
						bodyBtn.OnClick(func() {
							t.triggerBody()
						})
					} else {
						ui.Column(c).FillWidth().Padding(0, 4).Gap(2).Children(renderBody)
					}
				}

				if len(t.resolvedActions) > 0 {
					ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
						for _, act := range t.resolvedActions {
							act := act
							if act.Primary {
								b := ui.PrimaryButton(c.Key(act.ID), act.Label).Height(26).Padding(0, 10)
								if b.Hovered() {
									anyHovered = true
								}
								b.OnClick(func() {
									t.triggerAction(act)
								})
							} else if act.ID == "show_folder" {
								b := pureui.IconButton(c.Key(act.ID), pureui.IconFolder, act.Label, act.Label, false, false, pal).Size(26, 26).Radius(6)
								if b.Hovered() {
									anyHovered = true
								}
								b.OnClick(func() {
									t.triggerAction(act)
								})
							} else {
								b := ui.Button(c.Key(act.ID), act.Label).Height(26).Padding(0, 10).Border(0, ui.Transparent)
								if b.Hovered() {
									anyHovered = true
								}
								b.OnClick(func() {
									t.triggerAction(act)
								})
							}
						}
					})
				}
			})
		})
	})

	t.setHovered(anyHovered)
}

func toastStyle(kind purekit.NotificationKind, customIcon *ui.SVG, pal pureui.Palette) (fg, bg ui.Color, icon *ui.SVG) {
	switch kind {
	case purekit.NotifySuccess:
		fg, bg, icon = pal.Success, pal.SuccessSoft, pureui.IconCheck
	case purekit.NotifyWarning:
		fg, bg, icon = pal.Warning, pal.WarningSoft, pureui.IconAlertCircle
	case purekit.NotifyError:
		fg, bg, icon = pal.Danger, pal.DangerSoft, pureui.IconXCircle
	default:
		fg, bg, icon = pal.Accent, pal.AccentSoft, pureui.IconInfo
	}
	if customIcon != nil {
		icon = customIcon
	}
	return fg, bg, icon
}

func measureToastDIPSize(title string, bodyLines []string, pathHint string, actions []purekit.NotificationAction) (dipW, dipH int) {
	dipW = toastWidth
	dipH = 20 + 24 // top/bottom padding + header row
	if len(bodyLines) > 0 || pathHint != "" {
		dipH += 6
		if len(bodyLines) > 0 {
			dipH += len(bodyLines) * 17
		}
		if pathHint != "" {
			if len(bodyLines) > 0 {
				dipH += 3
			}
			dipH += 16
		}
		dipH += 8 // body padding headroom
	}
	if len(actions) > 0 {
		dipH += 6 + 28
	}
	if strings.TrimSpace(title) == "" {
		dipH -= 2
	}
	if dipH < 68 {
		dipH = 68
	}
	if dipH > 184 {
		dipH = 184
	}
	return dipW, dipH
}

func computeToastStackPhysicalBounds(work core.RectI, scale float64, dipHeights []int) []core.RectI {
	if len(dipHeights) == 0 {
		return nil
	}
	if scale <= 0 {
		scale = 1.0
	}
	if work.W <= 0 || work.H <= 0 {
		work = core.RectI{X: 0, Y: 0, W: 1920, H: 1032}
	}

	wPx := int(math.Round(float64(toastWidth) * scale))
	if wPx > work.W-16 {
		wPx = max(240, work.W-16)
	}
	marginPx := int(math.Round(float64(toastMargin) * scale))
	gapPx := int(math.Round(float64(toastGap) * scale))

	x := work.X + work.W - marginPx - wPx
	if x < work.X {
		x = work.X
	}

	out := make([]core.RectI, len(dipHeights))
	// Stack newest item at the bottom (highest index in items), older items upward.
	curBottom := work.Y + work.H - marginPx
	for i := len(dipHeights) - 1; i >= 0; i-- {
		hPx := int(math.Round(float64(dipHeights[i]) * scale))
		if hPx > work.H-marginPx {
			hPx = max(48, work.H-marginPx)
		}
		y := curBottom - hPx
		if y < work.Y+marginPx {
			y = work.Y + marginPx
		}
		out[i] = core.RectI{X: x, Y: y, W: wPx, H: hPx}
		curBottom = y - gapPx
	}
	return out
}

func compactNotificationPath(p string, maxRunes int) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	r := []rune(p)
	if len(r) <= maxRunes {
		return p
	}
	base := filepath.Base(p)
	dir := filepath.Base(filepath.Dir(p))
	if dir != "" && dir != "." && dir != string(filepath.Separator) {
		cand := filepath.Join("...", dir, base)
		if len([]rune(cand)) <= maxRunes {
			return cand
		}
	}
	br := []rune(base)
	if len(br) <= maxRunes {
		return filepath.Join("...", base)
	}
	keep := max(8, maxRunes-4)
	return "..." + string(br[len(br)-keep:])
}
