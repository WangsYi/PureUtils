//go:build windows

package puretune

import (
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/puretune/engine"
)

const settingsStatusCacheTTL = 2 * time.Second

type settingsTabView struct {
	plugin *Plugin
	host   purekit.Host

	saved config.PureTuneConfig
	draft config.PureTuneConfig

	applied  int
	total    int
	backups  int
	lastScan time.Time
	status   string
}

func newSettingsTabView(p *Plugin, host purekit.Host) *settingsTabView {
	v := &settingsTabView{
		plugin: p,
		host:   host,
	}
	v.syncFrom(p.Config())
	v.refreshStatus()
	return v
}

func (v *settingsTabView) refreshStatus() {
	mgr := v.plugin.Manager()
	if mgr == nil {
		return
	}
	statuses := mgr.ScanCategory(engine.CategoryEdge)
	applied := 0
	for _, st := range statuses {
		if st.State == engine.StateApplied {
			applied++
		}
	}
	v.applied = applied
	v.total = len(statuses)
	v.backups = mgr.SnapshotCount()
	v.lastScan = time.Now()
}

func (v *settingsTabView) presetLabels() (labels []string, recLbl, deepLbl string) {
	recLbl = i18n.S("轻度精简（推荐）", "Recommended")
	deepLbl = i18n.S("深度精简", "Deep Clean")
	return []string{recLbl, deepLbl}, recLbl, deepLbl
}

func (v *settingsTabView) labelForPreset(preset string) string {
	_, recLbl, deepLbl := v.presetLabels()
	if preset == "deep" {
		return deepLbl
	}
	return recLbl
}

func (v *settingsTabView) syncFrom(cfg config.PureTuneConfig) {
	cfg.Normalize()
	v.saved = cfg.Clone()
	v.draft = cfg.Clone()
}

func (v *settingsTabView) Dirty() bool {
	cand := v.draft.Clone()
	cand.Normalize()
	ref := v.saved.Clone()
	ref.Normalize()
	return !cand.Equal(ref)
}

func (v *settingsTabView) Validate() error {
	return nil
}

func (v *settingsTabView) Save() error {
	next := v.draft.Clone()
	next.Normalize()
	if err := v.plugin.ApplyConfig(next); err != nil {
		return err
	}
	v.syncFrom(next)
	return nil
}

func (v *settingsTabView) ResetDefaults() {
	v.draft = config.DefaultPureTuneConfig()
	v.saved = v.plugin.Config()
}

func (v *settingsTabView) Render(c *ui.Context, pal pureui.Palette) {
	if v.lastScan.IsZero() || time.Since(v.lastScan) > settingsStatusCacheTTL {
		v.refreshStatus()
	}

	pureui.SettingCardTip(
		c,
		i18n.S("PureTune 系统与浏览器优化", "PureTune Optimizer"),
		i18n.S("采用微软官方组策略与初始快照备份机制：普通浏览免管理员，仅在应用或还原系统级策略时按需弹出一次 UAC 授权，不会重启 PureUtils 主程序。", "Uses official Group Policies and exact baseline snapshots. Browsing is non-elevated; applies prompt UAC on demand without restarting PureUtils."),
		pal,
		func() {
			pureui.SettingRow(
				c,
				i18n.S("Microsoft Edge 清理状态", "Microsoft Edge Policy Status"),
				i18n.F("已应用 %d / %d 项 · 已记录 %d 项基线快照", "%d / %d applied · %d baseline backups", v.applied, v.total, v.backups),
				pal,
				func() {
					if v.applied > 0 {
						pureui.PillBadge(c, i18n.F("已优化 %d 项", "%d Optimized", v.applied), pal.Success, pal.SuccessSoft)
					} else {
						pureui.PillBadge(c, i18n.S("默认未修改", "Default"), pal.TextMuted, pal.ControlBg)
					}
				},
			)

			ui.Row(c).Gap(8).Wrap().Children(func() {
				ui.PrimaryButton(c, i18n.S("打开 PureTune 优化面板", "Open PureTune Optimizer")).OnClick(func() {
					v.plugin.OpenWindow()
				})
				ui.Button(c, i18n.S("复制 edge://policy", "Copy edge://policy")).OnClick(func() {
					if err := v.plugin.CopyEdgePolicyURL(); err != nil {
						v.status = i18n.F("复制失败: %v", "Copy failed: %v", err)
					} else {
						v.status = i18n.S("已复制 edge://policy", "Copied edge://policy")
						c.Toast(v.status)
					}
				})
			})
			if v.status != "" {
				ui.Text(c, v.status).FontSize(11).TextColor(pal.TextSecondary)
			}
		},
	)

	opts, _, deepLbl := v.presetLabels()
	presetLabel := v.labelForPreset(v.draft.DefaultPreset)
	pureui.SettingCard(c, i18n.S("偏好设置", "Preferences"), i18n.S("配置打开面板时默认选中的方案与反馈提示", "Configure initial preset selection and notifications"), pal, func() {
		pureui.SettingRowTip(
			c,
			i18n.S("初始推荐方案", "Initial Preset Profile"),
			i18n.S("当 Edge 尚未应用任何优化时，打开 PureTune 面板默认勾选的预设档位", "Default preset pre-selected when opening PureTune with no Edge policies active yet"),
			pal,
			func() {
				sel := ui.Select(c, &presetLabel, opts).Width(200).Label(i18n.S("选择：初始推荐方案", "Select: Initial Preset"))
				if sel.Changed() {
					if presetLabel == deepLbl {
						v.draft.DefaultPreset = "deep"
					} else {
						v.draft.DefaultPreset = "recommended"
					}
				}
			},
		)

		ui.Divider(c)

		pureui.SettingRow(
			c,
			i18n.S("应用或还原后发送应用内提示通知", "Notify on Policy Apply or Restore"),
			i18n.S("完成写入或还原策略后弹出应用内 Mica 提示通知", "Show an in-app Mica notification after policies are updated"),
			pal,
			func() {
				ui.Switch(c, &v.draft.ShowApplyNotification).Label(i18n.S("开关：应用内通知", "Toggle: Apply Notification"))
			},
		)
	})
}
