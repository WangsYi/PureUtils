//go:build windows

package purezip

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"

	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/purezip/archive"
)

const hasNativeZipDrag = true

const (
	oleCFHDrop         = 15
	oleAspectContent   = 1
	oleTymedHGlobal    = 1
	oleDropEffectCopy  = 1
	oleHresultOK       = 0
	oleHresultFalse    = 1
	oleENoInterface    = 0x80004002
	oleENotImpl        = 0x80004001
	oleEFail           = 0x80004005
	oleDVFormatEtc     = 0x80040064
	oleSameFormatEtc   = 0x00040130
	oleAdviseNotSupp   = 0x80040003
	oleDragDrop        = 0x00040100
	oleDragCancel      = 0x00040101
	oleDragDefaultCurs = 0x00040102
	oleRPCChangedMode  = 0x80010106

	gmemMoveableZero = 0x0042
	gaRoot           = 2
	vkLButton        = 0x01
	qsAllInput       = 0x04FF
	mwmoInputAvail   = 0x0004
	pmRemove         = 0x0001
	wmQuit           = 0x0012
	uiaListItemType  = 50007
)

var (
	dragModOle32    = windows.NewLazySystemDLL("ole32.dll")
	dragModOleAut32 = windows.NewLazySystemDLL("oleaut32.dll")
	dragModKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	dragModUser32   = windows.NewLazySystemDLL("user32.dll")
	dragModShell32  = windows.NewLazySystemDLL("shell32.dll")

	dragCoInitializeEx          = dragModOle32.NewProc("CoInitializeEx")
	dragCoUninitialize          = dragModOle32.NewProc("CoUninitialize")
	dragCoCreateInstance        = dragModOle32.NewProc("CoCreateInstance")
	dragDoDragDrop              = dragModOle32.NewProc("DoDragDrop")
	dragOleDuplicateData        = dragModOle32.NewProc("OleDuplicateData")
	dragReleaseStgMedium        = dragModOle32.NewProc("ReleaseStgMedium")
	dragCoTaskMemFree           = dragModOle32.NewProc("CoTaskMemFree")
	dragSysStringLen            = dragModOleAut32.NewProc("SysStringLen")
	dragSysFreeString           = dragModOleAut32.NewProc("SysFreeString")
	dragGlobalAlloc             = dragModKernel32.NewProc("GlobalAlloc")
	dragGlobalLock              = dragModKernel32.NewProc("GlobalLock")
	dragGlobalUnlock            = dragModKernel32.NewProc("GlobalUnlock")
	dragGlobalFree              = dragModKernel32.NewProc("GlobalFree")
	dragGetCursorPos            = dragModUser32.NewProc("GetCursorPos")
	dragWindowFromPoint         = dragModUser32.NewProc("WindowFromPoint")
	dragGetAncestor             = dragModUser32.NewProc("GetAncestor")
	dragGetParent               = dragModUser32.NewProc("GetParent")
	dragGetClassNameW           = dragModUser32.NewProc("GetClassNameW")
	dragGetWindowThreadProcId   = dragModUser32.NewProc("GetWindowThreadProcessId")
	dragGetAsyncKeyState        = dragModUser32.NewProc("GetAsyncKeyState")
	dragReleaseCapture          = dragModUser32.NewProc("ReleaseCapture")
	dragMsgWaitForMultipleObjs  = dragModUser32.NewProc("MsgWaitForMultipleObjectsEx")
	dragPeekMessageW            = dragModUser32.NewProc("PeekMessageW")
	dragTranslateMessage        = dragModUser32.NewProc("TranslateMessage")
	dragDispatchMessageW        = dragModUser32.NewProc("DispatchMessageW")
	dragPostQuitMessage         = dragModUser32.NewProc("PostQuitMessage")
	dragSHGetKnownFolderPath    = dragModShell32.NewProc("SHGetKnownFolderPath")
	dragQueryFileW              = dragModShell32.NewProc("DragQueryFileW")

	guidIUnknown        = windowsGUID(0x00000000, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46})
	guidIDataObject     = windowsGUID(0x0000010e, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46})
	guidIDropSource     = windowsGUID(0x00000121, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46})
	guidIEnumFormatEtc  = windowsGUID(0x00000103, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46})
	guidIServiceProv    = windowsGUID(0x6d5140c1, 0x7436, 0x11ce, [8]byte{0x80, 0x34, 0x00, 0xaa, 0x00, 0x60, 0x09, 0xfa})
	guidSIDTopLevelBrs  = windowsGUID(0x4c96be40, 0x915c, 0x11cf, [8]byte{0x99, 0xd3, 0x00, 0xaa, 0x00, 0x4a, 0xe8, 0x37})
	guidIShellBrowser   = windowsGUID(0x000214e2, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46})
	guidFOLDERIDDesktop = windowsGUID(0xb4bfcc3a, 0xdb2c, 0x424c, [8]byte{0xb0, 0x29, 0x7f, 0xe9, 0x9a, 0x87, 0xc6, 0x41})
	guidFOLDERIDPubDesk = windowsGUID(0xc4aa340d, 0xf20f, 0x4863, [8]byte{0xaf, 0xef, 0xf8, 0x7e, 0xf2, 0xe6, 0xba, 0x25})
	clsidCUIAutomation  = windowsGUID(0xff48dba4, 0x60ef, 0x4201, [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e})
	iidIUIAutomation    = windowsGUID(0x30cbe57d, 0xd9d0, 0x452a, [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee})

	oleVtblOnce       sync.Once
	oleDragDataVtbl   [12]uintptr
	oleDragSourceVtbl [5]uintptr
	oleFormatEnumVtbl [7]uintptr

	oleObjMu    sync.Mutex
	oleDragObjs = map[uintptr]*zipDragData{}
	oleDragSrcs = map[uintptr]*zipDragSource{}
	oleFmtEnums = map[uintptr]*zipFormatEnum{}
)

