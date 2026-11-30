//go:build windows

package platform

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// PureImageDropTargetCLSID is the COM CLSID registered for PureImage shell open DropTarget.
const PureImageDropTargetCLSID = "{8E4C7A10-5B3E-4F2A-9D1C-6A2E8F4B1C01}"

// PureImageDropTargetGUID is the binary GUID matching PureImageDropTargetCLSID.
var PureImageDropTargetGUID = comGUID{
	Data1: 0x8E4C7A10,
	Data2: 0x5B3E,
	Data3: 0x4F2A,
	Data4: [8]byte{0x9D, 0x1C, 0x6A, 0x2E, 0x8F, 0x4B, 0x1C, 0x01},
}

var (
	ole32 = syscall.NewLazyDLL("ole32.dll")

	procCoInitializeEx        = ole32.NewProc("CoInitializeEx")
	procCoUninitialize        = ole32.NewProc("CoUninitialize")
	procCoRegisterClassObject = ole32.NewProc("CoRegisterClassObject")
	procCoRevokeClassObject   = ole32.NewProc("CoRevokeClassObject")
	procReleaseStgMedium      = ole32.NewProc("ReleaseStgMedium")
)

const (
	coinitApartmentThreaded = 0x2
	clsctxLocalServer       = 0x4
	regclsMultipleUse       = 1

	gmemFixedZero = 0x0040 // GMEM_FIXED | GMEM_ZEROINIT (GPTR)

	hresultOKVal          = uintptr(0x00000000)
	hresultFalseVal       = uintptr(0x00000001)
	hresultNoInterface    = uintptr(0x80004002)
	hresultPointer        = uintptr(0x80004003)
	hresultUnexpected     = uintptr(0x8000FFFF)
	hresultNoAggregation  = uintptr(0x80040110)

	dropEffectNone uint32 = 0
	dropEffectCopy uint32 = 1

	dvaspectContent uint32 = 1
	tymedHGlobal    uint32 = 1
	dataObjGetData  int    = 3

	pmNoRemove uintptr = 0
)

