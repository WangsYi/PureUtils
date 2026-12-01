//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/svc"

	"pureutils/plugins/purefind/usn"
)

type usnServiceHandler struct {
	pipeName string
}

func (h *usnServiceHandler) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	const cmdsAccepted = svc.AcceptStop | svc.AcceptShutdown
	s <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	srv := usn.NewPipeServer(h.pipeName, usn.NewNativeVolumeSource())
	if err := srv.Start(ctx); err != nil {
		cancel()
		s <- svc.Status{State: svc.Stopped}
		return false, 1
	}

	s <- svc.Status{State: svc.Running, Accepts: cmdsAccepted}

	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			s <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			s <- svc.Status{State: svc.StopPending}
			cancel()
			_ = srv.Close()
			s <- svc.Status{State: svc.Stopped}
			return false, 0
		}
	}
	cancel()
	_ = srv.Close()
	return false, 0
}

type cliAction struct {
	mode     string // "service" | "console" | "install" | "uninstall" | "version"
	source   string
	pipeName string
}

func parseCLIArgs(args []string) cliAction {
	act := cliAction{
		mode:     "service",
		pipeName: usn.DefaultPipeName,
	}
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		switch {
		case strings.EqualFold(arg, "--install-service"):
			act.mode = "install"
		case strings.EqualFold(arg, "--uninstall-service"):
			act.mode = "uninstall"
		case strings.EqualFold(arg, "--console"):
			act.mode = "console"
		case strings.EqualFold(arg, "--version"):
			act.mode = "version"
		case strings.EqualFold(arg, "--source") && i+1 < len(args):
			act.source = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(strings.ToLower(arg), "--source="):
			act.source = strings.TrimSpace(arg[len("--source="):])
		case strings.EqualFold(arg, "--pipe") && i+1 < len(args):
			act.pipeName = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(strings.ToLower(arg), "--pipe="):
			act.pipeName = strings.TrimSpace(arg[len("--pipe="):])
		}
	}
	return act
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	act := parseCLIArgs(args)
	switch act.mode {
	case "version":
		fmt.Printf("PureUtilsUSN protocol v%d\n", usn.ProtocolVersion)
		return 0
	case "install":
		src := act.source
		if src == "" {
			exe, err := os.Executable()
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			src = exe
		}
		if err := usn.InstallServiceDirect(src); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "uninstall":
		if err := usn.UninstallServiceDirect(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "console":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		srv := usn.NewPipeServer(act.pipeName, usn.NewNativeVolumeSource())
		if err := srv.ListenAndServe(ctx); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	default:
		isSvc, err := svc.IsWindowsService()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if !isSvc {
			fmt.Fprintln(os.Stderr, "PureUtilsUSN runs as a Windows Service (use --console for interactive mode).")
			return 2
		}
		if err := svc.Run(usn.ServiceName, &usnServiceHandler{pipeName: act.pipeName}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
}
