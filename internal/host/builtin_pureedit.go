//go:build !nopureedit

package host

import (
	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/pureedit"
)

const pureeditCompiled = true

func builtinPureEdit() (PluginFactory, bool) {
	return PluginFactory{
		ID:       pureedit.PluginID,
		ModuleID: core.ModuleEdit,
		Name:     "PureEdit",
		Desc:     i18n.S("轻量代码与 Markdown 编辑器（高亮、分栏/专注写作、草稿恢复与文本对比）", "Lightweight code & Markdown editor with highlighting, split/focus writing, session restore & diff"),
		New:      func() purekit.Plugin { return pureedit.NewPlugin() },
	}, true
}
