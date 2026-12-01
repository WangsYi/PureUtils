//go:build windows

package usn

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	// ServiceName is the Windows Service name hosting the NTFS USN index pipe.
	ServiceName = "PureUtilsUSN"
	// ServiceDisplayName is the human-readable Windows Service display name.
	ServiceDisplayName = "PureUtils NTFS Index Service"
	// ServiceDescription explains what the Windows Service performs.
	ServiceDescription = "Provides read-only NTFS MFT and USN Change Journal metadata over a local Named Pipe for PureUtils PureFind."
	// ServiceExeName is the standalone service binary placed in an admin-only directory.
	ServiceExeName = "PureUtilsUSN.exe"
)

// ErrElevationCanceled is returned when the user declines or cancels UAC.
var ErrElevationCanceled = errors.New("administrator elevation canceled")

var procShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

type shellExecuteInfoW struct {
	CbSize       uint32
	FMask        uint32
	Hwnd         uintptr
	LpVerb       *uint16
	LpFile       *uint16
	LpParameters *uint16
	LpDirectory  *uint16
	NShow        int32
	HInstApp     uintptr
	LpIDList     uintptr
	LpClass      *uint16
	HkeyClass    uintptr
	DwHotKey     uint32
	HIconMonitor uintptr
	HProcess     uintptr
}

// ServiceInstallDir returns the privileged installation directory (%ProgramFiles%\PureUtilsUSN)
// so LocalSystem binaries are never loaded from user-writable %LOCALAPPDATA%.
func ServiceInstallDir() string {
	pf := strings.TrimSpace(os.Getenv("ProgramFiles"))
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "PureUtilsUSN")
}

// ServiceTargetExePath returns the full path where PureUtilsUSN.exe is installed for the service.
func ServiceTargetExePath() string {
	return filepath.Join(ServiceInstallDir(), ServiceExeName)
}

// ServiceStatus inspects SCM without requiring administrator rights.
func ServiceStatus() (installed bool, running bool, exePath string, err error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, false, "", err
	}
	defer windows.CloseServiceHandle(scm)

	namePtr, _ := windows.UTF16PtrFromString(ServiceName)
	svcH, err := windows.OpenService(scm, namePtr, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	runtime.KeepAlive(namePtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return false, false, "", nil
		}
		return false, false, "", err
	}
	defer windows.CloseServiceHandle(svcH)

	var status windows.SERVICE_STATUS
	if qerr := windows.QueryServiceStatus(svcH, &status); qerr == nil {
		running = status.CurrentState == windows.SERVICE_RUNNING
	}

	var bytesNeeded uint32
	_ = windows.QueryServiceConfig(svcH, nil, 0, &bytesNeeded)
	if bytesNeeded > 0 {
		buf := make([]byte, bytesNeeded)
		cfg := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
		if cerr := windows.QueryServiceConfig(svcH, cfg, bytesNeeded, &bytesNeeded); cerr == nil && cfg.BinaryPathName != nil {
			exePath = windows.UTF16PtrToString(cfg.BinaryPathName)
		}
	}
	return true, running, exePath, nil
}

// InstallServiceDirect copies sourceExePath into the privileged Program Files folder,
// creates or updates the LocalSystem auto-start service, and starts it. Caller must be elevated.
func InstallServiceDirect(sourceExePath string) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return ErrAccessDenied
	}
	src := strings.TrimSpace(sourceExePath)
	if src == "" {
		return errors.New("usn: missing source executable path")
	}
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("usn: stat %s: %w", src, err)
	}

	targetDir := ServiceInstallDir()
	targetExe := filepath.Join(targetDir, ServiceExeName)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("usn: create %s: %w", targetDir, err)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("usn: connect SCM: %w", err)
	}
	defer m.Disconnect()

	if existing, oerr := m.OpenService(ServiceName); oerr == nil {
		_ = stopServiceWait(existing, 10*time.Second)
		_ = existing.Close()
	}

	if !samePathClean(src, targetExe) {
		if err := copyFileOverwrite(src, targetExe); err != nil {
			return fmt.Errorf("usn: install binary to %s: %w", targetExe, err)
		}
	}

	cfg := mgr.Config{
		ServiceType:  windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:    mgr.StartAutomatic,
		ErrorControl: mgr.ErrorNormal,
		DisplayName:  ServiceDisplayName,
		Description:  ServiceDescription,
	}

	s, err := m.OpenService(ServiceName)
	if err != nil {
		s, err = m.CreateService(ServiceName, targetExe, cfg)
		if err != nil {
			return fmt.Errorf("usn: CreateService(%s): %w", ServiceName, err)
		}
	} else {
		cfg.BinaryPathName = targetExe
		if uerr := s.UpdateConfig(cfg); uerr != nil {
			_ = s.Close()
			return fmt.Errorf("usn: UpdateConfig(%s): %w", ServiceName, uerr)
		}
	}
	defer s.Close()

	if err := startServiceWait(s, 10*time.Second); err != nil {
		return fmt.Errorf("usn: start service: %w", err)
	}
	return nil
}

