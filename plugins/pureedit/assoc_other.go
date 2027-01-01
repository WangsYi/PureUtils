//go:build !windows

package pureedit

// IsContextMenuRegistered is a no-op outside Windows.
func IsContextMenuRegistered() bool { return false }

// RegisterContextMenu is a no-op outside Windows.
func RegisterContextMenu() error { return nil }

// UnregisterContextMenu is a no-op outside Windows.
func UnregisterContextMenu() error { return nil }
