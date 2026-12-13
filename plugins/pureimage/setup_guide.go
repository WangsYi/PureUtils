//go:build windows

package pureimage

import (
	"strings"

	"github.com/egoist/mygo"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

var _ purekit.SetupGuideProvider = (*Plugin)(nil)

// SetupGuideItems exposes PureImage's Explorer file associations onboarding item.
func (p *Plugin) SetupGuideItems(_ func()) []purekit.SetupGuideItem {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	headless := h == nil || h.Headless()

	var assocReg bool
	if !headless {
		assocReg = FileAssocRegistered()
	}

	state := purekit.SetupStateOptional
	statusText := i18n.S("未注册", "Not Set")
	if assocReg {
		state = purekit.SetupStateReady
		statusText = i18n.S("已就绪", "Ready")
	}

	detail := i18n.S("内置 Go 基础解码；同目录放置 pureimage_codecs.dll 可开启原生加速。", "Built-in Go decoder; place pureimage_codecs.dll alongside exe for native SIMD.")
	if CodecsLoadedFast() || HasCodecsDLLFile() {
		detail = i18n.S("原生 SIMD 解码加速已就绪 (pureimage_codecs.dll)", "Native SIMD codecs active (pureimage_codecs.dll)")
	} else if HasTurboDLLFile() {
		detail = i18n.S("turbojpeg.dll 高速解码已就绪", "turbojpeg.dll active")
	}

	var actions []purekit.SetupAction
	if !assocReg {
		actions = append(actions, purekit.SetupAction{
			ID:      "pureimage.register_assoc",
			Label:   i18n.S("一键注册", "Register"),
			Primary: true,
			Run: func() error {
				if headless {
					return nil
				}
				return RegisterFileAssoc()
			},
		})
	}
	actions = append(actions, purekit.SetupAction{
		ID:    "pureimage.default_apps",
		Label: i18n.S("默认应用", "Default Apps"),
		Run: func() error {
			if headless {
				return nil
			}
			if !FileAssocRegistered() {
				_ = RegisterFileAssoc()
			}
			return mygo.Shell.OpenExternal(DefaultAppsURI)
		},
	})

	saveDir := strings.TrimSpace(p.Config().SaveFolder)
	saveStatus := i18n.S("同目录", "Beside File")
	if saveDir != "" {
		saveStatus = i18n.S("自定义", "Custom")
	}

	return []purekit.SetupGuideItem{
		{
			ID:          "pureimage.save_folder",
			PluginID:    PluginID,
			ModuleName:  "PureImage",
			Category:    purekit.SetupCategoryPaths,
			Order:       50,
			Icon:        pureui.IconImage,
			Title:       i18n.S("图片另存为", "Image Save As"),
			Summary:     i18n.S("留空则保存到原图同目录", "Blank = save beside source image"),
			Detail:      i18n.S("旋转或编辑图片后另存为时的默认目录", "Default destination folder when using Save As"),
			State:       purekit.SetupStateReady,
			StatusText:  saveStatus,
			SettingsTab: PluginID,
			PathConfig: &purekit.SetupPathConfig{
				Current:     saveDir,
				Default:     "",
				Placeholder: i18n.S("留空：原图同目录", "Blank: beside image"),
				DialogTitle: i18n.S("选择图片另存为默认目录", "Select Default Save-As Folder"),
				AllowEmpty:  true,
				Apply: func(dir string) error {
					next := p.Config()
					next.SaveFolder = strings.TrimSpace(dir)
					return p.ApplyConfig(next)
				},
			},
		},
		{
			ID:          "pureimage.assoc",
			PluginID:    PluginID,
			ModuleName:  "PureImage",
			Category:    purekit.SetupCategoryShell,
			Order:       20,
			Icon:        pureui.IconImage,
			Title:       i18n.S("图片打开方式", "Image File Types"),
			Summary:     i18n.S("注册 40 种图片与 RAW 格式及空格预览", "40 image/RAW formats & Spacebar preview"),
			Detail:      detail,
			State:       state,
			StatusText:  statusText,
			SettingsTab: PluginID,
			Actions:     actions,
		},
	}
}
