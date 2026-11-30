//go:build windows

package platform

import (
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"
)

var procCoCreateInstance = ole32.NewProc("CoCreateInstance")

func TestCOMStructSizesAndParseCOMGUID(t *testing.T) {
	if got := unsafe.Sizeof(comFormatEtc{}); got != 32 {
		t.Fatalf("sizeof(comFormatEtc) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(comStgMedium{}); got != 24 {
		t.Fatalf("sizeof(comStgMedium) = %d, want 24", got)
	}
	parsed, err := ParseCOMGUID(PureImageDropTargetCLSID)
	if err != nil {
		t.Fatalf("ParseCOMGUID(%q): %v", PureImageDropTargetCLSID, err)
	}
	if parsed != PureImageDropTargetGUID {
		t.Fatalf("parsed GUID = %+v, want %+v", parsed, PureImageDropTargetGUID)
	}
	if _, err := ParseCOMGUID("not-a-guid"); err == nil {
		t.Fatal("expected error for invalid GUID")
	}
}

type testDataObjState struct {
	refs  int32
	paths []string
}

var (
	testDataObjOnce sync.Once
	testDataObjVtbl uintptr
	testDataObjMu   sync.Mutex
	testDataObjs    = map[uintptr]*testDataObjState{}
)

func newTestHDropDataObject(paths []string) uintptr {
	testDataObjOnce.Do(func() {
		ptr, _, _ := procGlobalAlloc.Call(gmemFixedZero, unsafe.Sizeof([12]uintptr{}))
		slots := (*[12]uintptr)(unsafe.Pointer(ptr))
		slots[0] = syscall.NewCallback(func(this, riid, ppv uintptr) uintptr {
			if ppv == 0 || riid == 0 {
				return hresultPointer
			}
			*(*uintptr)(unsafe.Pointer(ppv)) = 0
			iid := *(*comGUID)(unsafe.Pointer(riid))
			iidIDataObject := comGUID{Data1: 0x0000010E, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
			if iid != iidIUnknown && iid != iidIDataObject {
				return hresultNoInterface
			}
			id := nativeCOMHandleID(this)
			testDataObjMu.Lock()
			st := testDataObjs[id]
			if st != nil {
				st.refs++
			}
			testDataObjMu.Unlock()
			*(*uintptr)(unsafe.Pointer(ppv)) = this
			return hresultOKVal
		})
		slots[1] = syscall.NewCallback(func(this uintptr) uintptr {
			id := nativeCOMHandleID(this)
			testDataObjMu.Lock()
			defer testDataObjMu.Unlock()
			if st := testDataObjs[id]; st != nil {
				st.refs++
				return uintptr(st.refs)
			}
			return 0
		})
		slots[2] = syscall.NewCallback(func(this uintptr) uintptr {
			id := nativeCOMHandleID(this)
			testDataObjMu.Lock()
			st := testDataObjs[id]
			if st == nil {
				testDataObjMu.Unlock()
				return 0
			}
			st.refs--
			rem := st.refs
			if rem <= 0 {
				delete(testDataObjs, id)
			}
			testDataObjMu.Unlock()
			if rem <= 0 {
				_, _, _ = procGlobalFree.Call(this)
				return 0
			}
			return uintptr(rem)
		})
		// GetData
		slots[3] = syscall.NewCallback(func(this, pfe, pmed uintptr) uintptr {
			if pfe == 0 || pmed == 0 {
				return hresultPointer
			}
			fe := (*comFormatEtc)(unsafe.Pointer(pfe))
			if fe.Format != CF_HDROP || fe.Tymed&tymedHGlobal == 0 {
				return uintptr(0x8004006A) // DV_E_CLIPFORMAT
			}
			id := nativeCOMHandleID(this)
			testDataObjMu.Lock()
			st := testDataObjs[id]
			testDataObjMu.Unlock()
			if st == nil {
				return hresultUnexpected
			}
			h := allocHDropGlobal(st.paths)
			if h == 0 {
				return hresultUnexpected
			}
			med := (*comStgMedium)(unsafe.Pointer(pmed))
			med.Tymed = tymedHGlobal
			med.Handle = h
			med.UnkForRelease = 0
			return hresultOKVal
		})
		for i := 4; i < 12; i++ {
			slots[i] = syscall.NewCallback(func(_ uintptr) uintptr { return uintptr(0x80004001) }) // E_NOTIMPL
		}
		testDataObjVtbl = ptr
	})

	id := comNextHandle.Add(1)
	obj := allocNativeCOMHeader(testDataObjVtbl, id)
	testDataObjMu.Lock()
	testDataObjs[id] = &testDataObjState{refs: 1, paths: append([]string(nil), paths...)}
	testDataObjMu.Unlock()
	return obj
}

func allocHDropGlobal(paths []string) uintptr {
	var body []uint16
	for _, p := range paths {
		body = append(body, utf16.Encode([]rune(p))...)
		body = append(body, 0)
	}
	body = append(body, 0)
	hdrSize := int(unsafe.Sizeof(DropFiles{}))
	total := hdrSize + len(body)*2
	h, _, _ := procGlobalAlloc.Call(gmemFixedZero, uintptr(total))
	if h == 0 {
		return 0
	}
	df := (*DropFiles)(unsafe.Pointer(h))
	df.PFiles = uint32(hdrSize)
	df.FWide = 1
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(h+uintptr(hdrSize))), len(body))
	copy(dst, body)
	return h
}

