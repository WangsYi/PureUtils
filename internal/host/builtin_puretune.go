//go:build !nopuretune

package host

import (
	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/puretune"
)

const puretuneCompiled = true

func builtinPureTune() (PluginFactory, bool) {
	return PluginFactory{
		ID:       puretune.PluginID,
		ModuleID: core.ModuleTune,
		Name:     "PureTune",
		Desc:     i18n.S("系统优化与 Edge 清理，支持预设优化、按需提权与快照精确还原", "System optimizer & Edge cleanup with presets, on-demand elevation & snapshot rollback"),
		New:      func() purekit.Plugin { return puretune.NewPlugin() },
	}, true
}

// RunTuneHelper handles --tune-apply helper invocation when launched elevated.
func RunTuneHelper(args []string) (bool, int) {
	return puretune.RunHelperCLI(args)
}
