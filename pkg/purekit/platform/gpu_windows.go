//go:build windows

package platform

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	dxgiEnumAdapters1 = 12 // IDXGIFactory1::EnumAdapters1
	dxgiGetDesc1      = 10 // IDXGIAdapter1::GetDesc1
	dxgiRelease       = 2  // IUnknown::Release

	dxgiAdapterFlagRemote   = 1
	dxgiAdapterFlagSoftware = 2
)

var (
	dxgiDLL                 = syscall.NewLazyDLL("dxgi.dll")
	procCreateDXGIFactory1  = dxgiDLL.NewProc("CreateDXGIFactory1")
	iidIDXGIFactory1        = comGUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	probePrimaryGPUOnce     sync.Once
	cachedPrimaryGPUAdapter GPUAdapterInfo
)

type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuidLow        uint32
	AdapterLuidHigh       int32
	Flags                 uint32
}

// GPUAdapterInfo describes the primary DXGI graphics adapter that Direct3D 11
// selects by default (EnumAdapters1(0)).
type GPUAdapterInfo struct {
	Description          string
	VendorID             uint32
	DeviceID             uint32
	DedicatedVideoMemory uint64
	Flags                uint32
	SoftwareOrVirtual    bool
	ProbeOK              bool
}

// ProbePrimaryGPU inspects DXGI adapter 0 via CreateDXGIFactory1 + EnumAdapters1
// (cached once per process) and classifies whether rendering runs on a software/WARP
// rasterizer or virtual VM display adapter.
func ProbePrimaryGPU() GPUAdapterInfo {
	probePrimaryGPUOnce.Do(func() {
		cachedPrimaryGPUAdapter = probePrimaryGPUUncached()
	})
	return cachedPrimaryGPUAdapter
}

func probePrimaryGPUUncached() GPUAdapterInfo {
	if res := probePrimaryGPUOnceAttempt(); res.ProbeOK {
		return res
	}
	time.Sleep(25 * time.Millisecond)
	return probePrimaryGPUOnceAttempt()
}

func probePrimaryGPUOnceAttempt() GPUAdapterInfo {
	if err := procCreateDXGIFactory1.Find(); err != nil {
		return GPUAdapterInfo{}
	}
	var factory uintptr
	hr, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&iidIDXGIFactory1)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if !hresultOK(hr) || factory == 0 {
		return GPUAdapterInfo{}
	}
	defer comVtblCall(factory, dxgiRelease)

	var adapter uintptr
	hr = comVtblCall(factory, dxgiEnumAdapters1, 0, uintptr(unsafe.Pointer(&adapter)))
	if !hresultOK(hr) || adapter == 0 {
		return GPUAdapterInfo{}
	}
	defer comVtblCall(adapter, dxgiRelease)

	var desc dxgiAdapterDesc1
	hr = comVtblCall(adapter, dxgiGetDesc1, uintptr(unsafe.Pointer(&desc)))
	if !hresultOK(hr) {
		return GPUAdapterInfo{}
	}

	name := strings.TrimSpace(UTF16ToString(desc.Description[:]))
	return GPUAdapterInfo{
		Description:          name,
		VendorID:             desc.VendorID,
		DeviceID:             desc.DeviceID,
		DedicatedVideoMemory: uint64(desc.DedicatedVideoMemory),
		Flags:                desc.Flags,
		SoftwareOrVirtual:    isSoftwareOrVirtualAdapter(name, desc.VendorID, desc.Flags),
		ProbeOK:              true,
	}
}

