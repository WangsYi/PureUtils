//go:build windows

package purezip

import (
	"strings"

	"github.com/egoist/mygo"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purezip/zipshell"
)

var _ purekit.SetupGuideProvider = (*Plugin)(nil)

// SetupGuideItems exposes PureZip's Explorer context menu and archive file association setup.
func (p *Plugin) SetupGuideItems(_ func()) []purekit.SetupGuideItem {
	headless := p.headless()

	var ctxReg, assocReg bool
	if !headless {
		ctxReg = zipshell.ContextMenuRegistered()
		assocReg = zipshell.FileAssocRegistered()
	}

	state := purekit.SetupStateRecommended
	statusText := i18n.S("未注册", "Not Set")
	switch {
	case ctxReg && assocReg:
		state = purekit.SetupStateReady
		statusText = i18n.S("已就绪", "Ready")
	case ctxReg || assocReg:
		state = purekit.SetupStateOptional
		statusText = i18n.S("部分注册", "Partial")
	}

	var actions []purekit.SetupAction
	if !ctxReg || !assocReg {
		actions = append(actions, purekit.SetupAction{
			ID:      "purezip.register_shell",
			Label:   i18n.S("一键注册", "Register"),
			Primary: true,
			Run: func() error {
				if headless {
					return nil
				}
				if !zipshell.ContextMenuRegistered() {
					if err := zipshell.RegisterContextMenu(); err != nil {
						return err
					}
				}
				if !zipshell.FileAssocRegistered() {
					if err := zipshell.RegisterFileAssoc(); err != nil {
						return err
					}
				}
				return nil
			},
		})
	}
	actions = append(actions, purekit.SetupAction{
		ID:    "purezip.default_apps",
		Label: i18n.S("默认应用", "Default Apps"),
		Run: func() error {
			if headless {
				return nil
			}
			if !zipshell.FileAssocRegistered() {
				_ = zipshell.RegisterFileAssoc()
			}
			return mygo.Shell.OpenExternal(zipshell.DefaultAppsURI)
		},
	})

	curExtractDir := strings.TrimSpace(p.Config().DefaultExtractFolder)
	extractStatus := i18n.S("同目录", "Beside File")
	if curExtractDir != "" {
		extractStatus = i18n.S("自定义", "Custom")
	}

	return []purekit.SetupGuideItem{
		{
			ID:          "purezip.extract_folder",
			PluginID:    PluginID,
			ModuleName:  "PureZip",
			Category:    purekit.SetupCategoryPaths,
			Order:       30,
			Icon:        pureui.IconPackage,
			Title:       i18n.S("压缩包解压", "Archive Extraction"),
			Summary:     i18n.S("留空则解压到压缩包同目录", "Blank = extract beside the archive"),
			Detail:      i18n.S("可指定桌面或下载目录为固定解压位置", "Pick a fixed folder or leave empty for beside archive"),
			State:       purekit.SetupStateReady,
			StatusText:  extractStatus,
			SettingsTab: PluginID,
			PathConfig: &purekit.SetupPathConfig{
				Current:     curExtractDir,
				Default:     "",
				Placeholder: i18n.S("留空：压缩包同目录", "Blank: beside archive"),
				DialogTitle: i18n.S("选择默认解压目录", "Select Default Extraction Folder"),
				AllowEmpty:  true,
				Apply: func(dir string) error {
					next := p.Config()
					next.DefaultExtractFolder = strings.TrimSpace(dir)
					return p.ApplyConfig(next)
				},
			},
		},
		{
			ID:          "purezip.shell",
			PluginID:    PluginID,
			ModuleName:  "PureZip",
			Category:    purekit.SetupCategoryShell,
			Order:       10,
			Icon:        pureui.IconPackage,
			Title:       i18n.S("压缩右键菜单", "Archive Menu & Types"),
			Summary:     i18n.S("添加右键压缩/解压及 13 种格式关联", "Explorer submenu & 13 archive formats"),
			Detail:      i18n.S("写入当前用户注册表（无需管理员）；双击默认打开请在系统「默认应用」确认。", "Writes HKCU registry (no admin); set default double-click app in Windows Default Apps."),
			State:       state,
			StatusText:  statusText,
			SettingsTab: PluginID,
			Actions:     actions,
		},
	}
}
