//go:build !windows

package host

import (
	"errors"

	"github.com/egoist/mygo/ui"
)

type appIconCache struct{}

func newAppIconCache(_ int, _ func()) *appIconCache { return nil }
func (*appIconCache) Request(_, _ string) *ui.Bitmap { return nil }
func (*appIconCache) Stop() {}

func scanInstalledApps() []AppEntry { return nil }

func launchAppEntry(_ AppEntry, _ bool) error {
	return errors.New("app launching is only supported on Windows")
}