func invokeTestCOMDrop(t *testing.T, clsid string, paths []string) {
	t.Helper()
	guid, err := ParseCOMGUID(clsid)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
		if !hresultOK(hr) {
			done <- syscall.Errno(hr)
			return
		}
		defer procCoUninitialize.Call()

		var dt uintptr
		hr, _, _ = procCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&guid)),
			0,
			clsctxLocalServer,
			uintptr(unsafe.Pointer(&iidIDropTarget)),
			uintptr(unsafe.Pointer(&dt)),
		)
		if !hresultOK(hr) || dt == 0 {
			done <- syscall.Errno(hr)
			return
		}
		defer comVtblCall(dt, 2) // Release

		dataObj := newTestHDropDataObject(paths)
		defer comVtblCall(dataObj, 2)

		var effect uint32
		if r := comVtblCall(dt, 3, dataObj, 0, 0, uintptr(unsafe.Pointer(&effect))); r != hresultOKVal {
			done <- syscall.Errno(r)
			return
		}
		if effect != dropEffectCopy {
			t.Errorf("DragEnter effect = %d, want %d", effect, dropEffectCopy)
		}
		effect = 0
		if r := comVtblCall(dt, 6, dataObj, 0, 0, uintptr(unsafe.Pointer(&effect))); r != hresultOKVal {
			done <- syscall.Errno(r)
			return
		}
		done <- nil
	}()
	if err := <-done; err != nil {
		t.Fatalf("COM client DragEnter/Drop failed: %v", err)
	}
}

func TestShellDropTargetCOMRoundTrip(t *testing.T) {
	const testCLSID = "{D1E2F3A4-5B6C-4D7E-8F9A-0B1C2D3E4F5A}"
	gotCh := make(chan []string, 1)
	srv, err := StartShellDropTarget(testCLSID, func(paths []string) {
		gotCh <- paths
	})
	if err != nil {
		t.Fatalf("StartShellDropTarget: %v", err)
	}
	defer srv.Close()

	want := []string{`C:\Pictures\alpha.jpg`, `C:\Pictures\测试图像.png`}
	invokeTestCOMDrop(t, testCLSID, want)

	select {
	case got := <-gotCh:
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("dropped paths = %v, want %v", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for COM Drop callback")
	}
}

func TestServeShellDropTargetOnceTimeoutAndDelivery(t *testing.T) {
	const timeoutCLSID = "{E2F3A4B5-6C7D-4E8F-9A0B-1C2D3E4F5A6B}"
	if paths, ok := ServeShellDropTargetOnce(timeoutCLSID, 60*time.Millisecond); ok || len(paths) != 0 {
		t.Fatalf("expected timeout without drop, got (%v, %v)", paths, ok)
	}

	const hitCLSID = "{F3A4B5C6-7D8E-4F9A-0B1C-2D3E4F5A6B7C}"
	type result struct {
		paths []string
		ok    bool
	}
	resCh := make(chan result, 1)
	go func() {
		p, ok := ServeShellDropTargetOnce(hitCLSID, 3*time.Second)
		resCh <- result{p, ok}
	}()

	time.Sleep(80 * time.Millisecond)
	want := []string{`C:\temp\photo.webp`}
	invokeTestCOMDrop(t, hitCLSID, want)

	res := <-resCh
	if !res.ok || len(res.paths) != 1 || res.paths[0] != want[0] {
		t.Fatalf("ServeShellDropTargetOnce = (%v, %v), want (%v, true)", res.paths, res.ok, want)
	}
}
