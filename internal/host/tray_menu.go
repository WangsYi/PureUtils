package host

import (
	"fmt"
	"math"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

const (
	trayMenuPadding   = 6
	trayMenuRowHeight = 30
	trayMenuSepHeight = 9
	trayMenuMinWidth  = 264
	trayMenuMaxWidth  = 420
)

type trayMenuEntry struct {
	Separator   bool
	Checkbox    bool
	Checked     bool
	Disabled    bool
	Accent      bool
	Label       string
	Accelerator string
	OnClick     func()
}

type trayDoubleClickDetector struct {
	lastAt  time.Time
	lastPos core.Point
	hasLast bool
}

// RecordClick registers a primary mouse-up click on the tray icon and reports
// whether it completes a double-click within maxInterval and maxDX/maxDY physical pixels.
func (d *trayDoubleClickDetector) RecordClick(now time.Time, pos core.Point, maxInterval time.Duration, maxDX, maxDY int) bool {
	if maxInterval <= 0 {
		maxInterval = 500 * time.Millisecond
	}
	if maxDX <= 0 {
		maxDX = 10
	}
	if maxDY <= 0 {
		maxDY = 10
	}
	if d.hasLast {
		dt := now.Sub(d.lastAt)
		dx := math.Abs(pos.X - d.lastPos.X)
		dy := math.Abs(pos.Y - d.lastPos.Y)
		if dt >= 0 && dt <= maxInterval && dx <= float64(maxDX) && dy <= float64(maxDY) {
			// Reset after firing so a rapid third click does not immediately re-trigger.
			d.hasLast = false
			return true
		}
	}
	d.lastAt = now
	d.lastPos = pos
	d.hasLast = true
	return false
}

func (a *App) handleTrayClick() {
	pos, err := platform.CursorPosition()
	if err != nil {
		pos = core.Point{}
	}
	maxInterval := platform.DoubleClickTime()
	dx, dy := platform.DoubleClickDistance()
	scale := 1.0
	if mon, err := platform.MonitorAtPoint(pos); err == nil && mon.Scale > 0 {
		scale = mon.Scale
	}
	minDist := max(10, int(math.Round(10*scale)))
	dx = max(dx, minDist)
	dy = max(dy, minDist)
	a.handleTrayClickAt(time.Now(), pos, maxInterval, dx, dy)
}

func (a *App) handleTrayClickAt(now time.Time, pos core.Point, maxInterval time.Duration, maxDX, maxDY int) bool {
	a.closeTrayMenu()
	if a.trayDblClick.RecordClick(now, pos, maxInterval, maxDX, maxDY) {
		if a.log != nil {
			a.log.Infof("双击托盘图标，打开设置")
		}
		a.OpenSettings("")
		return true
	}
	return false
}

func (a *App) handleDisplayChange() {
	if a.shuttingDown.Load() {
		return
	}
	if a.headless {
		a.closeTrayMenu()
		return
	}
	mygo.RunOnMain(func() {
		if a.shuttingDown.Load() {
			return
		}
		if a.log != nil {
			a.log.Infof("检测到显示器分辨率或缩放变化，重置托盘菜单")
		}
		a.closeTrayMenu()
		if a.notifs != nil {
			a.notifs.Reposition()
		}
		if a.trayWanted.Load() {
			a.scheduleTrayVerify(1500 * time.Millisecond)
		}
	})
}

func (a *App) closeTrayMenu() {
	view := a.trayMenuView
	win := a.trayMenuWin
	a.trayMenuView = nil
	a.trayMenuWin = nil
	if view != nil {
		view.closed = true
		view.win = nil
	}
	if !a.headless && win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

func (a *App) showTrayMenu() {
	if a.shuttingDown.Load() {
		return
	}
	a.closeTrayMenu()

	entries := a.buildTrayEntries()
	if a.headless {
		a.trayMenuView = newTrayMenuView(a, entries, false)
		return
	}

	_ = platform.EnsurePerMonitorV2()
	curPos, err := platform.CursorPosition()
	if err != nil {
		p := mygo.Screen.CursorScreenPoint()
		curPos = core.Point{X: float64(p.X), Y: float64(p.Y)}
	}
	mon, err := platform.MonitorAtPoint(curPos)
	if err != nil {
		mon, err = platform.PrimaryMonitor()
	}
	if err != nil || mon.Work.W <= 0 || mon.Work.H <= 0 {
		mon = platform.Monitor{
			Bounds: core.RectI{X: 0, Y: 0, W: 1920, H: 1080},
			Work:   core.RectI{X: 0, Y: 0, W: 1920, H: 1032},
			DPI:    96,
			Scale:  1.0,
		}
	}

	dipW, dipH := measureTrayMenuDIPSize(entries)
	physBounds, clampedDipH, scrollable := computeTrayMenuPhysicalBounds(curPos, mon.Work, mon.Scale, dipW, dipH)

	view := newTrayMenuView(a, entries, scrollable)
	view.playEnter = true
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             i18n.S("PureUtils 托盘菜单", "PureUtils Tray Menu"),
		Width:             dipW,
		Height:            clampedDipH,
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
			if !view.closed {
				view.view(c)
			}
		}),
	})
	view.win = win
	a.trayMenuView = view
	a.trayMenuWin = win

	win.OnBlur(func() {
		if a.trayMenuView == view && !view.closed && !view.executing {
			a.closeTrayMenu()
		}
	})
	win.OnClose(func(_ *mygo.CloseEvent) {
		view.closed = true
		view.win = nil
		if a.trayMenuView == view {
			a.trayMenuView = nil
		}
		if a.trayMenuWin == win {
			a.trayMenuWin = nil
		}
		if !a.shuttingDown.Load() && !a.HasOpenWindows() {
			a.scheduleIdleMemoryTrim()
		}
	})

	hwnd := platform.HWND(win.NativeHandle())
	platform.SetWindowBoundsPhysical(hwnd, physBounds, true)
	win.Show()
	if got, ok := platform.WindowRectPhysical(hwnd); !ok || got != physBounds {
		// Re-apply physical bounds after Show in case WM_DPICHANGED rescaled the window.
		platform.SetWindowBoundsPhysical(hwnd, physBounds, true)
	}
	_ = platform.FocusWindow(hwnd)
	win.Focus()
	win.SetAlwaysOnTop(true)
	win.Invalidate()
}