type winPoint struct {
	X, Y int32
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type oleFormatEtc struct {
	Format uint16
	Device uintptr
	Aspect uint32
	Index  int32
	Tymed  uint32
}

type oleStgMedium struct {
	Tymed         uint32
	Handle        uintptr
	UnkForRelease uintptr
}

type zipDragData struct {
	vtbl   *[12]uintptr
	refs   int32
	view   *zipView
	plan   zipDragPlan

	dropped atomic.Bool

	mu         sync.Mutex
	stubDir    string
	stubPaths  []string
	extracted  bool
	realPaths  []string
	extractErr error

	formats []uint16
	extra   map[uint16]oleStgMedium
}

type zipDragSource struct {
	vtbl       *[5]uintptr
	refs       int32
	data       *zipDragData
	lastEffect uint32
	directDest string
}

type zipFormatEnum struct {
	vtbl    *[7]uintptr
	refs    int32
	formats []oleFormatEtc
	n       int
}

func windowsGUID(d1 uint32, d2, d3 uint16, d4 [8]byte) windows.GUID {
	return windows.GUID{Data1: d1, Data2: d2, Data3: d3, Data4: d4}
}

func oleComCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Add(unsafe.Pointer(vtbl), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	var a [16]uintptr
	a[0] = obj
	n := copy(a[1:], args)
	r, _, _ := syscall.SyscallN(fn, a[:n+1]...)
	return r
}

func oleComRelease(obj uintptr) {
	if obj != 0 {
		oleComCall(obj, 2)
	}
}

func initZipDragVtables() {
	oleVtblOnce.Do(func() {
		query := func(this, riid, out uintptr, want windows.GUID, addRef func(uintptr) uintptr) uintptr {
			*(*uintptr)(unsafe.Pointer(out)) = 0
			iid := *(*windows.GUID)(unsafe.Pointer(riid))
			if iid != guidIUnknown && iid != want {
				return oleENoInterface
			}
			*(*uintptr)(unsafe.Pointer(out)) = this
			addRef(this)
			return oleHresultOK
		}
		notImpl2 := syscall.NewCallback(func(this, a, b uintptr) uintptr { return oleENotImpl })
		notImpl3 := syscall.NewCallback(func(this, a, b, c uintptr) uintptr { return oleENotImpl })
		adviseNotSupp := syscall.NewCallback(func(this, a, b, c, d uintptr) uintptr { return oleAdviseNotSupp })

		dataAddRef := func(this uintptr) uintptr {
			oleObjMu.Lock()
			d := oleDragObjs[this]
			if d != nil {
				d.refs++
				r := uintptr(d.refs)
				oleObjMu.Unlock()
				return r
			}
			oleObjMu.Unlock()
			return 0
		}
		oleDragDataVtbl = [12]uintptr{
			// IUnknown
			syscall.NewCallback(func(this, riid, out uintptr) uintptr {
				return query(this, riid, out, guidIDataObject, dataAddRef)
			}),
			syscall.NewCallback(dataAddRef),
			syscall.NewCallback(func(this uintptr) uintptr {
				oleObjMu.Lock()
				d := oleDragObjs[this]
				if d == nil {
					oleObjMu.Unlock()
					return 0
				}
				d.refs--
				refs := d.refs
				var extra map[uint16]oleStgMedium
				if refs == 0 {
					delete(oleDragObjs, this)
					extra = d.extra
					d.extra = nil
				}
				oleObjMu.Unlock()
				for _, m := range extra {
					dragReleaseStgMedium.Call(uintptr(unsafe.Pointer(&m)))
				}
				return uintptr(refs)
			}),
			// IDataObject::GetData
			syscall.NewCallback(func(this, fmtPtr, medPtr uintptr) uintptr {
				oleObjMu.Lock()
				d := oleDragObjs[this]
				oleObjMu.Unlock()
				if d == nil {
					return oleEFail
				}
				f := *(*oleFormatEtc)(unsafe.Pointer(fmtPtr))
				*(*oleStgMedium)(unsafe.Pointer(medPtr)) = oleStgMedium{}
				if f.Aspect != oleAspectContent || f.Index != -1 || f.Tymed&oleTymedHGlobal == 0 {
					return oleDVFormatEtc
				}
				d.mu.Lock()
				if m, ok := d.extra[f.Format]; ok {
					h, _, _ := dragOleDuplicateData.Call(m.Handle, uintptr(f.Format), 0)
					d.mu.Unlock()
					if h == 0 {
						return oleEFail
					}
					*(*oleStgMedium)(unsafe.Pointer(medPtr)) = oleStgMedium{Tymed: oleTymedHGlobal, Handle: h}
					return oleHresultOK
				}
				d.mu.Unlock()

				if f.Format != oleCFHDrop {
					return oleDVFormatEtc
				}
				paths, err := d.getDropPaths()
				if err != nil || len(paths) == 0 {
					return oleEFail
				}
				h := makeDropFilesHGlobal(paths)
				if h == 0 {
					return oleEFail
				}
				*(*oleStgMedium)(unsafe.Pointer(medPtr)) = oleStgMedium{Tymed: oleTymedHGlobal, Handle: h}
				return oleHresultOK
			}),
			notImpl2, // GetDataHere
			// QueryGetData
			syscall.NewCallback(func(this, fmtPtr uintptr) uintptr {
				oleObjMu.Lock()
				d := oleDragObjs[this]
				oleObjMu.Unlock()
				if d == nil {
					return oleDVFormatEtc
				}
				f := *(*oleFormatEtc)(unsafe.Pointer(fmtPtr))
				if f.Aspect != oleAspectContent || f.Index != -1 || f.Tymed&oleTymedHGlobal == 0 {
					return oleDVFormatEtc
				}
				if f.Format == oleCFHDrop {
					return oleHresultOK
				}
				d.mu.Lock()
				_, hasExtra := d.extra[f.Format]
				d.mu.Unlock()
				if hasExtra {
					return oleHresultOK
				}
				return oleDVFormatEtc
			}),
			// GetCanonicalFormatEtc
			syscall.NewCallback(func(this, in, out uintptr) uintptr {
				*(*oleFormatEtc)(unsafe.Pointer(out)) = *(*oleFormatEtc)(unsafe.Pointer(in))
				(*oleFormatEtc)(unsafe.Pointer(out)).Device = 0
				return oleSameFormatEtc
			}),
			// SetData
			syscall.NewCallback(func(this, fmtPtr, medPtr, owned uintptr) uintptr {
				oleObjMu.Lock()
				d := oleDragObjs[this]
				oleObjMu.Unlock()
				if d == nil {
					return oleEFail
				}
				f := *(*oleFormatEtc)(unsafe.Pointer(fmtPtr))
				m := *(*oleStgMedium)(unsafe.Pointer(medPtr))
				if f.Aspect != oleAspectContent || f.Index != -1 || m.Tymed != oleTymedHGlobal {
					return oleDVFormatEtc
				}
				if owned == 0 {
					h, _, _ := dragOleDuplicateData.Call(m.Handle, uintptr(f.Format), 0)
					if h == 0 {
						return oleEFail
					}
					m = oleStgMedium{Tymed: oleTymedHGlobal, Handle: h}
				}
				d.mu.Lock()
				if old, ok := d.extra[f.Format]; ok {
					dragReleaseStgMedium.Call(uintptr(unsafe.Pointer(&old)))
				}
				d.extra[f.Format] = m
				found := false
				for _, existing := range d.formats {
					if existing == f.Format {
						found = true
						break
					}
				}
				if !found {
					d.formats = append(d.formats, f.Format)
				}
				d.mu.Unlock()
				return oleHresultOK
			}),
			// EnumFormatEtc
			syscall.NewCallback(func(this, dir, out uintptr) uintptr {
				*(*uintptr)(unsafe.Pointer(out)) = 0
				if dir != 1 {
					return oleENotImpl
				}
				oleObjMu.Lock()
				d := oleDragObjs[this]
				oleObjMu.Unlock()
				if d == nil {
					return oleEFail
				}
				d.mu.Lock()
				fmts := make([]oleFormatEtc, 0, len(d.formats))
				for _, f := range d.formats {
					fmts = append(fmts, oleFormatEtc{Format: f, Aspect: oleAspectContent, Index: -1, Tymed: oleTymedHGlobal})
				}
				d.mu.Unlock()
				*(*uintptr)(unsafe.Pointer(out)) = newZipFormatEnum(fmts, 0)
				return oleHresultOK
			}),
			adviseNotSupp,
			notImpl2,
			notImpl3,
		}

		srcAddRef := func(this uintptr) uintptr {
			oleObjMu.Lock()
			s := oleDragSrcs[this]
			if s != nil {
				s.refs++
				r := uintptr(s.refs)
				oleObjMu.Unlock()
				return r
			}
			oleObjMu.Unlock()
			return 0
		}
		oleDragSourceVtbl = [5]uintptr{
			syscall.NewCallback(func(this, riid, out uintptr) uintptr {
				return query(this, riid, out, guidIDropSource, srcAddRef)
			}),
			syscall.NewCallback(srcAddRef),
			syscall.NewCallback(func(this uintptr) uintptr {
				oleObjMu.Lock()
				s := oleDragSrcs[this]
				if s == nil {
					oleObjMu.Unlock()
					return 0
				}
				s.refs--
				refs := s.refs
				if refs == 0 {
					delete(oleDragSrcs, this)
				}
				oleObjMu.Unlock()
				return uintptr(refs)
			}),
			// QueryContinueDrag
			syscall.NewCallback(func(this, escape, keys uintptr) uintptr {
				oleObjMu.Lock()
				s := oleDragSrcs[this]
				oleObjMu.Unlock()
				if s == nil || escape != 0 {
					return oleDragCancel
				}
				if keys&1 == 0 {
					pt, ok := currentCursorPoint()
					if ok && isOwnProcessPoint(pt) {
						return oleDragCancel
					}
					if ok && s.lastEffect != 0 {
						if dest := resolveExplorerDropTarget(pt); dest != "" {
							s.directDest = dest
							return oleDragCancel
						}
					}
					if s.data != nil {
						s.data.dropped.Store(true)
					}
					return oleDragDrop
				}
				return oleHresultOK
			}),
			// GiveFeedback
			syscall.NewCallback(func(this, effect uintptr) uintptr {
				oleObjMu.Lock()
				s := oleDragSrcs[this]
				oleObjMu.Unlock()
				if s != nil {
					s.lastEffect = uint32(effect)
				}
				return oleDragDefaultCurs
			}),
		}

		enumAddRef := func(this uintptr) uintptr {
			oleObjMu.Lock()
			e := oleFmtEnums[this]
			if e != nil {
				e.refs++
				r := uintptr(e.refs)
				oleObjMu.Unlock()
				return r
			}
			oleObjMu.Unlock()
			return 0
		}
		oleFormatEnumVtbl = [7]uintptr{
			syscall.NewCallback(func(this, riid, out uintptr) uintptr {
				return query(this, riid, out, guidIEnumFormatEtc, enumAddRef)
			}),
			syscall.NewCallback(enumAddRef),
			syscall.NewCallback(func(this uintptr) uintptr {
				oleObjMu.Lock()
				e := oleFmtEnums[this]
				if e == nil {
					oleObjMu.Unlock()
					return 0
				}
				e.refs--
				refs := e.refs
				if refs == 0 {
					delete(oleFmtEnums, this)
				}
				oleObjMu.Unlock()
				return uintptr(refs)
			}),
			syscall.NewCallback(func(this, count, out, fetched uintptr) uintptr {
				oleObjMu.Lock()
				e := oleFmtEnums[this]
				oleObjMu.Unlock()
				if e == nil {
					return oleEFail
				}
				n := min(int(count), len(e.formats)-e.n)
				if n > 0 {
					copy(unsafe.Slice((*oleFormatEtc)(unsafe.Pointer(out)), n), e.formats[e.n:e.n+n])
					e.n += n
				}
				if fetched != 0 {
					*(*uint32)(unsafe.Pointer(fetched)) = uint32(n)
				}
				if n < int(count) {
					return oleHresultFalse
				}
				return oleHresultOK
			}),
			syscall.NewCallback(func(this, count uintptr) uintptr {
				oleObjMu.Lock()
				e := oleFmtEnums[this]
				oleObjMu.Unlock()
				if e == nil {
					return oleEFail
				}
				n := min(int(count), len(e.formats)-e.n)
				e.n += n
				if n < int(count) {
					return oleHresultFalse
				}
				return oleHresultOK
			}),
			syscall.NewCallback(func(this uintptr) uintptr {
				oleObjMu.Lock()
				if e := oleFmtEnums[this]; e != nil {
					e.n = 0
				}
				oleObjMu.Unlock()
				return oleHresultOK
			}),
			syscall.NewCallback(func(this, out uintptr) uintptr {
				oleObjMu.Lock()
				e := oleFmtEnums[this]
				oleObjMu.Unlock()
				if e == nil {
					return oleEFail
				}
				*(*uintptr)(unsafe.Pointer(out)) = newZipFormatEnum(e.formats, e.n)
				return oleHresultOK
			}),
		}
	})
}

func newZipFormatEnum(formats []oleFormatEtc, n int) uintptr {
	cp := make([]oleFormatEtc, len(formats))
	copy(cp, formats)
	e := &zipFormatEnum{vtbl: &oleFormatEnumVtbl, refs: 1, formats: cp, n: n}
	p := uintptr(unsafe.Pointer(e))
	oleObjMu.Lock()
	oleFmtEnums[p] = e
	oleObjMu.Unlock()
	return p
}

func (d *zipDragData) getDropPaths() ([]string, error) {
	if !d.dropped.Load() {
		return d.ensureStubPaths()
	}
	return d.extractRealPaths()
}

const maxDragStubFiles = 64

func sanitizeStubRelPath(rel string) string {
	slash := filepath.ToSlash(strings.TrimSpace(rel))
	parts := strings.Split(slash, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		seg = strings.Map(func(r rune) rune {
			if r < 32 || strings.ContainsRune(`<>:"|?*`, r) {
				return '_'
			}
			return r
		}, seg)
		seg = strings.TrimRight(seg, ". ")
		if seg != "" && seg != "." && seg != ".." {
			clean = append(clean, seg)
		}
	}
	return strings.Join(clean, "/")
}

func (d *zipDragData) ensureStubPaths() ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.stubPaths) > 0 {
		return d.stubPaths, nil
	}
	base, err := d.view.tempBaseDir()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(base, "stub-")
	if err != nil {
		return nil, err
	}
	d.stubDir = dir

	paths := make([]string, 0, min(len(d.plan.outRels), maxDragStubFiles)+1)
	seen := make(map[string]bool, len(d.plan.outRels))
	for i, rel := range d.plan.outRels {
		if len(paths) >= maxDragStubFiles {
			break
		}
		cleanRel := sanitizeStubRelPath(rel)
		if cleanRel == "" {
			continue
		}
		key := strings.ToLower(cleanRel)
		if seen[key] {
			continue
		}
		seen[key] = true
		stubPath := filepath.Join(dir, filepath.FromSlash(cleanRel))
		isDir := (i < len(d.plan.dirFlags) && d.plan.dirFlags[i]) || (len(d.plan.outRels) == 1 && d.plan.isDirRoot)
		if isDir {
			if err := os.MkdirAll(stubPath, 0o755); err != nil {
				return nil, err
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(stubPath), 0o755); err != nil {
				return nil, err
			}
			f, err := os.Create(stubPath)
			if err != nil {
				return nil, err
			}
			_ = f.Close()
		}
		paths = append(paths, stubPath)
	}

	if len(paths) == 0 {
		name := "purezip-item.tmp"
		isDir := d.plan.isDirRoot || (len(d.plan.dirFlags) > 0 && d.plan.dirFlags[0])
		if d.plan.rootFolder != "" {
			if s := sanitizeStubRelPath(d.plan.rootFolder); s != "" {
				name = filepath.Base(filepath.FromSlash(s))
			}
		}
		if name == "." || name == ".." || name == "" {
			name = "purezip-item.tmp"
		}
		stubPath := filepath.Join(dir, name)
		if isDir {
			if err := os.MkdirAll(stubPath, 0o755); err != nil {
				return nil, err
			}
		} else {
			f, err := os.Create(stubPath)
			if err != nil {
				return nil, err
			}
			_ = f.Close()
		}
		paths = append(paths, stubPath)
	}

	d.stubPaths = paths
	return d.stubPaths, nil
}

