//go:build windows

package puremonitor

import (
	"fmt"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/puremonitor/collector"
	"pureutils/plugins/puremonitor/fps"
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

// SetupGuideItems exposes PureMonitor's optional ETW permission and PawnIO sensor items.
func (p *Plugin) SetupGuideItems(onChange func()) []purekit.SetupGuideItem {
	p.setSetupGuideOnChange(onChange)

	headless := p.host != nil && p.host.Headless()
	cfg := p.Config()
	sMgr := p.SensorManager()

	p.setupGuideMu.Lock()
	permBusy := p.fpsPermBusy
	permStatus := p.fpsPermStatus
	permErr := p.fpsPermErr
	p.setupGuideMu.Unlock()

	var (
		perm       fps.PermissionStatus
		etwRun     bool
		helperConn bool
	)
	if !headless {
		perm, etwRun, helperConn, _ = p.PermissionStatus()
	}

	fpsState := purekit.SetupStateOptional
	fpsStatus := i18n.S("未授权", "Optional")
	fpsDetail := i18n.S(
		"将当前用户加入 Performance Log Users 组（需 1 次 UAC，注销/重启生效），不影响常规硬件监控。",
		"Adds user to Performance Log Users (1 UAC, sign-out/restart required). General telemetry already works.",
	)
	switch {
	case permBusy:
		fpsState = purekit.SetupStateBusy
		fpsStatus = i18n.S("授权中", "Working")
	case etwRun:
		fpsState = purekit.SetupStateReady
		fpsStatus = i18n.S("已就绪", "Ready")
	case helperConn:
		fpsState = purekit.SetupStateReady
		fpsStatus = i18n.S("已就绪", "Ready")
	case perm.CanStartETW:
		fpsState = purekit.SetupStateReady
		fpsStatus = i18n.S("已就绪", "Ready")
	}
	if permStatus != "" {
		fpsDetail = permStatus
	}

	var fpsActions []purekit.SetupAction
	if !perm.CanStartETW && !etwRun && !helperConn {
		fpsActions = append(fpsActions, purekit.SetupAction{
			ID:       "puremonitor.grant_fps",
			Label:    i18n.S("一键授权", "Grant"),
			Primary:  false,
			Disabled: permBusy,
			Run: func() error {
				if headless {
					return nil
				}
				p.setupGuideMu.Lock()
				if p.fpsPermBusy {
					p.setupGuideMu.Unlock()
					return nil
				}
				p.fpsPermBusy = true
				p.fpsPermErr = ""
				p.fpsPermStatus = i18n.S("正在添加到 Performance Log Users 组…", "Adding to Performance Log Users…")
				p.setupGuideMu.Unlock()
				p.notifySetupGuideChange()
				go func() {
					err := fps.GrantPerfLogUsersPermission()
					p.setupGuideMu.Lock()
					p.fpsPermBusy = false
					if err != nil {
						p.fpsPermErr = err.Error()
						p.fpsPermStatus = ""
					} else {
						p.fpsPermErr = ""
						p.fpsPermStatus = i18n.S("已授权（注销或重启后生效）", "Granted (re-sign in to apply)")
					}
					p.setupGuideMu.Unlock()
					p.notifySetupGuideChange()
				}()
				return nil
			},
		})
	}

	var (
		st         collector.SensorExtStatus
		prog       collector.SensorDownloadProgress
		pawnActive bool
		pawnDenied bool
	)
	if !headless && sMgr != nil {
		st = sMgr.Status()
		prog = sMgr.Progress()
		pawnActive, pawnDenied = p.PawnIOStatus()
	} else if sMgr != nil {
		prog = sMgr.Progress()
	}

	pawnState := purekit.SetupStateOptional
	pawnStatus := i18n.S("未安装", "Optional")
	pawnDetail := i18n.S(
		"内置免驱监控已支持 CPU 占用、内存、网速与 GPU 温度；安装签名 PawnIO 扩展可读取 CPU 温度与硬盘 SMART。",
		"Built-in telemetry already reads CPU %, RAM, network & GPU temp. Signed PawnIO adds CPU temp & SMART.",
	)
	var pawnProgress float64
	var pawnProgressText string
	var pawnActions []purekit.SetupAction

	switch {
	case prog.Active:
		pawnState = purekit.SetupStateBusy
		pawnStatus = i18n.S("处理中", "Working")
		pawnProgressText = prog.Stage
		if prog.Installing {
			pawnProgress = 1.0
		} else if prog.TotalBytes > 0 {
			pawnProgress = clamp01Float(float64(prog.DoneBytes) / float64(prog.TotalBytes))
			pawnProgressText = fmt.Sprintf("%s · %.1f / %.1f MB",
				prog.Stage,
				float64(prog.DoneBytes)/(1024*1024),
				float64(prog.TotalBytes)/(1024*1024),
			)
		}
		if !prog.Installing && sMgr != nil {
			pawnActions = append(pawnActions, purekit.SetupAction{
				ID:    "puremonitor.pawnio_cancel",
				Label: i18n.S("取消", "Cancel"),
				Run: func() error {
					sMgr.CancelDownload()
					return nil
				},
			})
		}
	case st.DriverInstalled && st.ModulesReady:
		if cfg.PawnIOEnabled && !pawnActive && pawnDenied {
			pawnState = purekit.SetupStateNeedsAction
			pawnStatus = i18n.S("需提权", "Elevate")
			pawnActions = append(pawnActions, purekit.SetupAction{
				ID:      "puremonitor.pawnio_helper",
				Label:   i18n.S("提权启动", "Elevate"),
				Primary: true,
				Run: func() error {
					if headless {
						return nil
					}
					go func() {
						_ = p.StartElevatedHelper("both")
						p.notifySetupGuideChange()
					}()
					return nil
				},
			})
		} else {
			pawnState = purekit.SetupStateReady
			pawnStatus = i18n.S("已就绪", "Ready")
			pawnDetail = i18n.F("驱动与 %d 个传感器模块就绪", "Driver & %d modules ready", st.ModuleCount)
		}
	case st.DriverInstalled && !st.ModulesReady:
		pawnState = purekit.SetupStateRecommended
		pawnStatus = i18n.S("缺模块", "Needs Modules")
		if sMgr != nil {
			pawnActions = append(pawnActions, purekit.SetupAction{
				ID:      "puremonitor.pawnio_modules",
				Label:   i18n.S("下载模块", "Get Modules"),
				Primary: true,
				Run: func() error {
					if headless {
						return nil
					}
					sMgr.StartDownload(cfg.SensorDownloadSource, cfg.SensorCustomMirrorURL)
					return nil
				},
			})
		}
	case st.SetupDownloaded && st.ModulesReady:
		pawnState = purekit.SetupStateRecommended
		pawnStatus = i18n.S("待安装", "Ready to Install")
		if sMgr != nil {
			pawnActions = append(pawnActions, purekit.SetupAction{
				ID:      "puremonitor.pawnio_install",
				Label:   i18n.S("安装驱动", "Install"),
				Primary: true,
				Run: func() error {
					if headless {
						return nil
					}
					sMgr.StartSilentInstall()
					return nil
				},
			})
		}
	default:
		if sMgr != nil {
			pawnActions = append(pawnActions, purekit.SetupAction{
				ID:      "puremonitor.pawnio_download",
				Label:   i18n.S("下载安装", "Install"),
				Primary: true,
				Run: func() error {
					if headless {
						return nil
					}
					sMgr.StartDownloadAndInstall(cfg.SensorDownloadSource, cfg.SensorCustomMirrorURL)
					return nil
				},
			})
		}
	}

	var pawnErr string
	if !prog.Active && prog.Err != "" {
		pawnErr = prog.Err
	}

	return []purekit.SetupGuideItem{
		{
			ID:          "puremonitor.fps_perm",
			PluginID:    PluginID,
			ModuleName:  "PureMonitor",
			Category:    purekit.SetupCategorySystem,
			Order:       20,
			Icon:        pureui.IconGamepad,
			Title:       i18n.S("游戏帧率权限", "Game FPS Access"),
			Summary:     i18n.S("免管理员在游戏内显示实时 FPS", "Show in-game FPS overlay without admin"),
			Detail:      fpsDetail,
			State:       fpsState,
			StatusText:  fpsStatus,
			ErrorText:   permErr,
			SettingsTab: PluginID,
			Actions:     fpsActions,
		},
		{
			ID:           "puremonitor.pawnio",
			PluginID:     PluginID,
			ModuleName:   "PureMonitor",
			Category:     purekit.SetupCategoryComponents,
			Order:        20,
			Icon:         pureui.IconThermometer,
			Title:        i18n.S("CPU 温度驱动", "CPU Temp Driver"),
			Summary:      i18n.S("读取 CPU 温度、功耗与硬盘健康", "Read CPU temp, power & disk SMART"),
			Detail:       pawnDetail,
			State:        pawnState,
			StatusText:   pawnStatus,
			Progress:     pawnProgress,
			ProgressText: pawnProgressText,
			ErrorText:    pawnErr,
			SettingsTab:  PluginID,
			Actions:      pawnActions,
		},
	}
}

func clamp01Float(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
