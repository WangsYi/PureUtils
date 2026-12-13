//go:build windows

package purevideo

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

var _ purekit.SetupGuideProvider = (*Plugin)(nil)

func (p *Plugin) setSetupGuideOnChange(fn func()) {
	p.setupGuideMu.Lock()
	p.setupGuideFn = fn
	p.setupGuideMu.Unlock()
}

func (p *Plugin) notifySetupGuideChange() {
	p.setupGuideMu.Lock()
	fn := p.setupGuideFn
	p.setupGuideMu.Unlock()
	if fn != nil {
		fn()
	}
}

// SetupGuideItems exposes PureVideo's libmpv backend and video file-association onboarding items.
func (p *Plugin) SetupGuideItems(onChange func()) []purekit.SetupGuideItem {
	p.setSetupGuideOnChange(onChange)

	headless := p.host == nil || p.host.Headless()
	cfg := p.Config()

	p.mu.RLock()
	mgr := p.mpvMgr
	p.mu.RUnlock()

	var (
		installed bool
		dllPath   string
		dllSize   int64
		prog      DownloadProgress
	)
	if mgr != nil {
		installed, dllPath, dllSize = mgr.Status()
		prog = mgr.Progress()
	}

	mpvState := purekit.SetupStateOptional
	mpvStatus := i18n.S("未安装", "Optional")
	mpvDetail := i18n.S(
		"支持同目录放置或在线下载 libmpv-2.dll，完整硬解与字幕。",
		"Uses bundled or on-demand libmpv-2.dll for hardware decoding & subtitles.",
	)
	var mpvProgress float64
	var mpvProgressText string
	var mpvActions []purekit.SetupAction

	switch {
	case installed:
		mpvState = purekit.SetupStateReady
		mpvStatus = i18n.S("已就绪", "Ready")
		if dllPath != "" {
			if dllSize > 0 {
				mpvDetail = fmt.Sprintf("%.1f MB · %s", float64(dllSize)/(1024*1024), dllPath)
			} else {
				mpvDetail = dllPath
			}
		}
	case prog.Active:
		mpvState = purekit.SetupStateBusy
		mpvStatus = i18n.S("下载中", "Downloading")
		mpvProgressText = prog.Stage
		if prog.TotalBytes > 0 {
			mpvProgress = float64(prog.DoneBytes) / float64(prog.TotalBytes)
			if mpvProgress > 1 {
				mpvProgress = 1
			}
			mpvProgressText = fmt.Sprintf("%s · %.1f / %.1f MB",
				prog.Stage,
				float64(prog.DoneBytes)/(1024*1024),
				float64(prog.TotalBytes)/(1024*1024),
			)
		}
		if mgr != nil {
			mpvActions = append(mpvActions, purekit.SetupAction{
				ID:    "purevideo.mpv_cancel",
				Label: i18n.S("取消", "Cancel"),
				Run: func() error {
					mgr.CancelDownload()
					return nil
				},
			})
		}
	default:
		if mgr != nil {
			mpvActions = append(mpvActions, purekit.SetupAction{
				ID:      "purevideo.mpv_download",
				Label:   i18n.S("下载内核", "Download"),
				Primary: true,
				Run: func() error {
					if headless {
						return nil
					}
					mgr.StartDownload(cfg.DownloadSource, cfg.CustomMirrorURL)
					return nil
				},
			})
		}
	}

	var mpvErr string
	if !prog.Active && prog.Err != "" {
		mpvErr = prog.Err
	}

	var assocRegistered bool
	if !headless {
		assocRegistered = FileAssocRegistered()
	}

	assocState := purekit.SetupStateOptional
	assocStatus := i18n.S("未注册", "Not Set")
	if assocRegistered {
		assocState = purekit.SetupStateReady
		assocStatus = i18n.S("已就绪", "Ready")
	}

	var assocActions []purekit.SetupAction
	if !assocRegistered {
		assocActions = append(assocActions, purekit.SetupAction{
			ID:      "purevideo.register_assoc",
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
	assocActions = append(assocActions, purekit.SetupAction{
		ID:    "purevideo.default_apps",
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

	shotDir := strings.TrimSpace(cfg.ScreenshotFolder)
	shotStatus := i18n.S("同目录", "Beside File")
	if shotDir != "" {
		shotStatus = i18n.S("自定义", "Custom")
	}

	return []purekit.SetupGuideItem{
		{
			ID:          "purevideo.screenshot_folder",
			PluginID:    PluginID,
			ModuleName:  "PureVideo",
			Category:    purekit.SetupCategoryPaths,
			Order:       40,
			Icon:        pureui.IconFilm,
			Title:       i18n.S("视频截图", "Video Snapshots"),
			Summary:     i18n.S("留空则保存到视频同目录", "Blank = save beside video"),
			Detail:      i18n.S("播放视频时保存当前画面帧的默认目录", "Default folder when saving a video frame"),
			State:       purekit.SetupStateReady,
			StatusText:  shotStatus,
			SettingsTab: PluginID,
			PathConfig: &purekit.SetupPathConfig{
				Current:     shotDir,
				Default:     "",
				Placeholder: i18n.S("留空：视频同目录", "Blank: beside video"),
				DialogTitle: i18n.S("选择视频截图默认目录", "Select Video Screenshot Folder"),
				AllowEmpty:  true,
				Apply: func(dir string) error {
					next := p.Config()
					next.ScreenshotFolder = strings.TrimSpace(dir)
					return p.ApplyConfig(next)
				},
			},
		},
		{
			ID:           "purevideo.mpv",
			PluginID:     PluginID,
			ModuleName:   "PureVideo",
			Category:     purekit.SetupCategoryComponents,
			Order:        40,
			Icon:         pureui.IconFilm,
			Title:        i18n.S("视频硬解内核", "Video Decoder"),
			Summary:      i18n.S("硬件解码 MP4 / MKV / HEVC 与字幕", "Hardware decode for MP4, MKV & HEVC"),
			Detail:       mpvDetail,
			State:        mpvState,
			StatusText:   mpvStatus,
			Progress:     mpvProgress,
			ProgressText: mpvProgressText,
			ErrorText:    mpvErr,
			SettingsTab:  PluginID,
			Actions:      mpvActions,
		},
		{
			ID:          "purevideo.assoc",
			PluginID:    PluginID,
			ModuleName:  "PureVideo",
			Category:    purekit.SetupCategoryShell,
			Order:       30,
			Icon:        pureui.IconFilm,
			Title:       i18n.S("视频打开方式", "Video File Types"),
			Summary:     i18n.S("注册 21 种常见视频格式到打开方式", "21 video formats in Windows Open With"),
			Detail:      i18n.S("写入当前用户「打开方式」列表（无需管理员）；如需双击默认播放请在系统「默认应用」确认。", "Registers in HKCU Open With (no admin); confirm in Windows Default Apps for double-click."),
			State:       assocState,
			StatusText:  assocStatus,
			SettingsTab: PluginID,
			Actions:     assocActions,
		},
	}
}