func (d *zipDragData) cleanupStub() {
	d.mu.Lock()
	dir := d.stubDir
	d.stubDir = ""
	d.stubPaths = nil
	d.mu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func (d *zipDragData) extractRealPaths() ([]string, error) {
	d.mu.Lock()
	if d.extracted {
		paths, err := d.realPaths, d.extractErr
		d.mu.Unlock()
		return paths, err
	}
	d.mu.Unlock()

	base, err := d.view.tempBaseDir()
	if err == nil && d.plan.totalSize > 0 {
		if ptr, perr := windows.UTF16PtrFromString(base); perr == nil {
			var freeBytes uint64
			if gerr := windows.GetDiskFreeSpaceEx(ptr, &freeBytes, nil, nil); gerr == nil {
				need := uint64(d.plan.totalSize) + uint64(64<<20)
				if freeBytes < need {
					msg := i18n.S("临时目录磁盘空间不足，无法拖出解压", "Insufficient free space in temp folder for drag extraction")
					d.view.status = msg
					d.view.invalidate()
					d.mu.Lock()
					d.extracted = true
					d.extractErr = errors.New(msg)
					d.mu.Unlock()
					return nil, d.extractErr
				}
			}
		}
	}

	var outPaths []string
	var outErr error
	doneCh := make(chan struct{})

	subject := zipDragPlanSubject(d.plan)
	j := newZipJob(d.view.plugin, "extract", subject)
	j.silent = true
	d.view.plugin.startZipJob(j, func(j *zipJob) (string, error) {
		defer close(doneCh)
		plan := d.plan
		_, err := j.withPassword(filepath.Base(plan.archivePath), plan.password, func(pw string) error {
			plan.password = pw
			var eerr error
			outPaths, eerr = d.view.extractPlanToTemp(j.ctx, plan, j.report, j.askConflict)
			return eerr
		})
		if err != nil {
			outErr = err
			return "", err
		}
		d.view.password = plan.password
		return "", nil
	})
	waitWithMessagePump(doneCh)

	d.mu.Lock()
	if !d.extracted {
		d.extracted = true
		d.realPaths = outPaths
		d.extractErr = outErr
	}
	paths, finalErr := d.realPaths, d.extractErr
	d.mu.Unlock()
	if finalErr != nil && !errors.Is(finalErr, archive.ErrCanceled) {
		d.view.status = i18n.S("拖出失败：", "Drag out failed: ") + zipErrText(finalErr)
		d.view.invalidate()
	}
	return paths, finalErr
}

func waitWithMessagePump(done <-chan struct{}) {
	var m winMsg
	for {
		select {
		case <-done:
			return
		default:
		}
		dragMsgWaitForMultipleObjs.Call(0, 0, 16, qsAllInput, mwmoInputAvail)
		for {
			select {
			case <-done:
				return
			default:
			}
			r, _, _ := dragPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
			if r == 0 {
				break
			}
			if m.Message == wmQuit {
				dragPostQuitMessage.Call(m.WParam)
				return
			}
			dragTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			dragDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
}

func makeDropFilesHGlobal(paths []string) uintptr {
	var utf16Data []uint16
	for _, p := range paths {
		if p == "" {
			continue
		}
		u, err := windows.UTF16FromString(p)
		if err != nil {
			continue
		}
		utf16Data = append(utf16Data, u...)
	}
	utf16Data = append(utf16Data, 0) // double NUL terminator
	totalBytes := 20 + len(utf16Data)*2
	h, _, _ := dragGlobalAlloc.Call(gmemMoveableZero, uintptr(totalBytes))
	if h == 0 {
		return 0
	}
	ptr, _, _ := dragGlobalLock.Call(h)
	if ptr == 0 {
		dragGlobalFree.Call(h)
		return 0
	}
	buf := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), totalBytes)
	binary.LittleEndian.PutUint32(buf[0:4], 20)
	binary.LittleEndian.PutUint32(buf[16:20], 1) // fWide = TRUE
	for i, ch := range utf16Data {
		binary.LittleEndian.PutUint16(buf[20+i*2:20+i*2+2], ch)
	}
	dragGlobalUnlock.Call(h)
	return h
}

func parseDropFilesHGlobal(h uintptr) []string {
	if h == 0 {
		return nil
	}
	count, _, _ := dragQueryFileW.Call(h, ^uintptr(0), 0, 0)
	if count == 0 {
		return nil
	}
	out := make([]string, 0, int(count))
	for i := uintptr(0); i < count; i++ {
		n, _, _ := dragQueryFileW.Call(h, i, 0, 0)
		if n == 0 {
			continue
		}
		buf := make([]uint16, int(n)+1)
		dragQueryFileW.Call(h, i, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		out = append(out, windows.UTF16ToString(buf))
	}
	return out
}

func (v *zipView) runNativeDrag(plan zipDragPlan) {
	defer v.dragActive.Store(false)
	if v.closed {
		return
	}
	st, _, _ := dragGetAsyncKeyState.Call(vkLButton)
	if uint16(st)&0x8000 == 0 {
		return
	}

	initZipDragVtables()

	dataObj := &zipDragData{
		vtbl:    &oleDragDataVtbl,
		refs:    1,
		view:    v,
		plan:    plan,
		formats: []uint16{oleCFHDrop},
		extra:   map[uint16]oleStgMedium{},
	}
	dataPtr := uintptr(unsafe.Pointer(dataObj))

	srcObj := &zipDragSource{
		vtbl: &oleDragSourceVtbl,
		refs: 1,
		data: dataObj,
	}
	srcPtr := uintptr(unsafe.Pointer(srcObj))

	oleObjMu.Lock()
	oleDragObjs[dataPtr] = dataObj
	oleDragSrcs[srcPtr] = srcObj
	oleObjMu.Unlock()

	defer func() {
		dataObj.cleanupStub()
		oleComRelease(srcPtr)
		oleComRelease(dataPtr)
	}()

	dragReleaseCapture.Call()
	var effect uint32
	hr, _, _ := dragDoDragDrop.Call(dataPtr, srcPtr, oleDropEffectCopy, uintptr(unsafe.Pointer(&effect)))

	if srcObj.directDest != "" {
		v.startDragDirectExtract(plan, srcObj.directDest)
		return
	}
	if int32(uint32(hr)) < 0 {
		v.status = fmt.Sprintf("%s (0x%08X)", i18n.S("拖出失败", "Drag out failed"), uint32(hr))
		v.invalidate()
	}
}

func currentCursorPoint() (winPoint, bool) {
	var pt winPoint
	ok, _, _ := dragGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt, ok != 0
}

func packPoint(pt winPoint) uintptr {
	return uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
}

func hwndClassName(hwnd uintptr) string {
	var buf [128]uint16
	n, _, _ := dragGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func isOwnProcessPoint(pt winPoint) bool {
	hwnd, _, _ := dragWindowFromPoint.Call(packPoint(pt))
	if hwnd == 0 {
		return false
	}
	var pid uint32
	dragGetWindowThreadProcId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid != 0 && pid == windows.GetCurrentProcessId()
}

func findAncestorClass(hwnd, root uintptr, className string) uintptr {
	for cur := hwnd; cur != 0; {
		if hwndClassName(cur) == className {
			return cur
		}
		if cur == root {
			break
		}
		next, _, _ := dragGetParent.Call(cur)
		if next == 0 || next == cur {
			break
		}
		cur = next
	}
	return 0
}

func desktopFolderPath() string {
	return knownFolderPath(&guidFOLDERIDDesktop)
}

func knownFolderPath(id *windows.GUID) string {
	var ptr uintptr
	hr, _, _ := dragSHGetKnownFolderPath.Call(uintptr(unsafe.Pointer(id)), 0, 0, uintptr(unsafe.Pointer(&ptr)))
	if int32(uint32(hr)) < 0 || ptr == 0 {
		return ""
	}
	defer dragCoTaskMemFree.Call(ptr)
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(ptr)))
}

func withSTA(fn func() string) (res string) {
	hr, _, _ := dragCoInitializeEx.Call(0, 0x2) // COINIT_APARTMENTTHREADED
	if hr == oleHresultOK || hr == oleHresultFalse {
		defer dragCoUninitialize.Call()
	} else if uint32(hr) != oleRPCChangedMode {
		return ""
	}
	defer func() {
		if recover() != nil {
			res = ""
		}
	}()
	return fn()
}

func resolveExplorerDropTarget(pt winPoint) string {
	hwnd, _, _ := dragWindowFromPoint.Call(packPoint(pt))
	if hwnd == 0 {
		return ""
	}
	var pid uint32
	dragGetWindowThreadProcId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == windows.GetCurrentProcessId() {
		return ""
	}
	root, _, _ := dragGetAncestor.Call(hwnd, gaRoot)
	if root == 0 {
		root = hwnd
	}
	if findAncestorClass(hwnd, root, "SHELLDLL_DefView") == 0 {
		return ""
	}
	rootClass := hwndClassName(root)
	switch rootClass {
	case "Progman", "WorkerW":
		baseDir := desktopFolderPath()
		if baseDir == "" {
			return ""
		}
		dir, ok := refineDropFolderWithUIA(baseDir, true, pt)
		if !ok {
			return ""
		}
		return dir
	case "CabinetWClass", "ExploreWClass":
		tabHwnd := findAncestorClass(hwnd, root, "ShellTabWindowClass")
		baseDir := findExplorerTabPath(root, tabHwnd)
		if baseDir == "" {
			return ""
		}
		dir, ok := refineDropFolderWithUIA(baseDir, false, pt)
		if !ok {
			return ""
		}
		return dir
	default:
		return ""
	}
}

func findExplorerTabPath(root, tabHwnd uintptr) string {
	return withSTA(func() string {
		unknown, err := oleutil.CreateObject("Shell.Application")
		if err != nil {
			return ""
		}
		defer unknown.Release()
		appDisp, err := unknown.QueryInterface(ole.IID_IDispatch)
		if err != nil {
			return ""
		}
		defer appDisp.Release()

		wv, err := oleutil.CallMethod(appDisp, "Windows")
		if err != nil || wv == nil {
			if wv != nil {
				_ = wv.Clear()
			}
			return ""
		}
		defer wv.Clear()
		wins := wv.ToIDispatch()
		if wins == nil {
			return ""
		}
		cv, err := oleutil.GetProperty(wins, "Count")
		if err != nil || cv == nil {
			if cv != nil {
				_ = cv.Clear()
			}
			return ""
		}
		count := variantAsInt(cv)
		_ = cv.Clear()

		for i := 0; i < count; i++ {
			iv, err := oleutil.CallMethod(wins, "Item", i)
			if err != nil || iv == nil {
				if iv != nil {
					_ = iv.Clear()
				}
				continue
			}
			browser := iv.ToIDispatch()
			if browser == nil {
				_ = iv.Clear()
				continue
			}
			hv, err := oleutil.GetProperty(browser, "HWND")
			var bh uintptr
			if err == nil && hv != nil {
				bh = variantAsUintptr(hv)
				_ = hv.Clear()
			}
			if bh != root {
				_ = iv.Clear()
				continue
			}
			if tabHwnd != 0 && !explorerBrowserMatchesTab(uintptr(unsafe.Pointer(browser)), tabHwnd) {
				_ = iv.Clear()
				continue
			}
			dv, err := oleutil.GetProperty(browser, "Document")
			if err != nil || dv == nil {
				if dv != nil {
					_ = dv.Clear()
				}
				_ = iv.Clear()
				continue
			}
			doc := dv.ToIDispatch()
			if doc == nil {
				_ = dv.Clear()
				_ = iv.Clear()
				continue
			}
			fv, err := oleutil.GetProperty(doc, "Folder")
			if err != nil || fv == nil {
				if fv != nil {
					_ = fv.Clear()
				}
				_ = dv.Clear()
				_ = iv.Clear()
				continue
			}
			folder := fv.ToIDispatch()
			if folder == nil {
				_ = fv.Clear()
				_ = dv.Clear()
				_ = iv.Clear()
				continue
			}
			sv, err := oleutil.GetProperty(folder, "Self")
			if err != nil || sv == nil {
				if sv != nil {
					_ = sv.Clear()
				}
				_ = fv.Clear()
				_ = dv.Clear()
				_ = iv.Clear()
				continue
			}
			self := sv.ToIDispatch()
			var path string
			if self != nil {
				if pv, perr := oleutil.GetProperty(self, "Path"); perr == nil && pv != nil {
					path = pv.ToString()
					_ = pv.Clear()
				}
			}
			_ = sv.Clear()
			_ = fv.Clear()
			_ = dv.Clear()
			_ = iv.Clear()

			if fi, serr := os.Stat(path); serr == nil && fi.IsDir() {
				return path
			}
		}
		return ""
	})
}

func explorerBrowserMatchesTab(browserPtr, tabHwnd uintptr) bool {
	var spPtr uintptr
	hr := oleComCall(browserPtr, 0, uintptr(unsafe.Pointer(&guidIServiceProv)), uintptr(unsafe.Pointer(&spPtr)))
	if int32(uint32(hr)) < 0 || spPtr == 0 {
		return true // cannot disambiguate tabs cleanly; allow root match
	}
	defer oleComRelease(spPtr)

	var sbPtr uintptr
	hr = oleComCall(spPtr, 3, uintptr(unsafe.Pointer(&guidSIDTopLevelBrs)), uintptr(unsafe.Pointer(&guidIShellBrowser)), uintptr(unsafe.Pointer(&sbPtr)))
	if int32(uint32(hr)) < 0 || sbPtr == 0 {
		return true
	}
	defer oleComRelease(sbPtr)

	var gotTab uintptr
	hr = oleComCall(sbPtr, 3, uintptr(unsafe.Pointer(&gotTab))) // IOleWindow::GetWindow
	if int32(uint32(hr)) < 0 || gotTab == 0 {
		return true
	}
	return gotTab == tabHwnd
}

func variantAsInt(v *ole.VARIANT) int {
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
	case uint64:
		return int(x)
	}
	return 0
}