var (
	iidIUnknown = comGUID{
		Data1: 0x00000000,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIClassFactory = comGUID{
		Data1: 0x00000001,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIDropTarget = comGUID{
		Data1: 0x00000122,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
)

type comFormatEtc struct {
	Format uint16
	Device uintptr
	Aspect uint32
	Index  int32
	Tymed  uint32
}

type comStgMedium struct {
	Tymed         uint32
	Handle        uintptr
	UnkForRelease uintptr
}

type comDropState struct {
	refs    int32
	onFiles func([]string)
}

type comFactoryState struct {
	refs    int32
	onFiles func([]string)
}

var (
	comObjOnce       sync.Once
	classFactoryVtbl uintptr
	dropTargetVtbl   uintptr

	comNextHandle atomic.Uintptr
	comObjMu      sync.Mutex
	comFactories  = map[uintptr]*comFactoryState{}
	comTargets    = map[uintptr]*comDropState{}
)

// ParseCOMGUID parses a standard registry GUID string ("{...}" or plain) into comGUID.
func ParseCOMGUID(s string) (comGUID, error) {
	clean := strings.TrimSpace(s)
	clean = strings.TrimPrefix(clean, "{")
	clean = strings.TrimSuffix(clean, "}")
	parts := strings.Split(clean, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[1]) != 4 || len(parts[2]) != 4 || len(parts[3]) != 4 || len(parts[4]) != 12 {
		return comGUID{}, fmt.Errorf("invalid COM GUID %q", s)
	}
	raw, err := hex.DecodeString(strings.Join(parts, ""))
	if err != nil || len(raw) != 16 {
		return comGUID{}, fmt.Errorf("invalid COM GUID hex %q", s)
	}
	var g comGUID
	g.Data1 = binary.BigEndian.Uint32(raw[0:4])
	g.Data2 = binary.BigEndian.Uint16(raw[4:6])
	g.Data3 = binary.BigEndian.Uint16(raw[6:8])
	copy(g.Data4[:], raw[8:16])
	return g, nil
}

func initCOMDropTargetVtables() {
	comObjOnce.Do(func() {
		cfSize := unsafe.Sizeof([5]uintptr{})
		cfPtr, _, _ := procGlobalAlloc.Call(gmemFixedZero, cfSize)
		cfSlots := (*[5]uintptr)(unsafe.Pointer(cfPtr))
		cfSlots[0] = syscall.NewCallback(cfQueryInterface)
		cfSlots[1] = syscall.NewCallback(cfAddRef)
		cfSlots[2] = syscall.NewCallback(cfRelease)
		cfSlots[3] = syscall.NewCallback(cfCreateInstance)
		cfSlots[4] = syscall.NewCallback(cfLockServer)
		classFactoryVtbl = cfPtr

		dtSize := unsafe.Sizeof([7]uintptr{})
		dtPtr, _, _ := procGlobalAlloc.Call(gmemFixedZero, dtSize)
		dtSlots := (*[7]uintptr)(unsafe.Pointer(dtPtr))
		dtSlots[0] = syscall.NewCallback(dtQueryInterface)
		dtSlots[1] = syscall.NewCallback(dtAddRef)
		dtSlots[2] = syscall.NewCallback(dtRelease)
		dtSlots[3] = syscall.NewCallback(dtDragEnter)
		dtSlots[4] = syscall.NewCallback(dtDragOver)
		dtSlots[5] = syscall.NewCallback(dtDragLeave)
		dtSlots[6] = syscall.NewCallback(dtDrop)
		dropTargetVtbl = dtPtr
	})
}

func allocNativeCOMHeader(vtbl, handleID uintptr) uintptr {
	ptr, _, _ := procGlobalAlloc.Call(gmemFixedZero, unsafe.Sizeof([2]uintptr{}))
	if ptr == 0 {
		return 0
	}
	words := (*[2]uintptr)(unsafe.Pointer(ptr))
	words[0] = vtbl
	words[1] = handleID
	return ptr
}

func nativeCOMHandleID(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	return (*[2]uintptr)(unsafe.Pointer(this))[1]
}

func newCOMClassFactory(onFiles func([]string)) uintptr {
	initCOMDropTargetVtables()
	id := comNextHandle.Add(1)
	obj := allocNativeCOMHeader(classFactoryVtbl, id)
	if obj == 0 {
		return 0
	}
	comObjMu.Lock()
	comFactories[id] = &comFactoryState{refs: 1, onFiles: onFiles}
	comObjMu.Unlock()
	return obj
}

func newCOMDropTarget(onFiles func([]string)) uintptr {
	initCOMDropTargetVtables()
	id := comNextHandle.Add(1)
	obj := allocNativeCOMHeader(dropTargetVtbl, id)
	if obj == 0 {
		return 0
	}
	comObjMu.Lock()
	comTargets[id] = &comDropState{refs: 1, onFiles: onFiles}
	comObjMu.Unlock()
	return obj
}

func cfQueryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return hresultPointer
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = 0
	if riid == 0 {
		return hresultPointer
	}
	iid := *(*comGUID)(unsafe.Pointer(riid))
	if iid != iidIUnknown && iid != iidIClassFactory {
		return hresultNoInterface
	}
	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	st := comFactories[id]
	if st != nil {
		st.refs++
	}
	comObjMu.Unlock()
	if st == nil {
		return hresultUnexpected
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = this
	return hresultOKVal
}

func cfAddRef(this uintptr) uintptr {
	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	defer comObjMu.Unlock()
	if st := comFactories[id]; st != nil {
		st.refs++
		return uintptr(st.refs)
	}
	return 0
}

func cfRelease(this uintptr) uintptr {
	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	st := comFactories[id]
	if st == nil {
		comObjMu.Unlock()
		return 0
	}
	st.refs--
	rem := st.refs
	if rem <= 0 {
		delete(comFactories, id)
	}
	comObjMu.Unlock()
	if rem <= 0 {
		_, _, _ = procGlobalFree.Call(this)
		return 0
	}
	return uintptr(rem)
}

func cfCreateInstance(this, pUnkOuter, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return hresultPointer
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = 0
	if pUnkOuter != 0 {
		return hresultNoAggregation
	}
	if riid == 0 {
		return hresultPointer
	}
	iid := *(*comGUID)(unsafe.Pointer(riid))
	if iid != iidIUnknown && iid != iidIDropTarget {
		return hresultNoInterface
	}
	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	st := comFactories[id]
	var onFiles func([]string)
	if st != nil {
		onFiles = st.onFiles
	}
	comObjMu.Unlock()
	if st == nil {
		return hresultUnexpected
	}
	dtObj := newCOMDropTarget(onFiles)
	if dtObj == 0 {
		return hresultUnexpected
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = dtObj
	return hresultOKVal
}

func cfLockServer(_, _ uintptr) uintptr {
	return hresultOKVal
}

func dtQueryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return hresultPointer
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = 0
	if riid == 0 {
		return hresultPointer
	}
	iid := *(*comGUID)(unsafe.Pointer(riid))
	if iid != iidIUnknown && iid != iidIDropTarget {
		return hresultNoInterface
	}
	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	st := comTargets[id]
	if st != nil {
		st.refs++
	}
	comObjMu.Unlock()
	if st == nil {
		return hresultUnexpected
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = this
	return hresultOKVal
}

func dtAddRef(this uintptr) uintptr {
	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	defer comObjMu.Unlock()
	if st := comTargets[id]; st != nil {
		st.refs++
		return uintptr(st.refs)
	}
	return 0
}

func dtRelease(this uintptr) uintptr {
	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	st := comTargets[id]
	if st == nil {
		comObjMu.Unlock()
		return 0
	}
	st.refs--
	rem := st.refs
	if rem <= 0 {
		delete(comTargets, id)
	}
	comObjMu.Unlock()
	if rem <= 0 {
		_, _, _ = procGlobalFree.Call(this)
		return 0
	}
	return uintptr(rem)
}

func dtDragEnter(_, _, _, _, pdwEffect uintptr) uintptr {
	if pdwEffect != 0 {
		*(*uint32)(unsafe.Pointer(pdwEffect)) = dropEffectCopy
	}
	return hresultOKVal
}

func dtDragOver(_, _, _, pdwEffect uintptr) uintptr {
	if pdwEffect != 0 {
		*(*uint32)(unsafe.Pointer(pdwEffect)) = dropEffectCopy
	}
	return hresultOKVal
}

func dtDragLeave(_ uintptr) uintptr {
	return hresultOKVal
}

func dtDrop(this, dataObj, _, _, pdwEffect uintptr) uintptr {
	if pdwEffect != 0 {
		*(*uint32)(unsafe.Pointer(pdwEffect)) = dropEffectCopy
	}
	if dataObj == 0 {
		return hresultOKVal
	}
	fe := comFormatEtc{
		Format: CF_HDROP,
		Aspect: dvaspectContent,
		Index:  -1,
		Tymed:  tymedHGlobal,
	}
	var med comStgMedium
	if r := comVtblCall(dataObj, dataObjGetData, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&med))); r != hresultOKVal {
		return hresultOKVal
	}
	defer procReleaseStgMedium.Call(uintptr(unsafe.Pointer(&med)))
	if med.Tymed != tymedHGlobal || med.Handle == 0 {
		return hresultOKVal
	}
	paths := readHDropPaths(med.Handle)
	if len(paths) == 0 {
		return hresultOKVal
	}

	id := nativeCOMHandleID(this)
	comObjMu.Lock()
	st := comTargets[id]
	var fn func([]string)
	if st != nil {
		fn = st.onFiles
	}
	comObjMu.Unlock()
	if fn != nil {
		go fn(paths)
	}
	return hresultOKVal
}

func readHDropPaths(hdrop uintptr) []string {
	if hdrop == 0 {
		return nil
	}
	count, _, _ := procDragQueryFileW.Call(hdrop, 0xFFFFFFFF, 0, 0)
	n := uint32(count)
	if n == 0 || n > 4096 {
		return nil
	}
	out := make([]string, 0, n)
	for i := uint32(0); i < n; i++ {
		sz, _, _ := procDragQueryFileW.Call(hdrop, uintptr(i), 0, 0)
		if sz == 0 || sz > 32768 {
			continue
		}
		buf := make([]uint16, sz+1)
		procDragQueryFileW.Call(hdrop, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), sz+1)
		if p := strings.TrimSpace(UTF16ToString(buf)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ShellDropTargetServer exposes an out-of-process COM IClassFactory / IDropTarget
// endpoint on a dedicated STA thread so Windows Explorer invokes the running instance
// directly instead of spawning a new process on every file open.
type ShellDropTargetServer struct {
	tid       uint32
	done      chan struct{}
	closeOnce sync.Once
}

// StartShellDropTarget registers clsid on a dedicated STA COM thread and invokes
// onFiles asynchronously whenever Explorer drops files onto the shell verb.
func StartShellDropTarget(clsid string, onFiles func([]string)) (*ShellDropTargetServer, error) {
	guid, err := ParseCOMGUID(clsid)
	if err != nil {
		return nil, err
	}
	type initRes struct {
		tid uint32
		err error
	}
	ready := make(chan initRes, 1)
	done := make(chan struct{})

	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		tidRaw, _, _ := procGetCurrentThreadID.Call()
		tid := uint32(tidRaw)
		hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
		if !hresultOK(hr) {
			ready <- initRes{err: fmt.Errorf("CoInitializeEx: 0x%x", uint32(hr))}
			return
		}
		defer procCoUninitialize.Call()

		factory := newCOMClassFactory(onFiles)
		if factory == 0 {
			ready <- initRes{err: fmt.Errorf("GlobalAlloc factory failed")}
			return
		}
		defer cfRelease(factory)

		var cookie uint32
		hr, _, _ = procCoRegisterClassObject.Call(
			uintptr(unsafe.Pointer(&guid)),
			factory,
			clsctxLocalServer,
			regclsMultipleUse,
			uintptr(unsafe.Pointer(&cookie)),
		)
		if !hresultOK(hr) {
			ready <- initRes{err: fmt.Errorf("CoRegisterClassObject: 0x%x", uint32(hr))}
			return
		}
		defer procCoRevokeClassObject.Call(uintptr(cookie))

		// Ensure the thread message queue exists before Close can post WM_QUIT.
		var msg Msg
		_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)
		ready <- initRes{tid: tid}

		for {
			rc, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if rc == 0 || int32(rc) == -1 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()

	res := <-ready
	if res.err != nil {
		<-done
		return nil, res.err
	}
	return &ShellDropTargetServer{tid: res.tid, done: done}, nil
}

// Close revokes the COM class object and stops the STA server thread cleanly.
func (s *ShellDropTargetServer) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		if s.tid != 0 {
			_, _, _ = procPostThreadMessageW.Call(uintptr(s.tid), WM_QUIT, 0, 0)
		}
		<-s.done
	})
}

// ServeShellDropTargetOnce accepts a single Shell DropTarget invocation within timeout,
// used when COM launches a Medium-IL helper while the primary app runs elevated.
func ServeShellDropTargetOnce(clsid string, timeout time.Duration) ([]string, bool) {
	ch := make(chan []string, 1)
	srv, err := StartShellDropTarget(clsid, func(paths []string) {
		if len(paths) == 0 {
			return
		}
		copied := append([]string(nil), paths...)
		select {
		case ch <- copied:
		default:
		}
	})
	if err != nil {
		return nil, false
	}
	defer srv.Close()

	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case paths := <-ch:
		// Allow Drop RPC reply on the STA thread to complete cleanly before revoking.
		time.Sleep(25 * time.Millisecond)
		return paths, len(paths) > 0
	case <-timer.C:
		return nil, false
	}
}