// UninstallServiceDirect stops and deletes PureUtilsUSN and removes %ProgramFiles%\PureUtilsUSN.
func UninstallServiceDirect() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return ErrAccessDenied
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("usn: connect SCM: %w", err)
	}
	defer m.Disconnect()

	if s, err := m.OpenService(ServiceName); err == nil {
		_ = stopServiceWait(s, 10*time.Second)
		derr := s.Delete()
		_ = s.Close()
		if derr != nil && !errors.Is(derr, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return fmt.Errorf("usn: Delete(%s): %w", ServiceName, derr)
		}
	}

	targetDir := ServiceInstallDir()
	for i := 0; i < 10; i++ {
		if rerr := os.RemoveAll(targetDir); rerr == nil || os.IsNotExist(rerr) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil
}

// InstallServiceElevated installs and starts the PureUtilsUSN Windows Service, prompting once via UAC if needed.
func InstallServiceElevated(sourceExePath string) error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return InstallServiceDirect(sourceExePath)
	}
	src := strings.TrimSpace(sourceExePath)
	if src == "" {
		return errors.New("usn: missing PureUtilsUSN.exe path")
	}
	args := fmt.Sprintf(`--install-service --source "%s"`, src)
	return runElevatedAndWait(src, args, 30*time.Second)
}

// UninstallServiceElevated stops and removes the PureUtilsUSN Windows Service, prompting once via UAC if needed.
func UninstallServiceElevated(fallbackExePath string) error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return UninstallServiceDirect()
	}
	target := ServiceTargetExePath()
	if _, err := os.Stat(target); err != nil {
		target = strings.TrimSpace(fallbackExePath)
	}
	if target == "" {
		return errors.New("usn: PureUtilsUSN.exe not found for uninstall")
	}
	// Run from the copy in Temp or fallbackExePath so Delete/RemoveAll of %ProgramFiles%\PureUtilsUSN never fails on locked exe.
	runner := target
	if strings.EqualFold(filepath.Dir(target), ServiceInstallDir()) && strings.TrimSpace(fallbackExePath) != "" {
		if _, err := os.Stat(fallbackExePath); err == nil {
			runner = fallbackExePath
		}
	}
	return runElevatedAndWait(runner, `--uninstall-service`, 30*time.Second)
}

func runElevatedAndWait(exePath, params string, timeout time.Duration) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exePath)
	paramPtr, _ := windows.UTF16PtrFromString(params)
	dirPtr, _ := windows.UTF16PtrFromString(filepath.Dir(exePath))
	const seeMaskNoCloseProcess = 0x00000040
	sei := shellExecuteInfoW{
		CbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		FMask:        seeMaskNoCloseProcess,
		LpVerb:       verb,
		LpFile:       file,
		LpParameters: paramPtr,
		LpDirectory:  dirPtr,
		NShow:        windows.SW_HIDE,
	}
	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	runtime.KeepAlive(verb)
	runtime.KeepAlive(file)
	runtime.KeepAlive(paramPtr)
	runtime.KeepAlive(dirPtr)
	if r == 0 {
		if callErr == windows.ERROR_CANCELLED {
			return ErrElevationCanceled
		}
		return fmt.Errorf("ShellExecuteExW(runas) failed (%v)", callErr)
	}
	if sei.HProcess == 0 {
		return errors.New("ShellExecuteExW did not return process handle")
	}
	h := windows.Handle(sei.HProcess)
	defer windows.CloseHandle(h)

	ev, werr := windows.WaitForSingleObject(h, uint32(timeout.Milliseconds()))
	if ev == uint32(windows.WAIT_TIMEOUT) {
		return errors.New("elevated service command timed out")
	}
	if ev != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("wait elevated command: %w", werr)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("elevated service command exited with code %d", code)
	}
	return nil
}

func stopServiceWait(s *mgr.Service, timeout time.Duration) error {
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	st, err = s.Control(svc.Stop)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for st.State != svc.Stopped {
		if time.Now().After(deadline) {
			return errors.New("timeout waiting for service to stop")
		}
		time.Sleep(150 * time.Millisecond)
		st, err = s.Query()
		if err != nil {
			return err
		}
	}
	return nil
}

func startServiceWait(s *mgr.Service, timeout time.Duration) error {
	st, err := s.Query()
	if err == nil && st.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		st, err := s.Query()
		if err == nil && st.State == svc.Running {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timeout waiting for service to start")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func samePathClean(a, b string) bool {
	ca, ea := filepath.Abs(a)
	cb, eb := filepath.Abs(b)
	if ea != nil {
		ca = filepath.Clean(a)
	}
	if eb != nil {
		cb = filepath.Clean(b)
	}
	return strings.EqualFold(ca, cb)
}

func copyFileOverwrite(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
