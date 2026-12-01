//go:build windows

package main

import (
	"testing"

	"pureutils/plugins/purefind/usn"
)

func TestParseCLIArgs(t *testing.T) {
	if got := parseCLIArgs(nil); got.mode != "service" || got.pipeName != usn.DefaultPipeName {
		t.Fatalf("default parseCLIArgs = %+v", got)
	}
	if got := parseCLIArgs([]string{"--install-service", "--source", `C:\tmp\PureUtilsUSN.exe`}); got.mode != "install" || got.source != `C:\tmp\PureUtilsUSN.exe` {
		t.Fatalf("install parseCLIArgs = %+v", got)
	}
	if got := parseCLIArgs([]string{"--uninstall-service"}); got.mode != "uninstall" {
		t.Fatalf("uninstall parseCLIArgs = %+v", got)
	}
	if got := parseCLIArgs([]string{"--console", `--pipe=\\.\pipe\custom`}); got.mode != "console" || got.pipeName != `\\.\pipe\custom` {
		t.Fatalf("console parseCLIArgs = %+v", got)
	}
	if code := run([]string{"--version"}); code != 0 {
		t.Fatalf("run(--version) = %d, want 0", code)
	}
}
