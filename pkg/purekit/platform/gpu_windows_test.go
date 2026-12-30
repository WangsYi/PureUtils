//go:build windows

package platform

import "testing"

func TestIsSoftwareOrVirtualAdapter(t *testing.T) {
	tests := []struct {
		name     string
		desc     string
		vendorID uint32
		flags    uint32
		want     bool
	}{
		{name: "AMD Radeon 780M", desc: "AMD Radeon 780M Graphics", vendorID: 0x1002, flags: 0, want: false},
		{name: "NVIDIA RTX 4070", desc: "NVIDIA GeForce RTX 4070", vendorID: 0x10DE, flags: 0, want: false},
		{name: "Intel Iris Xe", desc: "Intel(R) Iris(R) Xe Graphics", vendorID: 0x8086, flags: 0, want: false},
		{name: "Qualcomm Adreno", desc: "Qualcomm(R) Adreno(TM) X1-85 GPU", vendorID: 0x5143, flags: 0, want: false},
		{name: "WARP software flag", desc: "Microsoft Basic Render Driver", vendorID: 0x1414, flags: dxgiAdapterFlagSoftware, want: true},
		{name: "Microsoft Basic no flag", desc: "Microsoft Basic Display Adapter", vendorID: 0x1414, flags: 0, want: true},
		{name: "Remote flag", desc: "Custom Display Adapter", vendorID: 0x1002, flags: dxgiAdapterFlagRemote, want: true},
		{name: "VMware SVGA 3D", desc: "VMware SVGA 3D", vendorID: 0x15AD, flags: 0, want: true},
		{name: "VirtualBox", desc: "VirtualBox Graphics Adapter (WDDM)", vendorID: 0x80EE, flags: 0, want: true},
		{name: "QEMU Standard", desc: "QEMU Standard VGA", vendorID: 0x1234, flags: 0, want: true},
		{name: "VirtIO GPU", desc: "Red Hat VirtIO GPU DOD controller", vendorID: 0x1AF4, flags: 0, want: true},
		{name: "Red Hat QXL", desc: "Red Hat QXL controller", vendorID: 0x1B36, flags: 0, want: true},
		{name: "Parallels", desc: "Parallels Display Adapter (WDDM)", vendorID: 0x1AB8, flags: 0, want: true},
		{name: "Hyper-V RemoteFX", desc: "Microsoft Hyper-V Video", vendorID: 0x1235, flags: 0, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSoftwareOrVirtualAdapter(tc.desc, tc.vendorID, tc.flags); got != tc.want {
				t.Fatalf("isSoftwareOrVirtualAdapter(%q, 0x%04X, 0x%X) = %v, want %v",
					tc.desc, tc.vendorID, tc.flags, got, tc.want)
			}
		})
	}
}

func TestProbePrimaryGPU(t *testing.T) {
	info := ProbePrimaryGPU()
	if !info.ProbeOK {
		t.Fatalf("ProbePrimaryGPU returned ProbeOK=false: %+v", info)
	}
	if info.Description == "" {
		t.Fatalf("ProbePrimaryGPU returned empty description: %+v", info)
	}
	t.Logf("Primary DXGI adapter: desc=%q vendor=0x%04X device=0x%04X vram=%dMB flags=0x%X soft=%v",
		info.Description, info.VendorID, info.DeviceID, info.DedicatedVideoMemory/(1024*1024), info.Flags, info.SoftwareOrVirtual)
}

func TestConfigureSoftwareRendererOverrides(t *testing.T) {
	t.Setenv("MYGO_GPU", "")
	t.Setenv("PUREUTILS_GPU", "0")
	_, forced := ConfigureSoftwareRendererIfNeeded()
	if !forced || !IsSoftwareOrVirtualGPU() {
		t.Fatalf("expected PUREUTILS_GPU=0 to force software renderer, forced=%v soft=%v", forced, IsSoftwareOrVirtualGPU())
	}

	t.Setenv("MYGO_GPU", "")
	t.Setenv("PUREUTILS_GPU", "1")
	_, forced = ConfigureSoftwareRendererIfNeeded()
	if forced || IsSoftwareOrVirtualGPU() {
		t.Fatalf("expected PUREUTILS_GPU=1 to allow GPU renderer, forced=%v soft=%v", forced, IsSoftwareOrVirtualGPU())
	}
}

func TestShouldForceSoftwareRendererFailedProbeDoesNotForceSoftware(t *testing.T) {
	failed := GPUAdapterInfo{ProbeOK: false, SoftwareOrVirtual: true}
	if shouldForceSoftwareRenderer(failed, "", "") {
		t.Fatal("failed DXGI probe (ProbeOK=false) must not force software rendering by default")
	}
	if !shouldForceSoftwareRenderer(failed, "0", "") || !shouldForceSoftwareRenderer(failed, "", "0") {
		t.Fatal("explicit PUREUTILS_GPU=0 or MYGO_GPU=0 must still force software rendering")
	}
	if shouldForceSoftwareRenderer(GPUAdapterInfo{ProbeOK: true, SoftwareOrVirtual: true}, "1", "") {
		t.Fatal("explicit PUREUTILS_GPU=1 must override virtual GPU software fallback")
	}
	if !shouldForceSoftwareRenderer(GPUAdapterInfo{ProbeOK: true, SoftwareOrVirtual: true}, "", "") {
		t.Fatal("verified virtual/software GPU (ProbeOK=true, SoftwareOrVirtual=true) must force software rendering")
	}
}

func TestCleanEnvForRelaunch(t *testing.T) {
	orig := []string{
		"PATH=C:\\Windows",
		"MYGO_GPU=0",
		"PUREUTILS_GPU=0",
		"mygo_gpu=1",
		"TEMP=C:\\Temp",
	}
	origCopy := append([]string(nil), orig...)
	got := CleanEnvForRelaunch(orig)

	want := []string{
		"PATH=C:\\Windows",
		"PUREUTILS_GPU=0",
		"TEMP=C:\\Temp",
	}
	if len(got) != len(want) {
		t.Fatalf("CleanEnvForRelaunch len = %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("CleanEnvForRelaunch[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	for i := range orig {
		if orig[i] != origCopy[i] {
			t.Fatalf("input slice mutated at %d: %q != %q", i, orig[i], origCopy[i])
		}
	}
}

func TestIsRemoteSessionDynamicAndEnvOverride(t *testing.T) {
	if !isRemoteSessionFrom("1", func() bool { return false }) {
		t.Fatal("expected PUREUTILS_RDP=1 to report remote session")
	}
	if isRemoteSessionFrom("0", func() bool { return true }) {
		t.Fatal("expected PUREUTILS_RDP=0 to disable remote session detection")
	}
	if !isRemoteSessionFrom("", func() bool { return true }) {
		t.Fatal("expected live metric true to report remote session")
	}
	if isRemoteSessionFrom("", func() bool { return false }) {
		t.Fatal("expected live metric false to report local session")
	}

	remote := false
	restore := SetRemoteSessionForTest(func() bool { return remote })
	defer restore()

	if IsRemoteSession() {
		t.Fatal("expected IsRemoteSession() == false before RDP attach")
	}
	remote = true
	if !IsRemoteSession() {
		t.Fatal("expected IsRemoteSession() == true dynamically after RDP attach")
	}
	remote = false
	if IsRemoteSession() {
		t.Fatal("expected IsRemoteSession() == false dynamically after console return")
	}
}
