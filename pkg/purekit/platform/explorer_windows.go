//go:build windows

package platform

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"

	"pureutils/pkg/purekit/core"
)

type guiThreadInfo struct {
	cbSize        uint32
	flags         uint32
	hwndActive    uintptr
	hwndFocus     uintptr
	hwndCapture   uintptr
	hwndMenuOwner uintptr
	hwndMoveSize  uintptr
	hwndCaret     uintptr
	rcCaret       Rect
}

type explorerReply struct {
	paths []string
	err   error
}

type explorerRequest struct {
	hwnd  HWND
	reply chan explorerReply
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
		return nil, fmt.Errorf("Shell.Application: %w", err)
	}
	disp, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		unknown.Release()
		return nil, fmt.Errorf("IDispatch: %w", err)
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

var (
	explorerSTAOnce sync.Once
	explorerSTAReq  chan explorerRequest
)

func ensureExplorerSTA() {
	explorerSTAOnce.Do(func() {
		ch := make(chan explorerRequest, 8)
		explorerSTAReq = ch
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			_ = ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
			defer ole.CoUninitialize()

			var client explorerCOMClient
			defer client.reset()
			for req := range ch {
				func(r explorerRequest) {
					defer func() {
						if rec := recover(); rec != nil {
							client.reset()
							r.reply <- explorerReply{err: fmt.Errorf("explorer COM panic: %v", rec)}
						}
					}()
					paths, err := explorerSelectedPathsCOM(&client, r.hwnd)
					r.reply <- explorerReply{paths: paths, err: err}
				}(req)
			}
		}()
	})
}

func WindowClassName(hwnd HWND) string {
	if hwnd == 0 {
		return ""
	}
	var buf [256]uint16
	n, _, _ := procGetClassNameW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func isExplorerClassName(class string) bool {
	c := strings.TrimSpace(class)
	return c == "CabinetWClass" || c == "ExploreWClass"
}

func isTextInputClassName(class string) bool {
	switch strings.TrimSpace(class) {
	case "Edit", "RICHEDIT50W", "RichEditD2DPT", "SearchEditBoxWrapperClass":
		return true
	default:
		return false
	}
}

// IsExplorerForeground reports whether a Windows File Explorer window is active.
func IsExplorerForeground() bool {
	return isExplorerClassName(WindowClassName(ForegroundWindow()))
}

// IsExplorerTextInputFocused reports whether the user is currently typing in
// an Explorer rename box, address bar, or search box.
func IsExplorerTextInputFocused() bool {
	fg := ForegroundWindow()
	if fg == 0 {
		return false
	}
	var tid uintptr
	tid, _, _ = procGetWindowThreadProcessID.Call(uintptr(fg), 0)
	if tid == 0 {
		return false
	}
	var gti guiThreadInfo
	gti.cbSize = uint32(unsafe.Sizeof(gti))
	ok, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&gti)))
	if ok == 0 || gti.hwndFocus == 0 {
		return false
	}
	return isTextInputClassName(WindowClassName(HWND(gti.hwndFocus)))
}

// ForegroundWindowRect returns the bounding rectangle of the current foreground
// window, useful for positioning contextual popups near Explorer.
func ForegroundWindowRect() (core.RectI, bool) {
	fg := ForegroundWindow()
	if fg == 0 {
		return core.RectI{}, false
	}
	return windowVisibleRect(uintptr(fg))
}

// ExplorerSelectedFiles returns all selected file/folder paths from the active
// Windows File Explorer window via STA COM Shell.Application, or nil if the
// foreground window is not Explorer or has no selection.
func ExplorerSelectedFiles() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()
	return ExplorerSelectedFilesContext(ctx)
}

// ExplorerSelectedFilesContext returns all selected paths in the foreground
// File Explorer window, respecting ctx cancellation.
func ExplorerSelectedFilesContext(ctx context.Context) ([]string, error) {
	return ExplorerSelectedFilesForWindow(ctx, ForegroundWindow())
}

// ExplorerSelectedFilesForWindow returns all selected paths in the specified
// File Explorer window hwnd, respecting ctx cancellation.
func ExplorerSelectedFilesForWindow(ctx context.Context, hwnd HWND) ([]string, error) {
	if hwnd == 0 || !isExplorerClassName(WindowClassName(hwnd)) {
		return nil, nil
	}
	ensureExplorerSTA()
	replyCh := make(chan explorerReply, 1)
	select {
	case explorerSTAReq <- explorerRequest{hwnd: hwnd, reply: replyCh}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case rep := <-replyCh:
		return rep.paths, rep.err
	case <-ctx.Done():
		return nil, ctx.Err()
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

func explorerSelectedPathsCOM(client *explorerCOMClient, targetHWND HWND) ([]string, error) {
	disp, err := client.ensure()
	if err != nil {
		return nil, err
	}
	wv, err := oleutil.CallMethod(disp, "Windows")
	if err != nil {
		client.reset()
		disp, err = client.ensure()
		if err != nil {
			return nil, err
		}
		wv, err = oleutil.CallMethod(disp, "Windows")
		if err != nil {
			clearExplorerVariant(wv)
			client.reset()
			return nil, fmt.Errorf("Shell.Windows: %w", err)
		}
	}
	if wv == nil {
		return nil, nil
	}
	defer clearExplorerVariant(wv)

	windows := wv.ToIDispatch()
	if windows == nil {
		return nil, nil
	}
	count, ok := getDispatchIntProp(windows, "Count")
	if !ok || count <= 0 {
		return nil, nil
	}

	var rawPaths []string
	for i := 0; i < count; i++ {
		rawPaths = append(rawPaths, explorerWindowSelectedPaths(windows, i, targetHWND)...)
		if len(rawPaths) > 0 {
			break
		}
	}
	return normalizeSelectedPaths(rawPaths), nil
}

func explorerWindowSelectedPaths(windows *ole.IDispatch, index int, targetHWND HWND) []string {
	iv, err := oleutil.CallMethod(windows, "Item", index)
	if err != nil || iv == nil {
		clearExplorerVariant(iv)
		return nil
	}
	defer clearExplorerVariant(iv)

	browser := iv.ToIDispatch()
	if browser == nil {
		return nil
	}
	bh, ok := getDispatchIntProp(browser, "HWND")
	if !ok {
		return nil
	}
	if targetHWND != 0 && bh != int(targetHWND) {
		return nil
	}
	dv, err := oleutil.GetProperty(browser, "Document")
	if err != nil || dv == nil {
		clearExplorerVariant(dv)
		return nil
	}
	defer clearExplorerVariant(dv)

	doc := dv.ToIDispatch()
	if doc == nil {
		return nil
	}
	sv, err := oleutil.CallMethod(doc, "SelectedItems")
	if err != nil || sv == nil {
		clearExplorerVariant(sv)
		return nil
	}
	defer clearExplorerVariant(sv)

	items := sv.ToIDispatch()
	if items == nil {
		return nil
	}
	n, ok := getDispatchIntProp(items, "Count")
	if !ok || n <= 0 {
		return nil
	}
	rawPaths := make([]string, 0, n)
	for j := 0; j < n; j++ {
		if p := explorerItemPath(items, j); p != "" {
			rawPaths = append(rawPaths, p)
		}
	}
	return rawPaths
}

func explorerItemPath(items *ole.IDispatch, index int) string {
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
	return pv.ToString()
}

func normalizeSelectedPaths(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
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
