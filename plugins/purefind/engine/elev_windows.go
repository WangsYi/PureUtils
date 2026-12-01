//go:build windows

package engine

import "golang.org/x/sys/windows"

func currentProcessElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}
