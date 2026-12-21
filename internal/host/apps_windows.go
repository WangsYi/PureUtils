//go:build windows

package host

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

var (
	modShell32App              = windows.NewLazySystemDLL("shell32.dll")
	procSHCreateItemFromParse  = modShell32App.NewProc("SHCreateItemFromParsingName")
	procShellExecuteAppW       = modShell32App.NewProc("ShellExecuteW")
	modOle32App                = windows.NewLazySystemDLL("ole32.dll")
	procCoTaskMemFreeApp       = modOle32App.NewProc("CoTaskMemFree")

	iidIShellItem = windows.GUID{
		Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee,
		Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe},
	}
	bhidEnumItems = windows.GUID{
		Data1: 0x94f60519, Data2: 0x2850, Data3: 0x4924,
		Data4: [8]byte{0xaa, 0x5a, 0xd1, 0x5e, 0x84, 0x86, 0x80, 0x39},
	}
	iidIEnumShellItems = windows.GUID{
		Data1: 0x70629033, Data2: 0xe363, Data3: 0x4a28,
		Data4: [8]byte{0xa5, 0x67, 0x0d, 0xb7, 0x80, 0x06, 0xe6, 0xd7},
	}
)

const (
	sigdnNormalDisplay          uintptr = 0x00000000
	sigdnParentRelativeParsing  uintptr = 0x80018001
	maxStartMenuDepth                   = 5
)

type comObj struct {
	vtbl *[8]uintptr
}

func (o *comObj) release() {
	if o == nil || o.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o)))
}

func shellItemDisplayName(item *comObj, sigdn uintptr) string {
	var pStr uintptr
	hr, _, _ := syscall.SyscallN(item.vtbl[5], uintptr(unsafe.Pointer(item)), sigdn, uintptr(unsafe.Pointer(&pStr)))
	if int32(hr) < 0 || pStr == 0 {
		return ""
	}
	defer procCoTaskMemFreeApp.Call(pStr)
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(pStr)))
}

func scanInstalledApps() []AppEntry {
	out := make([]AppEntry, 0, 128)
	out = append(out, scanStartMenuShortcuts()...)
	out = append(out, scanRegistryAppPaths()...)
	out = append(out, scanDesktopShortcuts()...)
	out = append(out, scanAppsFolderUWP()...)
	return out
}

func scanStartMenuShortcuts() []AppEntry {
	var roots []string
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		roots = append(roots, filepath.Join(pd, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		roots = append(roots, filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	var out []AppEntry
	for _, root := range roots {
		baseDepth := strings.Count(filepath.Clean(root), string(os.PathSeparator))
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				depth := strings.Count(filepath.Clean(path), string(os.PathSeparator)) - baseDepth
				if depth > maxStartMenuDepth {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if ext != ".lnk" && ext != ".url" && ext != ".appref-ms" {
				return nil
			}
			out = append(out, AppEntry{
				Name:   d.Name(),
				Path:   path,
				Source: "startmenu",
			})
			return nil
		})
	}
	return out
}

func scanDesktopShortcuts() []AppEntry {
	var roots []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		roots = append(roots, filepath.Join(home, "Desktop"))
	}
	if pub := strings.TrimSpace(os.Getenv("PUBLIC")); pub != "" {
		roots = append(roots, filepath.Join(pub, "Desktop"))
	}
	var out []AppEntry
	for _, root := range roots {
		ents, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, d := range ents {
			if d.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if ext != ".lnk" && ext != ".url" {
				continue
			}
			out = append(out, AppEntry{
				Name:   d.Name(),
				Path:   filepath.Join(root, d.Name()),
				Source: "desktop",
			})
		}
	}
	return out
}

func scanRegistryAppPaths() []AppEntry {
	const subKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths`
	var out []AppEntry
	for _, rootKey := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(rootKey, subKey, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		_ = k.Close()
		for _, name := range names {
			sk, err := registry.OpenKey(rootKey, subKey+`\`+name, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			rawVal, _, err := sk.GetStringValue("")
			_ = sk.Close()
			if err != nil || strings.TrimSpace(rawVal) == "" {
				continue
			}
			expanded := strings.TrimSpace(rawVal)
			if expandedVal, expErr := registry.ExpandString(rawVal); expErr == nil {
				expanded = expandedVal
			} else {
				expanded = os.ExpandEnv(rawVal)
			}
			expanded = strings.Trim(strings.TrimSpace(expanded), `"`)
			if expanded == "" {
				continue
			}
			if st, err := os.Stat(expanded); err != nil || st.IsDir() {
				continue
			}
			display := strings.TrimSuffix(name, filepath.Ext(name))
			if display == "" {
				display = filepath.Base(expanded)
			}
			out = append(out, AppEntry{
				Name:   display,
				Path:   expanded,
				Source: "apppaths",
			})
		}
	}
	return out
}

