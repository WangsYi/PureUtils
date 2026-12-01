//go:build !nopurefind

package host

import (
	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/purefind"
)

const purefindCompiled = true

func builtinPureFind() (PluginFactory, bool) {
	return PluginFactory{
		ID:       purefind.PluginID,
		ModuleID: core.ModuleFind,
		Name:     "PureFind",
		Desc:     i18n.S("全盘文件与应用极速搜索（NTFS USN 引擎、拼音检索与桌面预览联动）", "Instant global file & app search with NTFS USN indexing, Pinyin matching, and suite integration"),
		New:      func() purekit.Plugin { return purefind.NewPlugin() },
	}, true
}

// RunFindHelper runs the portable elevated NTFS USN helper pipe mode when args contain --find-helper.
func RunFindHelper(args []string) (bool, int) {
	return purefind.RunHelperCLI(args)
}