func estimateMenuTextDIP(s string) float64 {
	var w float64
	for _, r := range s {
		if r >= 0x2E80 || unicode.Is(unicode.Han, r) {
			w += 13.5
		} else {
			w += 8.0
		}
	}
	return w
}

func measureTrayMenuDIPSize(entries []trayMenuEntry) (dipW, dipH int) {
	dipW = trayMenuMinWidth
	dipH = trayMenuPadding*2 + 2
	for _, e := range entries {
		if e.Separator {
			dipH += trayMenuSepHeight
			continue
		}
		dipH += trayMenuRowHeight
		rowW := 64.0 + estimateMenuTextDIP(e.Label)
		if e.Accelerator != "" {
			rowW += 20.0 + estimateMenuTextDIP(e.Accelerator)
		}
		if w := int(math.Ceil(rowW)); w > dipW {
			dipW = w
		}
	}
	if dipW > trayMenuMaxWidth {
		dipW = trayMenuMaxWidth
	}
	return dipW, dipH
}

func computeTrayMenuPhysicalBounds(cursor core.Point, work core.RectI, scale float64, dipW, dipH int) (phys core.RectI, clampedDipH int, scrollable bool) {
	if scale <= 0 {
		scale = 1.0
	}
	if work.W <= 0 || work.H <= 0 {
		work = core.RectI{X: 0, Y: 0, W: 1920, H: 1032}
	}
	margin := max(6, int(math.Round(8*scale)))
	maxPhysW := max(1, work.W-2*margin)
	maxPhysH := max(1, work.H-2*margin)

	availDipH := int(math.Floor(float64(maxPhysH) / scale))
	clampedDipH = dipH
	if availDipH > 0 && clampedDipH > availDipH {
		clampedDipH = max(80, availDipH)
		scrollable = true
	}

	physW := min(maxPhysW, max(1, int(math.Round(float64(dipW)*scale))))
	physH := min(maxPhysH, max(1, int(math.Round(float64(clampedDipH)*scale))))

	curX := int(math.Round(cursor.X))
	curY := int(math.Round(cursor.Y))

	var x int
	if curX >= work.X+work.W/2 {
		x = curX - physW
	} else {
		x = curX
	}
	minX := work.X + margin
	maxX := max(minX, work.X+work.W-physW-margin)
	x = clampInt(x, minX, maxX)

	y := curY - physH - margin
	minY := work.Y + margin
	maxY := max(minY, work.Y+work.H-physH-margin)
	if y < minY {
		y = curY + margin
	}
	y = clampInt(y, minY, maxY)

	return core.RectI{X: x, Y: y, W: physW, H: physH}, clampedDipH, scrollable
}

