package purekit

import (
	"time"

	mygoui "github.com/egoist/mygo/ui"
)

// NotificationKind controls accent color and default icon styling of an in-app notification toast.
type NotificationKind string

const (
	NotifyInfo    NotificationKind = "info"
	NotifySuccess NotificationKind = "success"
	NotifyWarning NotificationKind = "warning"
	NotifyError   NotificationKind = "error"
)

// NotificationAction describes a clickable action button on an in-app notification toast.
type NotificationAction struct {
	ID      string
	Label   string
	Primary bool
	OnClick func()
}

// Notification describes a rich, interactive in-app Mica toast notification.
type Notification struct {
	Title       string
	Body        string
	Kind        NotificationKind
	Icon        *mygoui.SVG
	Duration    time.Duration
	FilePath    string
	FolderPath  string
	OnClick     func()
	Actions     []NotificationAction
	SettingsTab string
}

// RichNotifier is optionally implemented by Host to display interactive in-app
// Mica toast notifications with click-to-open paths and actions instead of OS toasts.
type RichNotifier interface {
	NotifyRich(n Notification)
}

// NotifyRich delivers a rich in-app notification through h when it implements RichNotifier,
// falling back to plain h.Notify otherwise.
func NotifyRich(h Host, n Notification) {
	if h == nil {
		return
	}
	if rn, ok := h.(RichNotifier); ok {
		rn.NotifyRich(n)
		return
	}
	h.Notify(n.Title, n.Body)
}
