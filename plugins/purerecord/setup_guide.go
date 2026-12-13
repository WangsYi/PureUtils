//go:build windows

package purerecord

import (
	"context"
	"errors"
	"strings"
	"time"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purerecord/engine"
)

var _ purekit.SetupGuideProvider = (*Plugin)(nil)

func (p *Plugin) notifyEngineDownloadChange() {
	p.engDlMu.Lock()
	cb := p.engDlOnChange
	p.engDlMu.Unlock()
	if cb != nil {
		cb()
	}
	if inv, ok := p.host.(purekit.SettingsInvalidator); ok && p.host != nil && !p.host.Headless() {
		inv.InvalidateSettings()
	}
}

// StartEngineDownload downloads purerecord_engine.dll in the background into the plugin directory.
func (p *Plugin) StartEngineDownload(onChange func()) {
	if onChange != nil {
		p.engDlMu.Lock()
		p.engDlOnChange = onChange
		p.engDlMu.Unlock()
	}
	if p.headless() || p.host == nil {
		return
	}
	p.engDlMu.Lock()
	if p.engDlActive {
		p.engDlMu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	p.engDlActive = true
	p.engDlErr = ""
	p.engDlCancel = cancel
	p.engDlMu.Unlock()
	p.notifyEngineDownloadChange()

	pluginDir := p.host.Paths().PluginDir(PluginID)
	src := p.host.HostConfig().Update.DownloadSource
	go func() {
		mgr := engine.NewEngineManager(pluginDir)
		err := mgr.Download(ctx, src, "")
		cancel()
		p.engDlMu.Lock()
		p.engDlCancel = nil
		p.engDlActive = false
		if err != nil {
			if errors.Is(err, context.Canceled) {
				p.engDlErr = i18n.S("已取消下载", "Download canceled")
			} else {
				p.engDlErr = err.Error()
			}
		} else {
			p.engDlErr = ""
			engine.SetEnginePluginDir(pluginDir)
		}
		p.engDlMu.Unlock()
		p.notifyEngineDownloadChange()
	}()
}

// CancelEngineDownload aborts any active purerecord_engine.dll download.
func (p *Plugin) CancelEngineDownload() {
	p.engDlMu.Lock()
	cancel := p.engDlCancel
	p.engDlCancel = nil
	p.engDlMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetupGuideItems exposes PureRecord's native capture & transcoding engine status.
func (p *Plugin) SetupGuideItems(onChange func()) []purekit.SetupGuideItem {
	p.engDlMu.Lock()
	p.engDlOnChange = onChange
	active := p.engDlActive
	dlErr := p.engDlErr
	p.engDlMu.Unlock()

	headless := p.headless()
	var hasNative bool
	var loadedName string
	if loaded, caps := engine.EngineLoadedFast(); loaded {
		hasNative = true
		loadedName = engine.FormatNativeEngineName(caps)
	} else if engine.HasEngineDLLFile() {
		hasNative = true
	}

	state := purekit.SetupStateOptional
	statusText := i18n.S("未安装", "Optional")
	detail := i18n.S(
		"支持 purerecord_engine.dll（内嵌于标准安装包）或自动复用系统 PATH 中的 ffmpeg.exe。",
		"Bundled purerecord_engine.dll in standard installers, or uses ffmpeg.exe from PATH.",
	)
	var progress float64
	var progressText string
	var actions []purekit.SetupAction

	switch {
	case hasNative:
		state = purekit.SetupStateReady
		statusText = i18n.S("已就绪", "Ready")
		if loadedName != "" {
			detail = loadedName
		}
	case active:
		state = purekit.SetupStateBusy
		statusText = i18n.S("下载中", "Downloading")
		progress = 1.0
		progressText = i18n.S("正在下载 purerecord_engine.dll…", "Downloading purerecord_engine.dll…")
		actions = append(actions, purekit.SetupAction{
			ID:    "purerecord.engine_cancel",
			Label: i18n.S("取消", "Cancel"),
			Run: func() error {
				p.CancelEngineDownload()
				return nil
			},
		})
	default:
		actions = append(actions, purekit.SetupAction{
			ID:      "purerecord.engine_download",
			Label:   i18n.S("下载引擎", "Download"),
			Primary: true,
			Run: func() error {
				if headless {
					return nil
				}
				p.StartEngineDownload(onChange)
				return nil
			},
		})
	}

	cfg := p.Config()
	defRecFolder := config.DefaultRecordFolder()
	curRecFolder := strings.TrimSpace(cfg.SaveFolder)
	if curRecFolder == "" {
		curRecFolder = defRecFolder
	}
	recPathStatus := i18n.S("默认", "Default")
	if curRecFolder != defRecFolder {
		recPathStatus = i18n.S("自定义", "Custom")
	}

	return []purekit.SetupGuideItem{
		{
			ID:          "purerecord.save_folder",
			PluginID:    PluginID,
			ModuleName:  "PureRecord",
			Category:    purekit.SetupCategoryPaths,
			Order:       20,
			Icon:        pureui.IconVideoRec,
			Title:       i18n.S("录屏文件", "Screen Recordings"),
			Summary:     i18n.S("录屏导出的 MP4 / GIF 目录", "Output folder for MP4 & GIF clips"),
			Detail:      i18n.S("录制完成后点击通知可直接播放视频或打开目录", "Click completion toasts to play clips or open folder"),
			State:       purekit.SetupStateReady,
			StatusText:  recPathStatus,
			SettingsTab: PluginID,
			PathConfig: &purekit.SetupPathConfig{
				Current:     curRecFolder,
				Default:     defRecFolder,
				Placeholder: defRecFolder,
				DialogTitle: i18n.S("选择录屏默认输出目录", "Select Default Recording Folder"),
				AllowEmpty:  false,
				Apply: func(dir string) error {
					next := p.Config()
					next.SaveFolder = strings.TrimSpace(dir)
					return p.ApplyConfig(next)
				},
			},
		},
		{
			ID:           "purerecord.engine",
			PluginID:     PluginID,
			ModuleName:   "PureRecord",
			Category:     purekit.SetupCategoryComponents,
			Order:        30,
			Icon:         pureui.IconVideoRec,
			Title:        i18n.S("高清录屏引擎", "Recorder Engine"),
			Summary:      i18n.S("支持窗口抗遮挡、系统内录与微信压缩", "WGC capture, system audio & WeChat export"),
			Detail:       detail,
			State:        state,
			StatusText:   statusText,
			Progress:     progress,
			ProgressText: progressText,
			ErrorText:    dlErr,
			SettingsTab:  PluginID,
			Actions:      actions,
		},
	}
}
