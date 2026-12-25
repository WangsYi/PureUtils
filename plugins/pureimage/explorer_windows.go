//go:build windows

package pureimage

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"

	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

const (
	whKeyboardLL = 13
	wmKeyDown    = 0x0100
	wmKeyUp      = 0x0101
	vkSpace      = 0x20
	vkEscape     = 0x1B
	vkShift      = 0x10
	vkMenu       = 0x12
	vkLWin       = 0x5B
	vkRWin       = 0x5C
	vkLeft       = 0x25
	vkUp         = 0x26
	vkRight      = 0x27
	vkDown       = 0x28

	spaceFastHookTimeout  = 35 * time.Millisecond
	spaceAsyncHookTimeout = 600 * time.Millisecond
	spaceArrowTimeout     = 500 * time.Millisecond
	spacePreviewMaxDim    = 1000
)

type kbdllhookstruct struct {
	vkCode      uint32
	scanCode    uint32
	flags       uint32
	time        uint32
	dwExtraInfo uintptr
}

type guiThreadInfo struct {
	cbSize        uint32
	flags         uint32
	hwndActive    uintptr
	hwndFocus     uintptr
	hwndCapture   uintptr
	hwndMenuOwner uintptr
	hwndMoveSize  uintptr
	hwndCaret     uintptr
	rcCaret       winRect
}

var (
	procGetForegroundWindow     = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcess  = user32.NewProc("GetWindowThreadProcessId")
	procGetGUIThreadInfo        = user32.NewProc("GetGUIThreadInfo")
	procGetClassName            = user32.NewProc("GetClassNameW")
	procGetSystemMetrics        = user32.NewProc("GetSystemMetrics")
	procGetAsyncKeyState        = user32.NewProc("GetAsyncKeyState")

	activeSpaceMgr    atomic.Pointer[spaceHookManager]
	spaceCallbackOnce sync.Once
	spaceHookCB       uintptr
)

func initSpaceHookCallback() {
	spaceCallbackOnce.Do(func() {
		spaceHookCB = syscall.NewCallback(func(nCode, wParam, lParam uintptr) uintptr {
			mgr := activeSpaceMgr.Load()
			if mgr == nil || nCode != 0 {
				ret, _, _ := procCallNextHookEx.Call(0, nCode, wParam, lParam)
				return ret
			}
			return mgr.handleHook(wParam, lParam)
		})
	})
}

type spaceLookupReq struct {
	hwnd  uintptr
	reply chan string
}

type spaceHookManager struct {
	mu      sync.Mutex
	hook    uintptr
	enabled atomic.Bool

	spaceDown atomic.Bool
	spaceOpen atomic.Bool
	spaceGen  atomic.Int64

	active  atomic.Bool
	loading bool
	curPath string
	bmp     *ui.Bitmap
	srcW    int
	srcH    int
	win     *mygo.Window
	winX    int
	winY    int
	winW    int
	winH    int

	seq atomic.Int64

	pendingShowSeq   int64
	pendingShowTimer *time.Timer
	revealCloaked    bool
	revealPending    bool
	revealGen        int64
	revealTimer      *time.Timer

	shouldIgnore func() bool
	headless     bool
	logf         func(string, ...any)

	staOnce sync.Once
	staReq  chan spaceLookupReq
	staStop chan struct{}
	closed  atomic.Bool
}

func newSpaceHookManager(headless bool, shouldIgnore func() bool, logf func(string, ...any)) *spaceHookManager {
	return &spaceHookManager{
		headless:     headless,
		shouldIgnore: shouldIgnore,
		logf:         logf,
	}
}

func (m *spaceHookManager) ensureSTAWorker() {
	m.staOnce.Do(func() {
		reqCh := make(chan spaceLookupReq, 1)
		stopCh := make(chan struct{})
		m.staReq = reqCh
		m.staStop = stopCh
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			_ = ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
			defer ole.CoUninitialize()

			var client explorerCOMClient
			defer client.reset()
			// Pre-warm Shell.Application once off the hot keystroke path.
			func() {
				defer func() { _ = recover() }()
				_, _ = client.ensure()
			}()

			for {
				select {
				case <-stopCh:
					return
				case req := <-reqCh:
					func(r spaceLookupReq) {
						defer func() {
							if rec := recover(); rec != nil {
								client.reset()
								if m.logf != nil {
									m.logf("viewer explorer COM panic recovered: %v", rec)
								}
								r.reply <- ""
							}
						}()
						r.reply <- explorerSelectedPathCOM(&client, r.hwnd)
					}(req)
				}
			}
		}()
	})
}

