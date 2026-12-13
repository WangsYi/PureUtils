//go:build windows

package purefind

import (
	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purefind/usn"
)

var _ purekit.SetupGuideProvider = (*Plugin)(nil)

// SetupGuideItems exposes PureFind's optional NTFS USN service onboarding entry.
func (p *Plugin) SetupGuideItems(onChange func()) []purekit.SetupGuideItem {
	st := p.Stats()
	headless := p.headless()

	var svcInstalled, svcRunning bool
	if !headless {
		svcInstalled, svcRunning, _, _ = usn.ServiceStatus()
	}

	p.usnOpMu.Lock()
	busy := p.usnOpBusy
	opStatus := p.usnOpStatus
	opErr := p.usnOpErr
	p.usnOpMu.Unlock()

	memMB := float64(st.ApproxMemBytes) / (1024.0 * 1024.0)
	detail := i18n.S(
		"安装约 2 MB 系统服务（仅一次 UAC），不安装也可用并会自动扫描常用目录。",
		"Optional ~2 MB service (1 UAC prompt); user folders still scan automatically without it.",
	)
	if svcRunning || st.TotalFiles > 0 {
		detail = i18n.F(
			"已索引 %d 个文件 · %d 个目录（约 %.1f MB 内存）",
			"Indexed %d files · %d folders (~%.1f MB RAM)",
			st.TotalFiles, st.TotalDirs, memMB,
		)
	}
	if opStatus != "" {
		detail = opStatus
	}

	state := purekit.SetupStateRecommended
	statusText := i18n.S("未安装", "Not Installed")
	switch {
	case busy:
		state = purekit.SetupStateBusy
		statusText = i18n.S("安装中", "Working")
	case svcRunning:
		state = purekit.SetupStateReady
		statusText = i18n.S("运行中", "Running")
	case svcInstalled:
		state = purekit.SetupStateNeedsAction
		statusText = i18n.S("已停止", "Stopped")
	}

	var actions []purekit.SetupAction
	if !svcRunning {
		btnLabel := i18n.S("安装服务", "Install")
		if svcInstalled {
			btnLabel = i18n.S("启动服务", "Start")
		}
		actions = append(actions, purekit.SetupAction{
			ID:       "purefind.install_usn",
			Label:    btnLabel,
			Primary:  true,
			Disabled: busy,
			Run: func() error {
				if headless {
					return nil
				}
				p.usnOpMu.Lock()
				if p.usnOpBusy {
					p.usnOpMu.Unlock()
					return nil
				}
				p.usnOpBusy = true
				p.usnOpErr = ""
				p.usnOpStatus = i18n.S("正在启动 PureUtilsUSN 服务…", "Starting PureUtilsUSN service…")
				p.usnOpMu.Unlock()
				if onChange != nil {
					onChange()
				}
				go func() {
					err := p.InstallUSNService()
					p.usnOpMu.Lock()
					p.usnOpBusy = false
					if err != nil {
						p.usnOpErr = err.Error()
						p.usnOpStatus = ""
					} else {
						p.usnOpErr = ""
						p.usnOpStatus = i18n.S("服务已启动，全盘索引已就绪", "Service active")
					}
					p.usnOpMu.Unlock()
					if onChange != nil {
						onChange()
					}
				}()
				return nil
			},
		})
	}

	return []purekit.SetupGuideItem{
		{
			ID:          "purefind.usn",
			PluginID:    PluginID,
			ModuleName:  "PureFind",
			Category:    purekit.SetupCategorySystem,
			Order:       10,
			Icon:        pureui.IconSearch,
			Title:       i18n.S("全盘秒搜服务", "Full-Disk Search"),
			Summary:     i18n.S("安装轻量服务，实现全盘文件秒搜", "Instant NTFS search across all fixed drives"),
			Detail:      detail,
			State:       state,
			StatusText:  statusText,
			ErrorText:   opErr,
			SettingsTab: PluginID,
			Actions:     actions,
		},
	}
}
