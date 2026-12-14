//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"pureutils/plugins/puremonitor/collector"
)

func main() {
	outDir := flag.String("out", filepath.Join("libs", "sensors"), "directory where PawnIO_setup.exe and signed .bin modules should be placed")
	force := flag.Bool("force", false, "re-download even if PawnIO setup and modules already exist")
	source := flag.String("source", collector.SensorSourceAuto, "download source: auto|ghproxy|ghfast|github")
	customURL := flag.String("url", "", "optional custom mirror or direct download URL")
	flag.Parse()

	absOut, err := filepath.Abs(*outDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fetchsensors: resolve output path: %v\n", err)
		os.Exit(1)
	}

	mgr := collector.NewSensorExtManagerDir(absOut)
	mgr.SetBundledDirs(nil)
	// Always stage PawnIO_setup.exe into the offline bundle directory even when
	// the build machine already has the PawnIO driver installed.
	mgr.SetDriverCheckFn(func() bool { return false })

	if !*force {
		if st := mgr.Status(); st.SetupDownloaded && st.ModulesReady {
			fmt.Printf("PawnIO offline bundle already present: %s (%s, %d modules)\n", absOut, st.SetupPath, st.ModuleCount)
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	fmt.Printf("Fetching PawnIO setup & sensor modules into %s (source=%s)...\n", absOut, *source)
	if err := mgr.Download(ctx, *source, *customURL); err != nil {
		fmt.Fprintf(os.Stderr, "fetchsensors: download failed: %v\n", err)
		os.Exit(1)
	}

	st := mgr.Status()
	if !st.SetupDownloaded || !st.ModulesReady {
		fmt.Fprintf(os.Stderr, "fetchsensors: incomplete offline bundle in %s (setup=%v modules=%d)\n", absOut, st.SetupDownloaded, st.ModuleCount)
		os.Exit(1)
	}
	fmt.Printf("Installed PawnIO offline bundle into %s (%s, %d modules)\n", absOut, st.SetupPath, st.ModuleCount)
}
