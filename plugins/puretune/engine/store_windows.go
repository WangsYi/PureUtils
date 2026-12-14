//go:build windows

package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// WindowsRegStore reads and writes live Windows registry entries using 64-bit registry view.
type WindowsRegStore struct{}

// NewWindowsRegStore returns a production RegStore backed by Win32 registry APIs.
func NewWindowsRegStore() *WindowsRegStore {
	return &WindowsRegStore{}
}

func winRootKey(hive RegHive) registry.Key {
	if normalizeHive(hive) == HiveHKCU {
		return registry.CURRENT_USER
	}
	return registry.LOCAL_MACHINE
}

func (w *WindowsRegStore) ReadValue(hive RegHive, keyPath, valueName string) (RegValue, error) {
	clean := normalizeKeyPath(keyPath)
	if clean == "" {
		return RegValue{}, errors.New("empty registry key path")
	}
	k, err := registry.OpenKey(winRootKey(hive), clean, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return RegValue{Existed: false}, nil
		}
		return RegValue{}, err
	}
	defer k.Close()

	n, valType, err := k.GetValue(valueName, nil)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return RegValue{Existed: false}, nil
		}
		return RegValue{}, err
	}
	var raw []byte
	if n > 0 {
		raw = make([]byte, n)
		got, vt2, gerr := k.GetValue(valueName, raw)
		if gerr != nil {
			if errors.Is(gerr, registry.ErrNotExist) {
				return RegValue{Existed: false}, nil
			}
			return RegValue{}, gerr
		}
		valType = vt2
		if got <= len(raw) {
			raw = raw[:got]
		}
	}

	out := RegValue{
		Existed:  true,
		RawType:  valType,
		RawBytes: raw,
	}
	switch valType {
	case registry.DWORD:
		if len(raw) >= 4 {
			out.DWORD = binary.LittleEndian.Uint32(raw[:4])
		} else if dw, _, derr := k.GetIntegerValue(valueName); derr == nil {
			out.DWORD = uint32(dw)
		}
	case registry.SZ, registry.EXPAND_SZ:
		if s, _, serr := k.GetStringValue(valueName); serr == nil {
			out.String = s
		}
	}
	return out, nil
}

func (w *WindowsRegStore) WriteValue(hive RegHive, keyPath, valueName string, val RegValue) error {
	clean := normalizeKeyPath(keyPath)
	if clean == "" {
		return errors.New("empty registry key path")
	}
	k, _, err := registry.CreateKey(winRootKey(hive), clean, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer k.Close()

	// Preserve bit-exact original payload/type when restoring from baseline RawBytes.
	if len(val.RawBytes) > 0 && val.RawType != RegTypeNone {
		vp, verr := windows.UTF16PtrFromString(valueName)
		if verr != nil {
			return verr
		}
		return regSetValueEx(windows.Handle(k), vp, val.RawType, &val.RawBytes[0], uint32(len(val.RawBytes)))
	}

	switch val.RawType {
	case RegTypeNone, RegTypeDWORD:
		return k.SetDWordValue(valueName, val.DWORD)
	case RegTypeSZ:
		return k.SetStringValue(valueName, val.String)
	case RegTypeExpandSZ:
		return k.SetExpandStringValue(valueName, val.String)
	default:
		vp, verr := windows.UTF16PtrFromString(valueName)
		if verr != nil {
			return verr
		}
		return regSetValueEx(windows.Handle(k), vp, val.RawType, nil, 0)
	}
}

func (w *WindowsRegStore) DeleteValue(hive RegHive, keyPath, valueName string) error {
	clean := normalizeKeyPath(keyPath)
	if clean == "" {
		return errors.New("empty registry key path")
	}
	k, err := registry.OpenKey(winRootKey(hive), clean, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()

	if err := k.DeleteValue(valueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func (w *WindowsRegStore) DeleteKeyIfEmpty(hive RegHive, keyPath string) (bool, error) {
	clean := normalizeKeyPath(keyPath)
	if clean == "" || !IsAllowedKeyPath(clean) {
		return false, fmt.Errorf("disallowed registry key cleanup path: %q", keyPath)
	}
	root := winRootKey(hive)
	k, err := registry.OpenKey(root, clean, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	st, statErr := k.Stat()
	_ = k.Close()
	if statErr != nil {
		return false, statErr
	}
	if st.ValueCount != 0 || st.SubKeyCount != 0 {
		return false, nil
	}

	kp, perr := windows.UTF16PtrFromString(strings.ReplaceAll(clean, "/", `\`))
	if perr != nil {
		return false, perr
	}
	derr := regDeleteKeyEx(windows.Handle(root), kp)
	if derr != nil {
		if errors.Is(derr, registry.ErrNotExist) || errors.Is(derr, windows.ERROR_FILE_NOT_FOUND) {
			return false, nil
		}
		return false, derr
	}
	return true, nil
}

var (
	modAdvapi32Tune    = windows.NewLazySystemDLL("advapi32.dll")
	procRegDeleteKeyEx = modAdvapi32Tune.NewProc("RegDeleteKeyExW")
	procRegSetValueEx  = modAdvapi32Tune.NewProc("RegSetValueExW")
)

func regSetValueEx(hKey windows.Handle, valueName *uint16, valType uint32, data *byte, size uint32) error {
	r0, _, _ := procRegSetValueEx.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(valueName)),
		0,
		uintptr(valType),
		uintptr(unsafe.Pointer(data)),
		uintptr(size),
	)
	if r0 != 0 {
		return windows.Errno(r0)
	}
	return nil
}

func regDeleteKeyEx(hKey windows.Handle, subKey *uint16) error {
	r0, _, _ := procRegDeleteKeyEx.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(subKey)),
		uintptr(registry.WOW64_64KEY),
		0,
	)
	if r0 != 0 {
		return windows.Errno(r0)
	}
	return nil
}
