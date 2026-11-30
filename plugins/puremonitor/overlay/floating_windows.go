//go:build windows

package overlay

import (
	"math"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/puremonitor/collector"
	"pureutils/plugins/puremonitor/fps"
)

const (
	fltTimerCollapse = 10
	fltTimerAltPoll  = 11

	fltMenuDashboard  = 201
	fltMenuCollapse   = 202
	fltMenuLock       = 203
	fltMenuThrough    = 204
	fltMenuSettings   = 205
	fltMenuHide       = 206
)

type floatingOverlay struct {
	mu           sync.Mutex
	cfg          config.PureMonitorConfig
	snap         collector.SystemSnapshot
	onDashboard  func()
	onSettings   func()
	onHide       func()
	onStateSave  func(x, y int, collapsed, locked, through bool)

	hwnd        uintptr
	threadID    uint32
	dib         dibSurface
	visible     bool
	x, y        int
	w, h        int
	dockEdge           string // "" | "left" | "right" | "top"
	collapsed          bool
	hoverExpanded      bool
	collapsedX         int
	collapsedY         int
	hasCollapsedPos    bool
	edgeInited         bool
	hovered            bool
	dragging           bool
	dragOffsetX        int32
	dragOffsetY        int32
	tracking           bool
	altTempOpen        bool
	altTimerActive     bool
	menuOpen           bool
	suppressHoverUntil time.Time

	readyCh  chan struct{}
	stopOnce sync.Once
}

func newFloatingOverlay(
	cfg config.PureMonitorConfig,
	onDashboard, onSettings, onHide func(),
	onStateSave func(x, y int, collapsed, locked, through bool),
) *floatingOverlay {
	f := &floatingOverlay{
		cfg:         cfg,
		x:           cfg.FloatX,
		y:           cfg.FloatY,
		collapsed:   cfg.FloatCollapsed,
		onDashboard: onDashboard,
		onSettings:  onSettings,
		onHide:      onHide,
		onStateSave: onStateSave,
		readyCh:     make(chan struct{}),
	}
	go f.runThread()
	<-f.readyCh
	return f
}

func (f *floatingOverlay) Update(snap collector.SystemSnapshot, cfg config.PureMonitorConfig) {
	f.mu.Lock()
	f.snap = snap
	prevCfg := f.cfg
	f.cfg = cfg
	if cfg.FloatX >= 0 && cfg.FloatY >= 0 && (cfg.FloatX != prevCfg.FloatX || cfg.FloatY != prevCfg.FloatY) && !f.dragging {
		f.x = cfg.FloatX
		f.y = cfg.FloatY
		f.hasCollapsedPos = false
		f.edgeInited = false
	}
	if cfg.FloatCollapsed != prevCfg.FloatCollapsed {
		f.collapsed = cfg.FloatCollapsed
		f.hoverExpanded = false
		f.hasCollapsedPos = false
	}
	if !cfg.FloatAutoDock {
		f.dockEdge = ""
	}
	hwnd := f.hwnd
	f.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmAppRender, 0, 0)
	}
}

func (f *floatingOverlay) UpdateConfig(cfg config.PureMonitorConfig) {
	f.mu.Lock()
	prevCfg := f.cfg
	f.cfg = cfg
	if cfg.FloatX >= 0 && cfg.FloatY >= 0 && (cfg.FloatX != prevCfg.FloatX || cfg.FloatY != prevCfg.FloatY) && !f.dragging {
		f.x = cfg.FloatX
		f.y = cfg.FloatY
		f.hasCollapsedPos = false
		f.edgeInited = false
	}
	if cfg.FloatCollapsed != prevCfg.FloatCollapsed {
		f.collapsed = cfg.FloatCollapsed
		f.hoverExpanded = false
		f.hasCollapsedPos = false
	}
	if !cfg.FloatAutoDock {
		f.dockEdge = ""
	}
	hwnd := f.hwnd
	f.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmAppConfig, 0, 0)
	}
}

func (f *floatingOverlay) Stop() {
	f.stopOnce.Do(func() {
		f.mu.Lock()
		hwnd := f.hwnd
		tid := f.threadID
		f.mu.Unlock()
		if hwnd != 0 {
			procPostMessageW.Call(hwnd, wmAppClose, 0, 0)
		} else if tid != 0 {
			procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
		}
	})
}

