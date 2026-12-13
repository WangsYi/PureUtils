//go:build windows

package platform

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procFindWindowW                 = user32.NewProc("FindWindowW")
	procRegisterWindowMessageW      = user32.NewProc("RegisterWindowMessageW")
	procChangeWindowMessageFilter   = user32.NewProc("ChangeWindowMessageFilter")
	procChangeWindowMessageFilterEx = user32.NewProc("ChangeWindowMessageFilterEx")
)

const (
	msgfltAdd    = 1
	msgfltAllow  = 1
	wsOverlapped = 0

	taskbarWatcherClass = "PureUtilsTaskbarWatcher"
)

func registerWindowMessage(name string) uint32 {
	p := Utf16Ptr(name)
	if p == nil {
		return 0
	}
	r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	return uint32(r)
}

// RegisterTaskbarCreatedMessage returns the session-wide Windows message ID
// broadcast when Explorer (re)creates the taskbar notification area.
func RegisterTaskbarCreatedMessage() uint32 {
	return registerWindowMessage("TaskbarCreated")
}

// ShellTrayWindow returns the primary Windows taskbar window handle, or 0 if unavailable.
func ShellTrayWindow() HWND {
	cls := Utf16Ptr("Shell_TrayWnd")
	if cls == nil {
		return 0
	}
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	runtime.KeepAlive(cls)
	return HWND(h)
}

var (
	allowTaskbarEnumMu   sync.Mutex
	allowTaskbarPID      uint32
	allowTaskbarMsgs     []uint32
	allowTaskbarEnumOnce sync.Once
	allowTaskbarEnumCB   uintptr
)

func initAllowTaskbarEnumCB() {
	allowTaskbarEnumOnce.Do(func() {
		allowTaskbarEnumCB = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
			var pid uint32
			procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if pid != 0 && pid == allowTaskbarPID {
				allowMessagesForWindow(HWND(hwnd), allowTaskbarMsgs)
			}
			return 1
		})
	})
}

func allowMessagesForWindow(hwnd HWND, msgs []uint32) {
	if hwnd == 0 || procChangeWindowMessageFilterEx.Find() != nil {
		return
	}
	for _, msg := range msgs {
		if msg != 0 {
			procChangeWindowMessageFilterEx.Call(uintptr(hwnd), uintptr(msg), msgfltAllow, 0)
		}
	}
}

// AllowTaskbarMessages exempts TaskbarCreated and TaskbarButtonCreated from UIPI
// filtering so elevated processes receive taskbar rebuild notifications from Explorer.
func AllowTaskbarMessages() {
	var msgs []uint32
	for _, name := range []string{"TaskbarCreated", "TaskbarButtonCreated"} {
		if m := registerWindowMessage(name); m != 0 {
			msgs = append(msgs, m)
		}
	}
	if len(msgs) == 0 {
		return
	}

	if procChangeWindowMessageFilter.Find() == nil {
		for _, m := range msgs {
			procChangeWindowMessageFilter.Call(uintptr(m), msgfltAdd)
		}
	}

	if procChangeWindowMessageFilterEx.Find() != nil {
		return
	}
	initAllowTaskbarEnumCB()
	pidRaw, _, _ := procGetCurrentProcessID.Call()
	pid := uint32(pidRaw)
	if pid == 0 {
		return
	}

	allowTaskbarEnumMu.Lock()
	allowTaskbarPID = pid
	allowTaskbarMsgs = msgs
	procEnumWindows.Call(allowTaskbarEnumCB, 0)
	allowTaskbarMsgs = nil
	allowTaskbarEnumMu.Unlock()
}

var (
	taskbarWatchers         sync.Map
	taskbarWatcherCBOnce    sync.Once
	taskbarWatcherCB        uintptr
	taskbarWatcherClassOnce sync.Once
	taskbarWatcherClassErr  error
)

func initTaskbarWatcherCB() {
	taskbarWatcherCBOnce.Do(func() {
		taskbarWatcherCB = syscall.NewCallback(func(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
			switch msg {
			case WM_CLOSE:
				procDestroyWindow.Call(hwnd)
				return 0
			case WM_DESTROY:
				procPostQuitMessage.Call(0)
				return 0
			}
			if v, ok := taskbarWatchers.Load(hwnd); ok {
				w := v.(*TaskbarWatcher)
				if w.msgID != 0 && msg == w.msgID {
					select {
					case w.notifyCh <- struct{}{}:
					default:
					}
					return 0
				}
			}
			r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wparam, lparam)
			return r
		})
	})
}

