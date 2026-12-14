//go:build windows

package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// ParseHelperArgs extracts --tune-apply and --result file paths from CLI arguments.
func ParseHelperArgs(args []string) (handled bool, planPath, resultPath string) {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if strings.EqualFold(arg, "--tune-apply") {
			handled = true
			if i+1 < len(args) {
				planPath = strings.TrimSpace(args[i+1])
				i++
			}
			continue
		}
		if len(arg) > len("--tune-apply=") && strings.EqualFold(arg[:len("--tune-apply=")], "--tune-apply=") {
			handled = true
			planPath = strings.TrimSpace(arg[len("--tune-apply="):])
			continue
		}
		if strings.EqualFold(arg, "--result") {
			if i+1 < len(args) {
				resultPath = strings.TrimSpace(args[i+1])
				i++
			}
			continue
		}
		if len(arg) > len("--result=") && strings.EqualFold(arg[:len("--result=")], "--result=") {
			resultPath = strings.TrimSpace(arg[len("--result="):])
			continue
		}
	}
	return handled, planPath, resultPath
}

// RunHelperCLI executes an elevated --tune-apply plan using the Windows registry
// when launched by PureTune's on-demand single-elevation runner.
func RunHelperCLI(args []string) (bool, int) {
	return runHelperCLIWithStore(args, NewWindowsRegStore())
}

func runHelperCLIWithStore(args []string, store RegStore) (bool, int) {
	handled, planPath, resultPath := ParseHelperArgs(args)
	if !handled {
		return false, 0
	}

	writeRes := func(res ExecResult) {
		if resultPath == "" {
			return
		}
		if data, err := json.MarshalIndent(res, "", "  "); err == nil {
			_ = os.WriteFile(resultPath, data, 0o600)
		}
	}

	if planPath == "" {
		writeRes(ExecResult{FatalError: "missing --tune-apply plan path"})
		return true, 2
	}
	raw, err := os.ReadFile(planPath)
	if err != nil {
		writeRes(ExecResult{FatalError: fmt.Sprintf("read plan: %v", err)})
		return true, 2
	}
	var plan ExecPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		writeRes(ExecResult{FatalError: fmt.Sprintf("decode plan: %v", err)})
		return true, 2
	}

	res := ExecutePlan(store, plan)
	writeRes(res)
	if res.FatalError != "" {
		return true, 2
	}
	for _, r := range res.Results {
		if !r.Success {
			return true, 2
		}
	}
	return true, 0
}