type trayMenuSelBg struct{}

type trayMenuView struct {
	app          *App
	win          *mygo.Window
	entries      []trayMenuEntry
	scrollable   bool
	selected     int
	closed       bool
	executing    bool
	playEnter    bool
	enterStarted bool
}

func newTrayMenuView(app *App, entries []trayMenuEntry, scrollable bool) *trayMenuView {
	return &trayMenuView{
		app:        app,
		entries:    entries,
		scrollable: scrollable,
		selected:   -1,
	}
}

func (v *trayMenuView) refresh(entries []trayMenuEntry) {
	v.entries = entries
	if v.selected >= len(v.entries) || (v.selected >= 0 && !v.isSelectable(v.selected)) {
		v.selected = -1
	}
}

func (v *trayMenuView) isSelectable(idx int) bool {
	if idx < 0 || idx >= len(v.entries) {
		return false
	}
	e := v.entries[idx]
	return !e.Separator && !e.Disabled
}

func (v *trayMenuView) moveSelection(delta int) {
	n := len(v.entries)
	if n == 0 || delta == 0 {
		return
	}
	idx := v.selected
	if idx < 0 || idx >= n {
		if delta > 0 {
			idx = -1
		} else {
			idx = n
		}
	}
	for step := 0; step < n; step++ {
		idx = (idx + delta + n) % n
		if v.isSelectable(idx) {
			v.selected = idx
			v.invalidate()
			return
		}
	}
}

func (v *trayMenuView) invalidate() {
	if v.win != nil && !v.win.IsDestroyed() {
		v.win.Invalidate()
	}
}