// Install attaches WH_KEYBOARD_LL and starts the STA Explorer lookup worker.
func (m *spaceHookManager) Install() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed.Load() {
		return
	}
	m.enabled.Store(true)
	if m.headless || m.hook != 0 {
		return
	}
	m.ensureSTAWorker()
	initSpaceHookCallback()
	activeSpaceMgr.Store(m)
	h, _, err := procSetWindowsHookEx.Call(whKeyboardLL, spaceHookCB, 0, 0)
	if h == 0 {
		if m.logf != nil {
			m.logf("viewer space hook install failed: %v", err)
		}
		return
	}
	m.hook = h
}

// Uninstall removes WH_KEYBOARD_LL and hides any open preview window.
func (m *spaceHookManager) Uninstall() {
	m.mu.Lock()
	m.enabled.Store(false)
	if m.hook != 0 {
		_, _, _ = procUnhookWindowsEx.Call(m.hook)
		m.hook = 0
	}
	if activeSpaceMgr.Load() == m {
		activeSpaceMgr.Store(nil)
	}
	m.mu.Unlock()
	m.spaceGen.Add(1)
	m.spaceOpen.Store(false)
	m.spaceDown.Store(false)
	if !m.headless {
		mygo.RunOnMain(m.Hide)
	} else {
		m.Hide()
	}
}

// Shutdown removes the hook, closes preview resources, and exits the STA COM worker.
func (m *spaceHookManager) Shutdown() {
	m.closed.Store(true)
	m.Uninstall()
	m.mu.Lock()
	stop := m.staStop
	m.staStop = nil
	m.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	if !m.headless {
		mygo.RunOnMain(func() {
			m.cancelPendingShow()
			m.cancelCloakedReveal()
			if m.win != nil {
				win := m.win
				m.win = nil
				if !win.IsDestroyed() {
					win.Close()
				}
			}
		})
	} else {
		m.cancelPendingShow()
	}
}

func (m *spaceHookManager) IsEnabled() bool {
	return m.enabled.Load()
}

func (m *spaceHookManager) handleHook(wParam, lParam uintptr) uintptr {
	if !m.enabled.Load() || m.closed.Load() {
		ret, _, _ := procCallNextHookEx.Call(0, 0, wParam, lParam)
		return ret
	}
	kb := (*kbdllhookstruct)(unsafe.Pointer(lParam))
	if kb == nil {
		ret, _, _ := procCallNextHookEx.Call(0, 0, wParam, lParam)
		return ret
	}

	if kb.vkCode == vkEscape && wParam == wmKeyDown && m.spaceOpen.Load() {
		m.spaceGen.Add(1)
		m.spaceOpen.Store(false)
		mygo.RunOnMain(m.Hide)
		return 1
	}

	if m.spaceOpen.Load() && wParam == wmKeyDown &&
		(kb.vkCode == vkLeft || kb.vkCode == vkUp || kb.vkCode == vkRight || kb.vkCode == vkDown) {
		if fg, ok := foregroundExplorerHWND(); ok {
			go m.followArrowNavigation(fg)
		}
		ret, _, _ := procCallNextHookEx.Call(0, 0, wParam, lParam)
		return ret
	}

	if kb.vkCode == vkSpace {
		switch wParam {
		case wmKeyDown:
			if m.shouldIgnore != nil && m.shouldIgnore() {
				ret, _, _ := procCallNextHookEx.Call(0, 0, wParam, lParam)
				return ret
			}
			if hasAnyModifierDown() {
				ret, _, _ := procCallNextHookEx.Call(0, 0, wParam, lParam)
				return ret
			}
			if m.spaceDown.Load() {
				if m.spaceOpen.Load() {
					return 1
				}
				ret, _, _ := procCallNextHookEx.Call(0, 0, wParam, lParam)
				return ret
			}
			m.spaceDown.Store(true)
			if m.spaceOpen.Load() {
				m.spaceGen.Add(1)
				m.spaceOpen.Store(false)
				mygo.RunOnMain(m.Hide)
				return 1
			}
			if fg, ok := foregroundExplorerHWND(); ok && !isExplorerTextInputFocused() {
				if reply, submitted := m.submitExplorerLookup(fg); submitted {
					select {
					case path, valid := <-reply:
						if valid && path != "" {
							m.spaceGen.Add(1)
							m.spaceOpen.Store(true)
							mygo.RunOnMain(func() { m.Show(path) })
							return 1
						}
					case <-time.After(spaceFastHookTimeout):
						gen := m.spaceGen.Add(1)
						go m.finishSlowSpaceLookup(reply, fg, gen)
					}
				}
			}
		case wmKeyUp:
			m.spaceDown.Store(false)
			if m.spaceOpen.Load() {
				return 1
			}
		}
	}

	ret, _, _ := procCallNextHookEx.Call(0, 0, wParam, lParam)
	return ret
}