func isSoftwareOrVirtualAdapter(desc string, vendorID, flags uint32) bool {
	if flags&(dxgiAdapterFlagSoftware|dxgiAdapterFlagRemote) != 0 {
		return true
	}
	switch vendorID {
	case 0x1414, // Microsoft Basic Render Driver / Hyper-V
		0x15AD, // VMware SVGA
		0x80EE, // VirtualBox Graphics Adapter
		0x1AF4, // VirtIO GPU
		0x1B36, // Red Hat QXL
		0x1234, // QEMU / Bochs VGA
		0x1AB8, // Parallels Display
		0x5853: // Xen Virtual Display
		return true
	}
	lower := strings.ToLower(desc)
	for _, kw := range []string{
		"basic render",
		"microsoft basic",
		"warp",
		"vmware",
		"svga",
		"virtualbox",
		"vbox",
		"qxl",
		"virtio",
		"hyper-v",
		"parallels",
		"citrix",
		"remote display",
		"llvmpipe",
		"swiftshader",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func shouldForceSoftwareRenderer(info GPUAdapterInfo, pureEnv, mygoEnv string) bool {
	if pureEnv == "1" || mygoEnv == "1" {
		return false
	}
	if pureEnv == "0" || mygoEnv == "0" {
		return true
	}
	// Never force software rendering when the startup DXGI probe itself failed transiently.
	return info.ProbeOK && info.SoftwareOrVirtual
}

// IsSoftwareOrVirtualGPU reports whether the current environment should avoid
// heavy GPU shaders/shadows and use lightweight CPU/software rendering paths.
func IsSoftwareOrVirtualGPU() bool {
	return shouldForceSoftwareRenderer(ProbePrimaryGPU(), os.Getenv("PUREUTILS_GPU"), os.Getenv("MYGO_GPU"))
}

var remoteSessionHook atomic.Pointer[func() bool]

// SetRemoteSessionForTest overrides IsRemoteSession for deterministic unit tests.
func SetRemoteSessionForTest(fn func() bool) (restore func()) {
	var prev *func() bool
	if fn == nil {
		prev = remoteSessionHook.Swap(nil)
	} else {
		f := fn
		prev = remoteSessionHook.Swap(&f)
	}
	return func() {
		remoteSessionHook.Store(prev)
	}
}

func isRemoteSessionFrom(envVal string, metricFn func() bool) bool {
	switch strings.TrimSpace(envVal) {
	case "1":
		return true
	case "0":
		return false
	}
	if metricFn == nil {
		return false
	}
	return metricFn()
}

// IsRemoteSession reports dynamically whether the current desktop session is
// running over Windows Remote Desktop (Terminal Services / RDP). It queries
// GetSystemMetrics(SM_REMOTESESSION) live so a resident process detects
// console <-> RDP reconnects immediately without restarting.
func IsRemoteSession() bool {
	if hook := remoteSessionHook.Load(); hook != nil && *hook != nil {
		return (*hook)()
	}
	return isRemoteSessionFrom(os.Getenv("PUREUTILS_RDP"), func() bool {
		r, _, _ := procGetSystemMetrics.Call(SM_REMOTESESSION)
		return r != 0
	})
}

// ConfigureSoftwareRendererIfNeeded probes the primary DXGI adapter at process
// startup and sets MYGO_GPU=0 when running on a VM/WARP adapter so MyGo uses
// its fast damage-tracked CPU/GDI rasterizer instead of D3D11 WARP or virtual GPUs.
func ConfigureSoftwareRendererIfNeeded() (info GPUAdapterInfo, forcedSoftware bool) {
	info = ProbePrimaryGPU()
	pureEnv := os.Getenv("PUREUTILS_GPU")
	mygoEnv := os.Getenv("MYGO_GPU")
	if pureEnv == "1" || mygoEnv == "1" {
		return info, false
	}
	if mygoEnv == "" && shouldForceSoftwareRenderer(info, pureEnv, mygoEnv) {
		_ = os.Setenv("MYGO_GPU", "0")
		return info, true
	}
	return info, os.Getenv("MYGO_GPU") == "0"
}

// CleanEnvForRelaunch returns a copy of env with internal MyGo renderer
// overrides (MYGO_GPU) removed so installers and relaunched PureUtils
// processes re-probe the GPU freshly while preserving explicit PUREUTILS_GPU overrides.
func CleanEnvForRelaunch(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(key, "MYGO_GPU") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