func (v *trayMenuView) dismiss() {
	if v.closed {
		return
	}
	if v.app != nil {
		v.app.closeTrayMenu()
		return
	}
	v.closed = true
	win := v.win
	v.win = nil
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

func (v *trayMenuView) activate(idx int) {
	if v.closed || idx < 0 || idx >= len(v.entries) {
		return
	}
	e := v.entries[idx]
	if e.Separator || e.Disabled {
		return
	}
	fn := e.OnClick
	v.executing = true
	v.dismiss()
	if fn == nil {
		return
	}
	if v.app == nil || v.app.headless {
		fn()
		return
	}
	mygo.RunOnMain(fn)
}

func (v *trayMenuView) view(c *ui.Context) {
	pal := pureui.ApplyTheme(c)

	if c.Shortcut(0, ui.KeyEscape) {
		v.dismiss()
		return
	}
	if c.Shortcut(0, ui.KeyUp) {
		v.moveSelection(-1)
	}
	if c.Shortcut(0, ui.KeyDown) {
		v.moveSelection(1)
	}
	if c.Shortcut(0, ui.KeyEnter) && v.selected >= 0 {
		v.activate(v.selected)
		return
	}

	shellBg := pal.BgElevated
	if pal.Vibrant {
		shellBg = ui.Transparent
	}

	shell := ui.Column(c.Key("tray-menu-shell")).Fill().Radius(8).Background(shellBg).
		Border(1, pal.BorderStrong).InsetShadow(0, 1, 0, 0, pal.Specular).
		Padding(trayMenuPadding).Clip()
	if p := hostEnterProgress(shell, v.playEnter, hostPopoverSpring, &v.enterStarted); p < 0.999 {
		scale := 0.975 + 0.025*p
		shell.Opacity(p).Translate(0, 6*(1-p)).Scale(scale, scale)
	}
	shell.Children(func() {
		renderRows := func() {
			for i, entry := range v.entries {
				v.renderEntry(c, pal, i, entry)
			}
		}
		if v.scrollable {
			ui.Scroll(c).FillWidth().Grow(1).Background(ui.Transparent).Children(func() {
				ui.Column(c).FillWidth().Children(renderRows)
			})
			return
		}
		renderRows()
	})
}

func (v *trayMenuView) renderEntry(c *ui.Context, pal pureui.Palette, idx int, entry trayMenuEntry) {
	if entry.Separator {
		ui.Box(c.Key(fmt.Sprintf("tray-sep-%d", idx))).Height(trayMenuSepHeight).FillWidth().
			Padding(4, 8).Children(func() {
			ui.Box(c).Height(1).FillWidth().Background(pal.Border)
		})
		return
	}

	row := ui.Box(c.Key(fmt.Sprintf("tray-row-%d", idx))).Height(trayMenuRowHeight).FillWidth().
		Radius(6).Transition(hostHoverTransition)

	if !entry.Disabled && row.Hovered() {
		v.selected = idx
	}
	active := !entry.Disabled && v.selected == idx
	row.Background(ui.Transparent)

	if !entry.Disabled && row.Clicked() {
		v.activate(idx)
		return
	}

	selBg := pal.CardHover
	if entry.Accent {
		selBg = pal.AccentSoft
	} else if pal.Vibrant && !pal.Dark {
		selBg = pal.ControlBg
	}

	labelCol := pal.Text
	weight := 400
	if entry.Disabled {
		labelCol = pal.TextMuted
	} else if entry.Accent {
		labelCol = pal.Accent
		weight = 600
	}

	checkCol := pal.Accent
	if entry.Disabled {
		checkCol = pal.TextMuted
	}

	row.Children(func() {
		if active {
			ui.Box(c.Key("tray-sel-bg")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
				Radius(6).Background(selBg).Border(1, pal.Border).
				InsetShadow(0, 1, 0, 0, pal.Specular).PassThrough().
				Transition(ui.ElementTransition{Match: trayMenuSelBg{}, Animation: &hostSelectionSpring})
		}
		ui.Row(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
			Padding(0, 8).Gap(8).AlignItems(ui.Center).PassThrough().Children(func() {
			ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
				if entry.Checkbox && entry.Checked {
					ui.Icon(c, pureui.IconCheck).Size(13, 13).TextColor(checkCol)
				} else if entry.Accent && !entry.Disabled {
					ui.Box(c).Size(6, 6).Radius(3).Background(pal.Accent).
						Shadow(0, 0, 6, 0, pal.Accent.Alpha(0.35))
				}
			})
			ui.Text(c, entry.Label).FontSize(12.5).FontWeight(weight).SingleLine().
				TextColor(labelCol).Grow(1).MinWidth(0)
			if entry.Accelerator != "" {
				ui.Text(c, entry.Accelerator).FontSize(11).SingleLine().
					TextColor(pal.TextMuted).Shrink(0)
			}
		})
	})
}