func (m *spaceHookManager) submitExplorerLookup(hwnd uintptr) (chan string, bool) {
	if m.closed.Load() {
		return nil, false
	}
	reqCh := m.staReq
	if reqCh == nil {
		return nil, false
	}
	// Replace any unconsumed stale lookup so rapid keypresses don't queue behind COM stalls.
	select {
	case stale := <-reqCh:
		close(stale.reply)
	default:
	}
	reply := make(chan string, 1)
	select {
	case reqCh <- spaceLookupReq{hwnd: hwnd, reply: reply}:
		return reply, true
	default:
		return nil, false
	}
}

func (m *spaceHookManager) lookupExplorerPath(hwnd uintptr, timeout time.Duration) string {
	reply, ok := m.submitExplorerLookup(hwnd)
	if !ok {
		return ""
	}
	select {
	case p := <-reply:
		return p
	case <-time.After(timeout):
		if m.logf != nil {
			m.logf("viewer space preview selection lookup timed out (%v)", timeout)
		}
		return ""
	}
}

func (m *spaceHookManager) finishSlowSpaceLookup(reply chan string, fgHWND uintptr, gen int64) {
	var path string
	select {
	case p, ok := <-reply:
		if !ok || p == "" {
			return
		}
		path = p
	case <-time.After(spaceAsyncHookTimeout):
		if m.logf != nil {
			m.logf("viewer space preview async lookup timed out")
		}
		return
	}
	if m.closed.Load() || !m.enabled.Load() || m.spaceGen.Load() != gen || m.spaceOpen.Load() {
		return
	}
	if m.shouldIgnore != nil && m.shouldIgnore() {
		return
	}
	curFG, ok := foregroundExplorerHWND()
	if !ok || curFG != fgHWND || isExplorerTextInputFocused() {
		return
	}
	m.spaceOpen.Store(true)
	mygo.RunOnMain(func() {
		if m.spaceOpen.Load() && m.spaceGen.Load() == gen {
			m.Show(path)
		}
	})
}

func (m *spaceHookManager) followArrowNavigation(fgHWND uintptr) {
	time.Sleep(55 * time.Millisecond)
	if !m.enabled.Load() || !m.spaceOpen.Load() {
		return
	}
	curFG, ok := foregroundExplorerHWND()
	if !ok || curFG != fgHWND {
		return
	}
	path := m.lookupExplorerPath(fgHWND, spaceArrowTimeout)
	if path == "" {
		return
	}
	mygo.RunOnMain(func() {
		if m.spaceOpen.Load() && !strings.EqualFold(path, m.curPath) {
			m.Show(path)
		}
	})
}

func (m *spaceHookManager) cancelPendingShow() {
	m.pendingShowSeq = 0
	if m.pendingShowTimer != nil {
		m.pendingShowTimer.Stop()
		m.pendingShowTimer = nil
	}
}

func (m *spaceHookManager) schedulePendingShow(seq int64, delay time.Duration) {
	m.cancelPendingShow()
	m.pendingShowSeq = seq
	m.pendingShowTimer = time.AfterFunc(delay, func() {
		if m.closed.Load() || m.headless {
			return
		}
		mygo.RunOnMain(func() {
			if m.closed.Load() || m.pendingShowSeq != seq || !m.active.Load() {
				return
			}
			m.cancelPendingShow()
			m.showWindow()
		})
	})
}

func (m *spaceHookManager) cancelCloakedReveal() {
	m.revealGen++
	m.revealPending = false
	wasCloaked := m.revealCloaked
	m.revealCloaked = false
	if m.revealTimer != nil {
		m.revealTimer.Stop()
		m.revealTimer = nil
	}
	if wasCloaked && !m.headless && m.win != nil && !m.win.IsDestroyed() {
		setWindowCloak(m.win.NativeHandle(), false)
	}
}