func (f *floatingOverlay) runThread() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tid, _, _ := procGetCurrentThreadID.Call()
	f.mu.Lock()
	f.threadID = uint32(tid)
	f.mu.Unlock()

	if err := ensureOverlayWindowClass(); err != nil {
		close(f.readyCh)
		return
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("PureUtilsMonitorOverlay")
	title, _ := syscall.UTF16PtrFromString("PureMonitor Floating")

	exStyle := uintptr(wsExTopmost | wsExToolWindow | wsExLayered | wsExNoActivate)
	if f.cfg.FloatClickThrough {
		exStyle |= wsExTransparent
	}
	hwnd, _, _ := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(title)),
		wsPopup,
		100, 100, 186, 150,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		close(f.readyCh)
		return
	}

	overlayWndMap.Store(hwnd, f.wndProc)
	f.mu.Lock()
	f.hwnd = hwnd
	f.mu.Unlock()
	close(f.readyCh)

	f.syncAltPollTimer(hwnd)
	f.render()

	var msg winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	overlayWndMap.Delete(hwnd)
	f.dib.free()
}

func (f *floatingOverlay) wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch uint32(msg) {
	case wmAppRender:
		f.render()
		return 0
	case wmAppConfig:
		f.syncAltPollTimer(hwnd)
		f.render()
		return 0
	case wmDisplayChg, wmSettingChg, wmDpiChanged:
		f.render()
		return 0
	case wmTimer:
		switch wParam {
		case fltTimerCollapse:
			procKillTimer.Call(hwnd, fltTimerCollapse)
			f.mu.Lock()
			needRender := f.handleCollapseTimerLocked()
			f.mu.Unlock()
			if needRender {
				f.render()
			}
		case fltTimerAltPoll:
			f.syncClickThroughAlt(hwnd)
		}
		return 0
	case wmMouseMove:
		if !f.tracking {
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			f.tracking = true
		}
		var pt winPoint
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

		now := time.Now()
		f.mu.Lock()
		inBounds := f.dragging || f.w <= 0 || pointInRect(int(pt.X), int(pt.Y), f.x, f.y, f.w, f.h)
		needRender := false
		if inBounds {
			needRender = f.handleHoverEnterLocked(now)
		}
		if f.dragging && !f.cfg.FloatLocked {
			f.x = int(pt.X - f.dragOffsetX)
			f.y = int(pt.Y - f.dragOffsetY)
			f.hasCollapsedPos = false
			f.clampToMonitorLocked()
			needRender = true
		}
		f.mu.Unlock()

		if inBounds {
			procKillTimer.Call(hwnd, fltTimerCollapse)
		}
		if needRender {
			f.render()
		}
		return 0
	case wmMouseLeave:
		f.tracking = false
		f.mu.Lock()
		arm, delay := f.handleHoverLeaveLocked()
		f.mu.Unlock()
		if arm {
			procSetTimer.Call(hwnd, fltTimerCollapse, uintptr(delay), 0)
		}
		return 0
	case wmLButtonDown:
		f.mu.Lock()
		locked := f.cfg.FloatLocked
		if !locked {
			var pt winPoint
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			f.dragging = true
			f.hasCollapsedPos = false
			f.dragOffsetX = pt.X - int32(f.x)
			f.dragOffsetY = pt.Y - int32(f.y)
			procSetCapture.Call(hwnd)
		}
		f.mu.Unlock()
		return 0
	case wmLButtonUp:
		var moved bool
		var col, lck, thr bool
		f.mu.Lock()
		if f.dragging {
			f.dragging = false
			f.tracking = false
			procReleaseCapture.Call()
			f.snapToEdgeLocked()
			col, lck, thr = f.collapsed, f.cfg.FloatLocked, f.cfg.FloatClickThrough
			moved = true
		}
		f.mu.Unlock()
		if moved {
			f.render()
			f.mu.Lock()
			nx, ny := f.x, f.y
			f.mu.Unlock()
			if f.onStateSave != nil {
				go f.onStateSave(nx, ny, col, lck, thr)
			}
			var pt winPoint
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			f.mu.Lock()
			var arm bool
			var delay uint32
			if f.w > 0 && !pointInRect(int(pt.X), int(pt.Y), f.x, f.y, f.w, f.h) {
				arm, delay = f.handleHoverLeaveLocked()
			}
			f.mu.Unlock()
			if arm {
				procSetTimer.Call(hwnd, fltTimerCollapse, uintptr(delay), 0)
			}
		}
		return 0
	case wmLButtonDbl:
		if f.onDashboard != nil {
			go f.onDashboard()
		}
		return 0
	case wmRButtonUp:
		f.showMenu(hwnd)
		return 0
	case wmAppClose:
		procKillTimer.Call(hwnd, fltTimerCollapse)
		procKillTimer.Call(hwnd, fltTimerAltPoll)
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		procPostThreadMessageW.Call(uintptr(f.threadID), wmQuit, 0, 0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func (f *floatingOverlay) syncAltPollTimer(hwnd uintptr) {
	f.mu.Lock()
	wantThrough := f.cfg.FloatClickThrough
	f.mu.Unlock()
	if wantThrough {
		if !f.altTimerActive {
			procSetTimer.Call(hwnd, fltTimerAltPoll, 150, 0)
			f.altTimerActive = true
		}
		return
	}
	if f.altTimerActive {
		procKillTimer.Call(hwnd, fltTimerAltPoll)
		f.altTimerActive = false
	}
	f.altTempOpen = false
	f.setTransparentStyle(hwnd, false)
}

func (f *floatingOverlay) syncClickThroughAlt(hwnd uintptr) {
	f.mu.Lock()
	wantThrough := f.cfg.FloatClickThrough
	f.mu.Unlock()
	if !wantThrough {
		if f.altTempOpen {
			f.altTempOpen = false
			f.setTransparentStyle(hwnd, false)
		}
		return
	}
	const vkMenu = 0x12 // Alt
	st, _, _ := procGetAsyncKeyState.Call(vkMenu)
	altDown := (uint16(st) & 0x8000) != 0
	if altDown {
		if !f.altTempOpen {
			f.altTempOpen = true
			f.setTransparentStyle(hwnd, false)
		}
	} else {
		f.altTempOpen = false
		f.setTransparentStyle(hwnd, true)
	}
}

func (f *floatingOverlay) setTransparentStyle(hwnd uintptr, through bool) {
	ex, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlExStyle)
	has := (ex & wsExTransparent) != 0
	if has == through {
		return
	}
	if through {
		ex |= wsExTransparent
	} else {
		ex &^= wsExTransparent
	}
	procSetWindowLongPtrW.Call(hwnd, gwlExStyle, ex)
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
}

func (f *floatingOverlay) showMenu(hwnd uintptr) {
	f.mu.Lock()
	col := f.collapsed
	lck := f.cfg.FloatLocked
	thr := f.cfg.FloatClickThrough
	saveX, saveY := f.x, f.y
	if col && f.hasCollapsedPos {
		saveX, saveY = f.collapsedX, f.collapsedY
	}
	f.menuOpen = true
	f.mu.Unlock()

	collapseLbl := i18n.S("收起为极简竖线栏", "Collapse to Minimal Bar")
	if col {
		collapseLbl = i18n.S("保持展开悬浮窗", "Keep Floating Monitor Expanded")
	}

	cmd := showPopupMenu(hwnd, []popupMenuEntry{
		{ID: fltMenuDashboard, Label: i18n.S("打开硬件监控面板", "Open Hardware Dashboard")},
		{ID: fltMenuCollapse, Label: collapseLbl},
		{ID: fltMenuLock, Label: i18n.S("锁定位置", "Lock Position"), Checked: lck},
		{ID: fltMenuThrough, Label: i18n.S("鼠标穿透（按住 Alt 可拖动）", "Click-Through (Hold Alt to Drag)"), Checked: thr},
		{ID: fltMenuSettings, Label: i18n.S("监控设置…", "Monitor Settings…")},
		{Separator: true},
		{ID: fltMenuHide, Label: i18n.S("隐藏悬浮监控窗", "Hide Floating Monitor")},
	})

	f.mu.Lock()
	f.menuOpen = false
	f.mu.Unlock()

	switch cmd {
	case fltMenuDashboard:
		if f.onDashboard != nil {
			go f.onDashboard()
		}
	case fltMenuCollapse:
		f.mu.Lock()
		f.collapsed = !f.collapsed
		f.hoverExpanded = false
		f.hasCollapsedPos = false
		newCol := f.collapsed
		if newCol {
			f.suppressHoverUntil = time.Now().Add(350 * time.Millisecond)
		}
		f.mu.Unlock()
		f.render()
		f.mu.Lock()
		nx, ny := f.x, f.y
		f.mu.Unlock()
		if f.onStateSave != nil {
			go f.onStateSave(nx, ny, newCol, lck, thr)
		}
	case fltMenuLock:
		f.mu.Lock()
		f.cfg.FloatLocked = !f.cfg.FloatLocked
		newLck := f.cfg.FloatLocked
		f.mu.Unlock()
		f.render()
		if f.onStateSave != nil {
			go f.onStateSave(saveX, saveY, col, newLck, thr)
		}
	case fltMenuThrough:
		f.mu.Lock()
		f.cfg.FloatClickThrough = !f.cfg.FloatClickThrough
		newThr := f.cfg.FloatClickThrough
		f.mu.Unlock()
		f.setTransparentStyle(hwnd, newThr)
		f.syncAltPollTimer(hwnd)
		f.render()
		if f.onStateSave != nil {
			go f.onStateSave(saveX, saveY, col, lck, newThr)
		}
	case fltMenuSettings:
		if f.onSettings != nil {
			go f.onSettings()
		}
	case fltMenuHide:
		if f.onHide != nil {
			go f.onHide()
		}
	}

	if cmd != fltMenuCollapse && cmd != fltMenuHide {
		var pt winPoint
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		f.mu.Lock()
		outside := f.w > 0 && !pointInRect(int(pt.X), int(pt.Y), f.x, f.y, f.w, f.h)
		var arm bool
		var delay uint32
		if outside {
			arm, delay = f.handleHoverLeaveLocked()
		}
		f.mu.Unlock()
		if arm {
			procSetTimer.Call(hwnd, fltTimerCollapse, uintptr(delay), 0)
		}
	}
}

func pointInRect(px, py, x, y, w, h int) bool {
	return w > 0 && h > 0 && px >= x && px < x+w && py >= y && py < y+h
}

func repositionFloatingRect(prevX, prevY, prevW, prevH, newW, newH int, edge string, wa winRect) (int, int) {
	x, y := prevX, prevY
	switch edge {
	case "right":
		x = int(wa.Right) - newW
		if prevH > 0 && prevH != newH {
			y = prevY + (prevH-newH)/2
		}
	case "left":
		x = int(wa.Left)
		if prevH > 0 && prevH != newH {
			y = prevY + (prevH-newH)/2
		}
	case "top":
		if prevW > 0 && prevW != newW {
			x = prevX + (prevW-newW)/2
		}
		y = int(wa.Top)
	default:
		if prevW > 0 && prevW != newW {
			x = prevX + (prevW-newW)/2
		}
		if prevH > 0 && prevH != newH {
			y = prevY + (prevH-newH)/2
		}
	}
	return clampRectToWorkArea(x, y, newW, newH, wa)
}

func (f *floatingOverlay) shouldRenderCollapsedLocked() bool {
	return f.collapsed && !f.hoverExpanded && !f.dragging
}

func (f *floatingOverlay) handleHoverEnterLocked(now time.Time) bool {
	f.hovered = true
	if f.collapsed && !f.hoverExpanded && !f.dragging && !now.Before(f.suppressHoverUntil) {
		if f.w > 0 && f.h > 0 {
			f.collapsedX, f.collapsedY = f.x, f.y
			f.hasCollapsedPos = true
		}
		f.hoverExpanded = true
		return true
	}
	return false
}

func (f *floatingOverlay) handleHoverLeaveLocked() (bool, uint32) {
	f.hovered = false
	if f.dragging || f.menuOpen {
		return false, 0
	}
	if f.hoverExpanded {
		return true, 450
	}
	if f.cfg.FloatAutoDock && f.dockEdge != "" && !f.collapsed {
		return true, 650
	}
	return false, 0
}

func (f *floatingOverlay) handleCollapseTimerLocked() bool {
	if f.dragging || f.hovered || f.menuOpen {
		return false
	}
	if f.hoverExpanded {
		f.hoverExpanded = false
		return true
	}
	if f.cfg.FloatAutoDock && f.dockEdge != "" && !f.collapsed {
		f.collapsed = true
		return true
	}
	return false
}

func clampRectToWorkArea(x, y, w, h int, wa winRect) (int, int) {
	if x < int(wa.Left) {
		x = int(wa.Left)
	}
	if y < int(wa.Top) {
		y = int(wa.Top)
	}
	if w > 0 && x+w > int(wa.Right) {
		x = int(wa.Right) - w
	}
	if h > 0 && y+h > int(wa.Bottom) {
		y = int(wa.Bottom) - h
	}
	return x, y
}

func snapRectToEdge(x, y, w, h int, wa winRect, autoDock bool) (nx, ny int, edge string) {
	if !autoDock {
		return x, y, ""
	}
	const threshold = 18
	switch {
	case x-int(wa.Left) <= threshold:
		return int(wa.Left), y, "left"
	case int(wa.Right)-(x+w) <= threshold:
		return int(wa.Right) - w, y, "right"
	case y-int(wa.Top) <= threshold:
		return x, int(wa.Top), "top"
	default:
		return x, y, ""
	}
}

func (f *floatingOverlay) clampToMonitorLocked() {
	wa := monitorWorkRectAt(int32(f.x+f.w/2), int32(f.y+f.h/2))
	f.x, f.y = clampRectToWorkArea(f.x, f.y, f.w, f.h, wa)
}

func (f *floatingOverlay) snapToEdgeLocked() {
	if !f.cfg.FloatAutoDock {
		f.dockEdge = ""
		return
	}
	wa := monitorWorkRectAt(int32(f.x+f.w/2), int32(f.y+f.h/2))
	f.x, f.y, f.dockEdge = snapRectToEdge(f.x, f.y, f.w, f.h, wa, f.cfg.FloatAutoDock)
}

func (f *floatingOverlay) render() {
	f.mu.Lock()
	hwnd := f.hwnd
	cfg := f.cfg
	snap := f.snap
	renderCollapsed := f.shouldRenderCollapsedLocked()
	edge := f.dockEdge
	needInitEdge := !f.edgeInited && f.x >= 0 && f.y >= 0
	curX, curY := f.x, f.y
	if f.x < 0 && edge == "" {
		edge = "right"
	}
	f.mu.Unlock()
	if hwnd == 0 {
		return
	}

	if !cfg.Enabled || !cfg.ShowFloating || (cfg.FloatHideOnFullscreen && fps.IsAnyFullscreenWindow()) {
		if f.visible {
			procShowWindow.Call(hwnd, swHide)
			f.visible = false
		}
		return
	}

	f.setTransparentStyle(hwnd, cfg.FloatClickThrough && !f.altTempOpen)

	scale := windowScale(hwnd)
	if needInitEdge {
		if cfg.FloatAutoDock {
			estW := int(math.Round(160 * scale))
			if renderCollapsed {
				estW = int(math.Round(14 * scale))
			}
			wa := monitorWorkRectAt(int32(curX), int32(curY))
			switch {
			case curX-int(wa.Left) <= 18:
				edge = "left"
			case int(wa.Right)-(curX+estW) <= 18:
				edge = "right"
			case curY-int(wa.Top) <= 18:
				edge = "top"
			default:
				edge = ""
			}
		} else {
			edge = ""
		}
		f.mu.Lock()
		f.dockEdge = edge
		f.edgeInited = true
		f.mu.Unlock()
	}

	dark := isSystemDarkTheme(cfg.Theme)
	img := RenderFloatingImageAt(snap, cfg, dark, scale, renderCollapsed, edge)
	if img == nil {
		return
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()

	f.mu.Lock()
	prevW, prevH := f.w, f.h
	f.w, f.h = w, h
	if f.x < 0 || f.y < 0 {
		wa := monitorWorkRectAt(0, 0)
		f.dockEdge = "right"
		f.edgeInited = true
		f.x = int(wa.Right) - w
		f.y = int(wa.Top) + (wa.Height()-h)/2
	} else if renderCollapsed && f.hasCollapsedPos {
		f.x, f.y = f.collapsedX, f.collapsedY
		f.hasCollapsedPos = false
		wa := monitorWorkRectAt(int32(f.x+w/2), int32(f.y+h/2))
		f.x, f.y = repositionFloatingRect(f.x, f.y, w, h, w, h, f.dockEdge, wa)
	} else {
		mx, my := f.x, f.y
		if prevW > 0 {
			mx = f.x + prevW/2
		}
		if prevH > 0 {
			my = f.y + prevH/2
		}
		wa := monitorWorkRectAt(int32(mx), int32(my))
		f.x, f.y = repositionFloatingRect(f.x, f.y, prevW, prevH, w, h, f.dockEdge, wa)
	}
	px, py := f.x, f.y
	f.mu.Unlock()

	f.dib.commitRGBA(hwnd, img, px, py, true)
	if !f.visible {
		if !f.menuOpen {
			procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		}
		procShowWindow.Call(hwnd, swShowNA)
		f.visible = true
	}
}
