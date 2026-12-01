//go:build windows

package purefind

import (
	"context"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"pureutils/plugins/purefind/usn"
)

// RunHelperCLI executes the portable elevated NTFS USN pipe server subprocess
// when args contain `--find-helper`. Returns (false, 0) for normal host invocations.
func RunHelperCLI(args []string) (handled bool, exitCode int) {
	var isHelper bool
	var pipeName string
	var parentPID uint32

	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		switch {
		case strings.EqualFold(arg, "--find-helper"):
			isHelper = true
		case strings.EqualFold(arg, "--pipe") && i+1 < len(args):
			pipeName = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(strings.ToLower(arg), "--pipe="):
			pipeName = strings.TrimSpace(arg[len("--pipe="):])
		case strings.EqualFold(arg, "--parent-pid") && i+1 < len(args):
			if v, err := strconv.ParseUint(strings.TrimSpace(args[i+1]), 10, 32); err == nil {
				parentPID = uint32(v)
			}
			i++
		case strings.HasPrefix(strings.ToLower(arg), "--parent-pid="):
			if v, err := strconv.ParseUint(strings.TrimSpace(arg[len("--parent-pid="):]), 10, 32); err == nil {
				parentPID = uint32(v)
			}
		}
	}

	if !isHelper {
		return false, 0
	}
	if pipeName == "" {
		return true, 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if parentPID != 0 {
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, parentPID); err == nil {
			go func() {
				defer windows.CloseHandle(h)
				_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
				stop()
			}()
		}
	}

	srv := usn.NewPipeServer(pipeName, usn.NewNativeVolumeSource())
	if err := srv.ListenAndServe(ctx); err != nil {
		return true, 1
	}
	return true, 0
}