func (m *spaceHookManager) beginCloakedReveal(hwnd uintptr) {
	m.revealGen++
	gen := m.revealGen
	if m.revealTimer != nil {
		m.revealTimer.Stop()
		m.revealTimer = nil
	}
	if hwnd != 0 && setWindowCloak(hwnd, true) {
		m.revealCloaked = true
		m.revealPending = true
		m.revealTimer = time.AfterFunc(250*time.Millisecond, func() {
			if m.closed.Load() || m.headless {
				return
			}
			mygo.RunOnMain(func() {
				m.finishCloakedReveal(gen)
			})
		})
		return
	}
	m.revealCloaked = false
	m.revealPending = false
}

func (m *spaceHookManager) finishCloakedReveal(gen int64) {
	if gen != m.revealGen || !m.revealCloaked {
		return
	}
	m.revealPending = false
	m.revealCloaked = false
	if m.revealTimer != nil {
		m.revealTimer.Stop()
		m.revealTimer = nil
	}
	if m.win != nil && !m.win.IsDestroyed() {
		hwnd := m.win.NativeHandle()
		flushWindowGDI()
		setWindowCloak(hwnd, false)
	}
}

func (m *spaceHookManager) Show(path string) {
	if path == "" || m.closed.Load() {
		return
	}
	samePath := m.curPath != "" && strings.EqualFold(filepath.Clean(m.curPath), filepath.Clean(path))
	m.active.Store(true)
	m.curPath = path
	m.loading = true
	seq := m.seq.Add(1)
	if !samePath {
		if m.bmp != nil {
			m.bmp.ReleasePixels()
			m.bmp = nil
		}
		m.srcW = 0
		m.srcH = 0
	}
	m.cancelPendingShow()
	if !m.headless {
		if m.win == nil || m.win.IsDestroyed() || !m.win.IsVisible() {
			m.schedulePendingShow(seq, 80*time.Millisecond)
		} else {
			m.showWindow()
		}
	}
	go func() {
		bmp, _, sw, sh, _, _, err := DecodePreview(path, spacePreviewMaxDim, 0, false)
		if m.headless || m.closed.Load() {
			if bmp != nil {
				bmp.ReleasePixels()
			}
			return
		}
		mygo.RunOnMain(func() {
			if !m.active.Load() || m.seq.Load() != seq || m.curPath != path {
				if bmp != nil {
					bmp.ReleasePixels()
				}
				return
			}
			if err != nil || bmp == nil {
				m.Hide()
				return
			}
			if m.bmp != nil && m.bmp != bmp {
				m.bmp.ReleasePixels()
			}
			m.bmp = bmp
			m.srcW = sw
			m.srcH = sh
			m.loading = false
			m.cancelPendingShow()
			m.showWindow()
		})
	}()
}

func (m *spaceHookManager) Hide() {
	m.cancelPendingShow()
	m.seq.Add(1)
	m.spaceGen.Add(1)
	m.active.Store(false)
	m.spaceOpen.Store(false)
	m.loading = false
	m.curPath = ""
	if m.win != nil && !m.win.IsDestroyed() {
		m.win.Hide()
	}
	m.cancelCloakedReveal()
	if m.bmp != nil {
		m.bmp.ReleasePixels()
		m.bmp = nil
	}
	m.srcW = 0
	m.srcH = 0
}

func (m *spaceHookManager) showWindow() {
	if m.headless || m.closed.Load() || !m.active.Load() {
		return
	}
	if m.bmp == nil && !m.loading {
		return
	}
	w, h := 720, 540
	if m.srcW > 0 && m.srcH > 0 && m.srcH > m.srcW {
		w, h = 480, 640
	}
	x, y := spacePreviewPosition(w, h)
	if m.win == nil || m.win.IsDestroyed() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           i18n.S("PureImage 预览", "PureImage Preview"),
			Width:           w,
			Height:          h,
			X:               x,
			Y:               y,
			Hidden:          true,
			Frameless:       true,
			Transparent:     true,
			Vibrancy:        mygo.VibrancyMica,
			BackgroundColor: "#00000000",
			AlwaysOnTop:     true,
			SkipTaskbar:     true,
			CornerRadius:    8,
			Content:         ui.View(m.view),
		})
		_ = win.SetIcon(viewerIconPNG)
		win.OnClosed(func() {
			if m.win == win {
				m.win = nil
			}
			m.spaceOpen.Store(false)
			m.active.Store(false)
			m.loading = false
		})
		m.win = win
		m.winX, m.winY, m.winW, m.winH = x, y, w, h
		win.ShowInactive()
	} else {
		wasHidden := !m.win.IsVisible()
		if m.winW != w || m.winH != h || m.winX != x || m.winY != y {
			m.win.SetBounds(mygo.Rectangle{X: x, Y: y, Width: w, Height: h})
			m.winX, m.winY, m.winW, m.winH = x, y, w, h
		}
		if wasHidden {
			m.beginCloakedReveal(m.win.NativeHandle())
			m.win.ShowInactive()
		}
	}
	m.win.Invalidate()
}