func variantAsUintptr(v *ole.VARIANT) uintptr {
	if v == nil {
		return 0
	}
	switch x := v.Value().(type) {
	case int32:
		return uintptr(x)
	case int64:
		return uintptr(x)
	case int:
		return uintptr(x)
	case uint32:
		return uintptr(x)
	case uint64:
		return uintptr(x)
	case uintptr:
		return x
	}
	return 0
}

// refineDropFolderWithUIA checks whether the cursor is hovering a subfolder icon
// (to drop straight into that subfolder) or an executable/shortcut/archive target
// (to yield back to CF_HDROP). Returns (destDir, useDirectExtract).
func refineDropFolderWithUIA(baseDir string, isDesktop bool, pt winPoint) (string, bool) {
	var name string
	var ctrlType int32
	withSTA(func() string {
		var uiaPtr uintptr
		hr, _, _ := dragCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&clsidCUIAutomation)), 0, 1,
			uintptr(unsafe.Pointer(&iidIUIAutomation)), uintptr(unsafe.Pointer(&uiaPtr)),
		)
		if int32(uint32(hr)) < 0 || uiaPtr == 0 {
			return ""
		}
		defer oleComRelease(uiaPtr)

		var elemPtr uintptr
		hr = oleComCall(uiaPtr, 7, packPoint(pt), uintptr(unsafe.Pointer(&elemPtr))) // ElementFromPoint
		if int32(uint32(hr)) < 0 || elemPtr == 0 {
			return ""
		}
		defer oleComRelease(elemPtr)

		oleComCall(elemPtr, 21, uintptr(unsafe.Pointer(&ctrlType))) // get_CurrentControlType
		if ctrlType == uiaListItemType {
			var bstr uintptr
			hr = oleComCall(elemPtr, 23, uintptr(unsafe.Pointer(&bstr))) // get_CurrentName
			if int32(uint32(hr)) >= 0 && bstr != 0 {
				n, _, _ := dragSysStringLen.Call(bstr)
				if n > 0 {
					buf := unsafe.Slice((*uint16)(unsafe.Pointer(bstr)), int(n))
					name = windows.UTF16ToString(buf)
				}
				dragSysFreeString.Call(bstr)
			}
		}
		return ""
	})

	if ctrlType != uiaListItemType || name == "" {
		return baseDir, true
	}
	cand := filepath.Join(baseDir, name)
	if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
		return cand, true
	}
	if isLaunchableOrArchiveTarget(baseDir, name) {
		return "", false
	}
	if isDesktop {
		if pub := knownFolderPath(&guidFOLDERIDPubDesk); pub != "" && isLaunchableOrArchiveTarget(pub, name) {
			return "", false
		}
	}
	return baseDir, true
}

func isLaunchableOrArchiveTarget(dir, itemName string) bool {
	ext := strings.ToLower(filepath.Ext(itemName))
	switch ext {
	case ".exe", ".bat", ".cmd", ".com", ".msi", ".ps1", ".vbs", ".lnk":
		return true
	}
	if archive.IsArchivePath(itemName) {
		return true
	}
	// Check hidden-extension executables/shortcuts/archives on Windows Explorer.
	for _, hiddenExt := range []string{".exe", ".lnk", ".bat", ".cmd", ".msi", ".ps1", ".zip", ".7z", ".rar"} {
		if fi, err := os.Stat(filepath.Join(dir, itemName+hiddenExt)); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}
