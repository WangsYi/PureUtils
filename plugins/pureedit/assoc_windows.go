//go:build windows

package pureedit

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"

	"pureutils/pkg/purekit/i18n"
)

const contextMenuKeyPath = `Software\Classes\*\shell\PureEdit`

// IsContextMenuRegistered reports whether the HKCU Explorer context-menu entry is present.
func IsContextMenuRegistered() bool {
	if os.Getenv("PUREUTILS_INSTANCE_ID") != "" {
		return false
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, contextMenuKeyPath+`\command`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue("")
	return err == nil && strings.Contains(strings.ToLower(val), "--edit")
}

// RegisterContextMenu adds a zero-admin HKCU "Open with PureEdit" entry to Explorer's context menu.
func RegisterContextMenu() error {
	if os.Getenv("PUREUTILS_INSTANCE_ID") != "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("pureedit: executable path: %w", err)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, contextMenuKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("pureedit: create context menu key: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue("", i18n.S("用 PureEdit 打开", "Open with PureEdit")); err != nil {
		return err
	}
	_ = k.SetStringValue("Icon", fmt.Sprintf(`"%s",0`, exe))

	ck, _, err := registry.CreateKey(registry.CURRENT_USER, contextMenuKeyPath+`\command`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("pureedit: create context menu command key: %w", err)
	}
	defer ck.Close()
	return ck.SetStringValue("", fmt.Sprintf(`"%s" --edit "%%1"`, exe))
}

// UnregisterContextMenu removes the HKCU Explorer context-menu entry.
func UnregisterContextMenu() error {
	if os.Getenv("PUREUTILS_INSTANCE_ID") != "" {
		return nil
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, contextMenuKeyPath+`\command`)
	err := registry.DeleteKey(registry.CURRENT_USER, contextMenuKeyPath)
	if err == registry.ErrNotExist {
		return nil
	}
	return err
}