func (m *spaceHookManager) view(c *ui.Context) {
	pal := pureui.ApplyTheme(c)
	if c.Shortcut(0, ui.KeyEscape) {
		m.Hide()
		return
	}
	shellBg := pal.BgElevated
	if pal.Vibrant {
		shellBg = ui.Transparent
	}
	ui.Box(c).Fill().Background(shellBg).Border(1, pal.BorderStrong).InsetShadow(0, 1, 0, 0, pal.Specular).Radius(8).Clip().Children(func() {
		if m.bmp != nil {
			ui.Image(c, m.bmp).Fit(ui.Contain).Fill()
		} else if m.loading {
			ui.Column(c).Fill().Center().Children(func() {
				ui.Text(c, i18n.S("加载中...", "Loading...")).FontSize(13).TextColor(pal.TextMuted)
			})
		}
	})
	if m.curPath != "" {
		cc := chromeColorsFor(pal)
		ui.Overlay(c, func() {
			ui.Box(c).
				Absolute().Left(12).Top(12).
				Padding(6, 10).
				Material(pureui.HudGlass(cc.menuBg)).
				Border(1, cc.menuBorder).
				Radius(6).
				Children(func() {
					label := filepath.Base(m.curPath)
					if m.srcW > 0 && m.srcH > 0 {
						label = fmt.Sprintf("%s · %d×%d", label, m.srcW, m.srcH)
					}
					ui.Text(c, label).FontSize(12).TextColor(cc.text)
				})
		})
	}
	if !m.headless && m.revealPending {
		m.revealPending = false
		gen := m.revealGen
		go func() {
			if m.closed.Load() {
				return
			}
			mygo.RunOnMain(func() {
				m.finishCloakedReveal(gen)
			})
		}()
	}
}

func hasAnyModifierDown() bool {
	for _, vk := range []uintptr{vkControl, vkShift, vkMenu, vkLWin, vkRWin} {
		state, _, _ := procGetAsyncKeyState.Call(vk)
		if uint16(state)&0x8000 != 0 {
			return true
		}
	}
	return false
}

func foregroundExplorerHWND() (uintptr, bool) {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return 0, false
	}
	class := windowClassName(hwnd)
	if class == "CabinetWClass" || class == "ExploreWClass" {
		return hwnd, true
	}
	return 0, false
}

func isExplorerForeground() bool {
	_, ok := foregroundExplorerHWND()
	return ok
}

func isExplorerTextInputFocused() bool {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return false
	}
	tid, _, _ := procGetWindowThreadProcess.Call(hwnd, 0)
	if tid == 0 {
		return false
	}
	var gti guiThreadInfo
	gti.cbSize = uint32(unsafe.Sizeof(gti))
	ok, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&gti)))
	if ok == 0 || gti.hwndFocus == 0 {
		return false
	}
	switch windowClassName(gti.hwndFocus) {
	case "Edit", "RICHEDIT50W", "RichEditD2DPT", "SearchEditBoxWrapperClass":
		return true
	}
	return false
}

func windowClassName(hwnd uintptr) string {
	var buf [256]uint16
	n, _, _ := procGetClassName.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 256)
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

type explorerCOMClient struct {
	unknown *ole.IUnknown
	disp    *ole.IDispatch
}

func (c *explorerCOMClient) ensure() (*ole.IDispatch, error) {
	if c.disp != nil {
		return c.disp, nil
	}
	unknown, err := oleutil.CreateObject("Shell.Application")
	if err != nil {
		return nil, err
	}
	disp, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		unknown.Release()
		return nil, err
	}
	c.unknown = unknown
	c.disp = disp
	return disp, nil
}

func (c *explorerCOMClient) reset() {
	if c.disp != nil {
		c.disp.Release()
		c.disp = nil
	}
	if c.unknown != nil {
		c.unknown.Release()
		c.unknown = nil
	}
}

func clearExplorerVariant(v *ole.VARIANT) {
	if v != nil {
		_ = v.Clear()
	}
}