func scanAppsFolderUWP() []AppEntry {
	resCh := make(chan []AppEntry, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer func() {
			if recover() != nil {
				resCh <- nil
			}
		}()
		_ = ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
		defer ole.CoUninitialize()

		parsePtr := platform.Utf16Ptr("shell:AppsFolder")
		var folder *comObj
		hr, _, _ := procSHCreateItemFromParse.Call(
			uintptr(unsafe.Pointer(parsePtr)),
			0,
			uintptr(unsafe.Pointer(&iidIShellItem)),
			uintptr(unsafe.Pointer(&folder)),
		)
		runtime.KeepAlive(parsePtr)
		if int32(hr) < 0 || folder == nil {
			resCh <- nil
			return
		}
		defer folder.release()

		var enumObj *comObj
		hr, _, _ = syscall.SyscallN(
			folder.vtbl[3], // BindToHandler
			uintptr(unsafe.Pointer(folder)),
			0,
			uintptr(unsafe.Pointer(&bhidEnumItems)),
			uintptr(unsafe.Pointer(&iidIEnumShellItems)),
			uintptr(unsafe.Pointer(&enumObj)),
		)
		if int32(hr) < 0 || enumObj == nil {
			resCh <- nil
			return
		}
		defer enumObj.release()

		var out []AppEntry
		for {
			var child *comObj
			var fetched uint32
			hr, _, _ = syscall.SyscallN(
				enumObj.vtbl[3], // Next
				uintptr(unsafe.Pointer(enumObj)),
				1,
				uintptr(unsafe.Pointer(&child)),
				uintptr(unsafe.Pointer(&fetched)),
			)
			if int32(hr) != 0 || fetched == 0 || child == nil {
				if child != nil {
					child.release()
				}
				break
			}
			name := shellItemDisplayName(child, sigdnNormalDisplay)
			aumid := shellItemDisplayName(child, sigdnParentRelativeParsing)
			child.release()

			if name == "" || aumid == "" {
				continue
			}
			// Keep packaged/AUMID apps (usually containing '!' and no path separator).
			// Regular desktop .lnk/exe apps are already covered cleanly by Start Menu & App Paths.
			if strings.ContainsAny(aumid, `\/`) || !strings.Contains(aumid, "!") {
				continue
			}
			out = append(out, AppEntry{
				Name:     name,
				AUMID:    aumid,
				Source:   "uwp",
				Subtitle: i18n.S("Microsoft Store 应用", "Microsoft Store App"),
				IsUWP:    true,
			})
		}
		resCh <- out
	}()
	return <-resCh
}

func launchAppEntry(e AppEntry, elevated bool) error {
	if e.IsUWP && e.AUMID != "" {
		verb := platform.Utf16Ptr("open")
		file := platform.Utf16Ptr("explorer.exe")
		params := platform.Utf16Ptr(`shell:AppsFolder\` + e.AUMID)
		r, _, err := procShellExecuteAppW.Call(
			0,
			uintptr(unsafe.Pointer(verb)),
			uintptr(unsafe.Pointer(file)),
			uintptr(unsafe.Pointer(params)),
			0,
			uintptr(windows.SW_SHOWNORMAL),
		)
		runtime.KeepAlive(verb)
		runtime.KeepAlive(file)
		runtime.KeepAlive(params)
		if r <= 32 {
			return err
		}
		return nil
	}
	if e.Path == "" {
		return nil
	}
	if !elevated {
		return platform.OpenPath(e.Path)
	}
	verb := platform.Utf16Ptr("runas")
	file := platform.Utf16Ptr(e.Path)
	dir := platform.Utf16Ptr(filepath.Dir(e.Path))
	r, _, err := procShellExecuteAppW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		uintptr(unsafe.Pointer(dir)),
		uintptr(windows.SW_SHOWNORMAL),
	)
	runtime.KeepAlive(verb)
	runtime.KeepAlive(file)
	runtime.KeepAlive(dir)
	if r <= 32 {
		return err
	}
	return nil
}