func registerTaskbarWatcherClass() error {
	taskbarWatcherClassOnce.Do(func() {
		initTaskbarWatcherCB()
		hInstance, _, _ := procGetModuleHandleW.Call(0)
		clsPtr := Utf16Ptr(taskbarWatcherClass)
		wc := WndClassEx{
			CbSize:        uint32(unsafe.Sizeof(WndClassEx{})),
			LpfnWndProc:   taskbarWatcherCB,
			HInstance:     HINSTANCE(hInstance),
			LpszClassName: clsPtr,
		}
		r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		runtime.KeepAlive(clsPtr)
		if r == 0 {
			if errno, ok := err.(syscall.Errno); ok && errno == 1410 {
				return
			}
			taskbarWatcherClassErr = fmt.Errorf("RegisterClassEx(%s): %w", taskbarWatcherClass, err)
		}
	})
	return taskbarWatcherClassErr
}

// TaskbarWatcher listens on a hidden top-level window for TaskbarCreated broadcasts
// and invokes its callback on a dedicated dispatcher goroutine without blocking WndProc.
type TaskbarWatcher struct {
	hwnd      HWND
	msgID     uint32
	onCreated func()
	notifyCh  chan struct{}
	stopCh    chan struct{}
	loopDone  chan struct{}
	dispDone  chan struct{}
	closeOnce sync.Once
}

// WatchTaskbarCreated starts listening for Explorer TaskbarCreated broadcasts.
func WatchTaskbarCreated(onCreated func()) (*TaskbarWatcher, error) {
	wmTaskbarCreated := RegisterTaskbarCreatedMessage()
	if wmTaskbarCreated == 0 {
		return nil, fmt.Errorf("RegisterWindowMessageW(TaskbarCreated) returned 0")
	}
	if err := registerTaskbarWatcherClass(); err != nil {
		return nil, err
	}

	w := &TaskbarWatcher{
		msgID:     wmTaskbarCreated,
		onCreated: onCreated,
		notifyCh:  make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
		loopDone:  make(chan struct{}),
		dispDone:  make(chan struct{}),
	}
	ready := make(chan error, 1)
	go w.runLoop(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	go w.runDispatch()
	return w, nil
}

// HWND returns the hidden top-level watcher window handle.
func (w *TaskbarWatcher) HWND() HWND {
	if w == nil {
		return 0
	}
	return w.hwnd
}

// Close stops the watcher window and waits for its message loop and dispatcher to exit.
func (w *TaskbarWatcher) Close() {
	if w == nil || w.hwnd == 0 {
		return
	}
	w.closeOnce.Do(func() {
		close(w.stopCh)
		procPostMessageW.Call(uintptr(w.hwnd), WM_CLOSE, 0, 0)
		<-w.loopDone
		<-w.dispDone
	})
}

func (w *TaskbarWatcher) runLoop(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	clsPtr := Utf16Ptr(taskbarWatcherClass)
	titlePtr := Utf16Ptr("")
	// Top-level hidden window (parent=0, never shown) rather than HWND_MESSAGE so
	// Windows delivers HWND_BROADCAST TaskbarCreated notifications to this window.
	hwnd, _, err := procCreateWindowExW.Call(
		WS_EX_TOOLWINDOW,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsOverlapped,
		0, 0, 0, 0,
		0,
		0,
		hInstance,
		0,
	)
	runtime.KeepAlive(clsPtr)
	runtime.KeepAlive(titlePtr)
	if hwnd == 0 {
		close(w.loopDone)
		ready <- fmt.Errorf("CreateWindowExW(%s): %w", taskbarWatcherClass, err)
		return
	}

	w.hwnd = HWND(hwnd)
	taskbarWatchers.Store(hwnd, w)
	AllowTaskbarMessages()
	allowMessagesForWindow(HWND(hwnd), []uint32{w.msgID, registerWindowMessage("TaskbarButtonCreated")})
	ready <- nil

	var msg Msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	taskbarWatchers.Delete(hwnd)
	close(w.loopDone)
}

func (w *TaskbarWatcher) runDispatch() {
	defer close(w.dispDone)
	for {
		select {
		case <-w.stopCh:
			return
		case <-w.notifyCh:
			select {
			case <-w.stopCh:
				return
			default:
			}
			if w.onCreated != nil {
				w.onCreated()
			}
		}
	}
}