func getDispatchIntProp(disp *ole.IDispatch, name string) (int, bool) {
	v, err := oleutil.GetProperty(disp, name)
	if err != nil || v == nil {
		clearExplorerVariant(v)
		return 0, false
	}
	defer clearExplorerVariant(v)
	return variantInt(v), true
}

func explorerSelectedPathCOM(client *explorerCOMClient, targetHWND uintptr) string {
	disp, err := client.ensure()
	if err != nil {
		return ""
	}
	wv, err := oleutil.CallMethod(disp, "Windows")
	if err != nil {
		client.reset()
		disp, err = client.ensure()
		if err != nil {
			return ""
		}
		wv, err = oleutil.CallMethod(disp, "Windows")
		if err != nil {
			clearExplorerVariant(wv)
			client.reset()
			return ""
		}
	}
	if wv == nil {
		return ""
	}
	defer clearExplorerVariant(wv)

	windows := wv.ToIDispatch()
	if windows == nil {
		return ""
	}
	count, ok := getDispatchIntProp(windows, "Count")
	if !ok || count <= 0 {
		return ""
	}
	if targetHWND == 0 {
		targetHWND, _, _ = procGetForegroundWindow.Call()
	}
	for i := 0; i < count; i++ {
		if p := explorerWindowImagePath(windows, i, targetHWND); p != "" {
			return p
		}
	}
	return ""
}

func explorerWindowImagePath(windows *ole.IDispatch, index int, targetHWND uintptr) string {
	iv, err := oleutil.CallMethod(windows, "Item", index)
	if err != nil || iv == nil {
		clearExplorerVariant(iv)
		return ""
	}
	defer clearExplorerVariant(iv)

	browser := iv.ToIDispatch()
	if browser == nil {
		return ""
	}
	bh, ok := getDispatchIntProp(browser, "HWND")
	if !ok {
		return ""
	}
	if targetHWND != 0 && bh != int(targetHWND) {
		return ""
	}
	dv, err := oleutil.GetProperty(browser, "Document")
	if err != nil || dv == nil {
		clearExplorerVariant(dv)
		return ""
	}
	defer clearExplorerVariant(dv)

	doc := dv.ToIDispatch()
	if doc == nil {
		return ""
	}
	sv, err := oleutil.CallMethod(doc, "SelectedItems")
	if err != nil || sv == nil {
		clearExplorerVariant(sv)
		return ""
	}
	defer clearExplorerVariant(sv)

	items := sv.ToIDispatch()
	if items == nil {
		return ""
	}
	n, ok := getDispatchIntProp(items, "Count")
	if !ok || n <= 0 {
		return ""
	}
	for j := 0; j < n; j++ {
		if p := explorerItemImagePath(items, j); p != "" {
			return p
		}
	}
	return ""
}

func explorerItemImagePath(items *ole.IDispatch, index int) string {
	fv, err := oleutil.CallMethod(items, "Item", index)
	if err != nil || fv == nil {
		clearExplorerVariant(fv)
		return ""
	}
	defer clearExplorerVariant(fv)

	item := fv.ToIDispatch()
	if item == nil {
		return ""
	}
	pv, err := oleutil.GetProperty(item, "Path")
	if err != nil || pv == nil {
		clearExplorerVariant(pv)
		return ""
	}
	defer clearExplorerVariant(pv)
	p := pv.ToString()
	if IsImagePath(p) {
		return p
	}
	return ""
}

func variantInt(v *ole.VARIANT) int {
	if v == nil {
		return 0
	}
	switch x := v.Value().(type) {
	case int32:
		return int(x)
	case int64:
		return int(x)
	case int:
		return x
	case uint32:
		return int(x)
	}
	return 0
}

func spacePreviewPosition(w, h int) (int, int) {
	fg, _, _ := procGetForegroundWindow.Call()
	var r winRect
	if fg != 0 {
		_, _, _ = procGetWindowRect.Call(fg, uintptr(unsafe.Pointer(&r)))
	}
	sw, _, _ := procGetSystemMetrics.Call(0)
	sh, _, _ := procGetSystemMetrics.Call(1)
	x := int(r.rightRect()) + 16
	if x+w > int(sw) {
		x = int(r.Left) - w - 16
	}
	if x < 0 {
		x = int(sw) - w - 24
	}
	y := int(r.Top) + 80
	if y+h > int(sh) {
		y = int(sh) - h - 24
	}
	if y < 0 {
		y = 24
	}
	return x, y
}

func (r winRect) rightRect() int32 { return r.Right }
