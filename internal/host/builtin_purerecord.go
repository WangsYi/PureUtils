//go:build !nopurerecord

package host

import (
	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/purerecord"
)

const purerecordCompiled = true

func builtinPureRecord() (PluginFactory, bool) {
	return PluginFactory{
		ID:       purerecord.PluginID,
		ModuleID: core.ModuleRecord,
		Name:     i18n.S("PureRecord（录屏与微信直发）", "PureRecord (Screen Record & WeChat)"),
		Desc:     i18n.S("区域/窗口/全屏/游戏录制，实时红色边界框与微信预设一键直发", "Region/window/fullscreen/game recording with live border and WeChat export"),
		New:      func() purekit.Plugin { return purerecord.NewPlugin() },
	}, true
}
