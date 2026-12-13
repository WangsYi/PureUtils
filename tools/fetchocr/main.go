//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"pureutils/plugins/pureshot/ocr"
)

func main() {
	outDir := flag.String("out", filepath.Join("libs", "ocr"), "directory where pureocr_engine.dll and PP-OCRv5 models should be placed")
	force := flag.Bool("force", false, "re-download even if enhanced OCR bundle already exists")
	source := flag.String("source", "auto", "download source: auto|ghproxy|ghfast|github")
	customURL := flag.String("url", "", "optional custom mirror or direct download URL")
	flag.Parse()

	absOut, err := filepath.Abs(*outDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fetchocr: resolve output path: %v\n", err)
		os.Exit(1)
	}

	mgr := ocr.NewEngineManager(absOut)
	dllPath := mgr.ManagedDLLPath()
	if !*force && mgr.IsInstalled() {
		if ver, caps, probeErr := ocr.ProbeNativeEngine(dllPath); probeErr == nil {
			fmt.Printf("pureocr-engine already present: %s (%d bytes total, API 0x%08X, caps 0x%02X)\n",
				absOut, mgr.InstalledSizeBytes(), ver, caps)
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	fmt.Printf("Fetching pureocr-engine into %s (source=%s)...\n", absOut, *source)
	var lastPct int64 = -1
	err = mgr.Download(ctx, *source, *customURL, func(downloaded, total int64) {
		if total > 0 {
			pct := downloaded * 100 / total
			if pct >= lastPct+10 || pct == 100 {
				lastPct = pct
				fmt.Printf("  progress: %d%% (%d / %d bytes)\n", pct, downloaded, total)
			}
		}
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "fetchocr: download failed: %v\n", err)
		os.Exit(1)
	}

	ver, caps, err := ocr.ProbeNativeEngine(dllPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fetchocr: probe %s: %v\n", dllPath, err)
		os.Exit(1)
	}
	fmt.Printf("Installed %s (%d bytes total, API 0x%08X, caps 0x%02X)\n",
		absOut, mgr.InstalledSizeBytes(), ver, caps)
}
