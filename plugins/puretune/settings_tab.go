//go:build windows

package puretune

import (
	"errors"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/puretune/engine"
)

type settingsTabView struct {
	mu     sync.Mutex
	plugin *Plugin
	host   purekit.Host
	mgr    *engine.Manager

	// saved/draft track ShowApplyNotification for Settings' Dirty/Save/ResetDefaults lifecycle;
	// registry policy optimizations apply immediately via UAC and are never tied to Save.
	saved config.PureTuneConfig
	draft config.PureTuneConfig

	activeCat         string
	selectedPreset    engine.PresetID
	statuses          []engine.TweakStatus
	statusByID        map[string]engine.TweakStatus
	tweakDraft        map[string]bool
	backupCount       int
	elevated          bool
	busy              bool
	confirmRestoreAll bool
	showRestartHint   bool
	statusMsg         string
	statusLevel       int // 0=neutral, 1=success, 2=error
}

func newSettingsTabView(p *Plugin, host purekit.Host) *settingsTabView {
	v := &settingsTabView{
		plugin:     p,
		host:       host,
		mgr:        p.Manager(),
		activeCat:  engine.CategoryEdge,
		statusByID: make(map[string]engine.TweakStatus),
		tweakDraft: make(map[string]bool),
	}
	v.syncFrom(p.Config())
	v.refreshState()
	if v.appliedCount() == 0 {
		v.applyPresetToDraft(engine.PresetRecommended)
	}
	return v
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

func (v *settingsTabView) headless() bool {
	return v.plugin == nil || v.host == nil || v.host.Headless()
}

func (v *settingsTabView) invalidate() {
	if inv, ok := v.host.(purekit.SettingsInvalidator); ok {
		inv.InvalidateSettings()
	}
}

func (v *settingsTabView) refreshState() {
	if v.mgr == nil {
		return
	}
	statuses := v.mgr.ScanCategory(v.activeCat)
	byID := make(map[string]engine.TweakStatus, len(statuses))
	draft := make(map[string]bool, len(statuses))
	for _, st := range statuses {
		byID[st.Spec.ID] = st
		draft[st.Spec.ID] = st.State == engine.StateApplied
	}
	v.statuses = statuses
	v.statusByID = byID
	v.tweakDraft = draft
	v.backupCount = v.mgr.SnapshotCount()
	v.elevated = v.mgr.HasElevatedPermissions()
	v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.tweakDraft)
}

func (v *settingsTabView) applyPresetToDraft(presetID engine.PresetID) {
	if v.mgr == nil {
		return
	}
	v.tweakDraft = v.mgr.PresetDesiredMap(v.activeCat, presetID)
	v.selectedPreset = presetID
}

func (v *settingsTabView) syncDraftToLive() {
	for _, st := range v.statuses {
		v.tweakDraft[st.Spec.ID] = st.State == engine.StateApplied
	}
	if v.mgr != nil {
		v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.tweakDraft)
	}
}

func (v *settingsTabView) appliedCount() int {
	cnt := 0
	for _, st := range v.statuses {
		if st.State == engine.StateApplied {
			cnt++
		}
	}
	return cnt
}

func (v *settingsTabView) draftSelectedCount() int {
	cnt := 0
	for _, st := range v.statuses {
		if v.tweakDraft[st.Spec.ID] {
			cnt++
		}
	}
	return cnt
}

func (v *settingsTabView) pendingDiffCount() int {
	diffs := 0
	for _, st := range v.statuses {
		live := st.State == engine.StateApplied
		if v.tweakDraft[st.Spec.ID] != live {
			diffs++
		}
	}
	return diffs
}

func (v *settingsTabView) setGroupSelection(groupID string, enabled bool) {
	if v.mgr == nil || v.busy {
		return
	}
	for _, tw := range v.mgr.Catalog().TweaksByGroup(v.activeCat, groupID) {
		v.tweakDraft[tw.ID] = enabled
	}
	v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.tweakDraft)
	v.invalidate()
}

func (v *settingsTabView) applyDraft(c *ui.Context) {
	if v.mgr == nil || v.busy {
		return
	}
	desiredCopy := make(map[string]bool, len(v.tweakDraft))
	for k, val := range v.tweakDraft {
		desiredCopy[k] = val
	}
	v.runEngineTask(c, true, func() (engine.ApplyReport, error) {
		return v.mgr.ApplySelection(v.activeCat, desiredCopy)
	})
}

func (v *settingsTabView) restoreAll(c *ui.Context) {
	if v.mgr == nil || v.busy {
		return
	}
	v.runEngineTask(c, false, func() (engine.ApplyReport, error) {
		return v.mgr.RestoreAll(v.activeCat)
	})
}

func (v *settingsTabView) restoreSingle(tweakID string, c *ui.Context) {
	if v.mgr == nil || v.busy {
		return
	}
	v.runEngineTask(c, false, func() (engine.ApplyReport, error) {
		return v.mgr.RestoreTweak(tweakID)
	})
}

func (v *settingsTabView) runEngineTask(c *ui.Context, isApply bool, op func() (engine.ApplyReport, error)) {
	v.busy = true
	if isApply {
		v.statusMsg = i18n.S("正在应用策略…", "Applying policies…")
	} else {
		v.statusMsg = i18n.S("正在还原策略…", "Restoring policies…")
	}
	v.statusLevel = 0
	v.invalidate()

	headless := v.headless()
	finish := func(rep engine.ApplyReport, err error) {
		v.mu.Lock()
		v.busy = false

		if errors.Is(err, platform.ErrElevationCanceled) {
			v.statusMsg = i18n.S("已取消授权", "Authorization canceled")
			v.statusLevel = 0
			v.mu.Unlock()
			v.invalidate()
			return
		}

		statuses := v.mgr.ScanCategory(v.activeCat)
		byID := make(map[string]engine.TweakStatus, len(statuses))
		for _, st := range statuses {
			byID[st.Spec.ID] = st
		}
		v.statuses = statuses
		v.statusByID = byID
		v.backupCount = v.mgr.SnapshotCount()
		v.elevated = v.mgr.HasElevatedPermissions()

		if rep.NoChanges {
			v.syncDraftToLive()
			v.statusMsg = i18n.S("当前状态已一致", "Already up to date")
			v.statusLevel = 0
			msg := v.statusMsg
			v.mu.Unlock()
			if c != nil && headless {
				c.Toast(msg)
			}
			v.invalidate()
			return
		}

		var notifyMsg string
		if err == nil {
			v.syncDraftToLive()
			v.statusLevel = 1
			switch {
			case rep.AppliedCount > 0 && rep.RestoredCount > 0:
				v.statusMsg = i18n.F("已应用 %d 项、还原 %d 项，请重启 Edge", "Applied %d, restored %d — restart Edge", rep.AppliedCount, rep.RestoredCount)
			case rep.AppliedCount > 0:
				v.statusMsg = i18n.F("已应用 %d 项，请重启 Edge", "Applied %d — restart Edge", rep.AppliedCount)
			case len(rep.CleanupRemoved) > 0:
				v.statusMsg = i18n.F("已还原 %d 项并清理空策略键", "Restored %d and cleaned empty key", rep.RestoredCount)
			default:
				v.statusMsg = i18n.F("已还原 %d 项，请重启 Edge", "Restored %d — restart Edge", rep.RestoredCount)
			}
			if rep.NeedsEdgeRestart {
				v.showRestartHint = true
			}
			notifyMsg = v.statusMsg
		} else {
			v.statusLevel = 2
			if rep.AppliedCount > 0 || rep.RestoredCount > 0 {
				v.showRestartHint = true
			}
			v.statusMsg = i18n.F("部分失败（成功 %d，失败 %d）: %v", "Partial error (ok=%d, fail=%d): %v", rep.AppliedCount+rep.RestoredCount, rep.FailedCount, err)
		}
		v.mu.Unlock()

		if notifyMsg != "" && !headless {
			v.notifyResult(notifyMsg)
		}
		v.invalidate()
	}

	if headless {
		rep, err := op()
		finish(rep, err)
		return
	}

	go func() {
		rep, err := op()
		mygo.RunOnMain(func() {
			finish(rep, err)
		})
	}()
}

func (v *settingsTabView) notifyResult(msg string) {
	if v.plugin == nil || v.host == nil {
		return
	}
	if !v.plugin.Config().ShowApplyNotification {
		return
	}
	purekit.NotifyRich(v.host, purekit.Notification{
		Title:       i18n.S("PureTune 策略已更新", "PureTune Policies Updated"),
		Body:        msg,
		Kind:        purekit.NotifySuccess,
		Icon:        pureui.IconSliders,
		SettingsTab: PluginID,
	})
}

func (v *settingsTabView) copyPolicyURL(c *ui.Context) {
	if v.plugin != nil {
		if err := v.plugin.CopyEdgePolicyURL(); err != nil {
			v.statusMsg = i18n.F("复制失败: %v", "Copy failed: %v", err)
			v.statusLevel = 2
			v.invalidate()
			return
		}
	}
	msg := i18n.S("已复制 edge://policy", "Copied edge://policy")
	v.statusMsg = msg
	v.statusLevel = 1
	if c != nil {
		c.Toast(msg)
	}
	v.invalidate()
}

func (v *settingsTabView) Render(c *ui.Context, pal pureui.Palette) {
	if v.mgr == nil {
		return
	}

	if switchIdx := ui.AlertDialog(c, &v.confirmRestoreAll,
		i18n.S("还原全部 Edge 优化？", "Restore all Edge optimizations?"),
		i18n.S("将精准还原 PureTune 写入的策略并清理空策略键。", "Cleanly restores baseline values and removes policies written by PureTune."),
		i18n.S("取消", "Cancel"),
		i18n.S("确认还原", "Restore"),
	); switchIdx == 1 {
		v.restoreAll(c)
	}

	cats := v.mgr.Catalog().Categories()
	if len(cats) > 1 {
		ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
			for _, cat := range cats {
				selected := cat.ID == v.activeCat
				catID := cat.ID
				b := ui.ButtonBase(c.Key("cat-"+catID)).Padding(5, 11).Radius(8).
					Label(cat.Title()).Transition(pureui.HoverTransition)
				if selected {
					b.Background(pal.AccentSoft).Border(1, pal.Accent)
				} else if b.Hovered() {
					b.Background(pal.CardHover).Border(1, pal.BorderStrong)
				} else {
					b.Background(pal.ControlBg).Border(1, pal.Border)
				}
				b.Children(func() {
					fg := pal.TextSecondary
					if selected {
						fg = pal.Accent
					}
					ui.Text(c, cat.Title()).FontSize(11.5).FontWeight(600).SingleLine().TextColor(fg)
				})
				if b.Clicked() {
					v.activeCat = catID
					v.refreshState()
					v.invalidate()
				}
			}
		})
	}

	cat, _ := v.mgr.Catalog().Category(v.activeCat)
	presets := v.mgr.Catalog().Presets(v.activeCat)
	groups := v.mgr.Catalog().Groups(v.activeCat)
	pending := v.pendingDiffCount()
	totalCount := len(v.statuses)
	appCount := v.appliedCount()

	// Top optimizer card (concise header + presets + action buttons; details in tooltips).
	topCard := ui.Column(c).FillWidth().Padding(12, 14).Gap(10).Radius(10).Background(pal.CardBg).
		Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular)
	if !pal.Dark {
		topCard.Shadow(0, 1, 3, 0, ui.RGBA(15, 23, 42, 0.04))
	}
	topCard.Children(func() {
		// Header row: Category title + InfoTip on left, status pills on right.
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
				if cat.Title != nil {
					ui.Text(c, cat.Title()).FontSize(13.5).FontWeight(600).SingleLine().TextColor(pal.Text).Shrink(1).MinWidth(0)
				}
				pureui.InfoTip(c, categoryInfoTip(cat), pal)
			})

			ui.Row(c).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
				appFG, appBG := pal.TextMuted, pal.ControlBg
				if appCount > 0 {
					appFG, appBG = pal.Success, pal.SuccessSoft
				}
				pureui.PillBadge(c, i18n.F("已优化 %d/%d", "%d/%d Applied", appCount, totalCount), appFG, appBG)

				if v.backupCount > 0 {
					pureui.PillBadge(c, i18n.F("快照 %d", "%d Saved", v.backupCount), pal.TextSecondary, pal.ControlBg).
						Tooltip(i18n.S("已记录修改前基线快照，可随时按项或全部精准还原", "Original registry baselines saved for per-item or full rollback"))
				}

				if v.elevated {
					pureui.PillBadge(c, i18n.S("管理员", "Admin"), pal.Success, pal.SuccessSoft).
						Tooltip(i18n.S("当前进程已具备管理员权限，可直接写入系统策略", "Process already runs as administrator"))
				} else {
					pureui.PillBadge(c, i18n.S("按需 UAC", "UAC"), pal.Accent, pal.AccentSoft).
						Tooltip(i18n.S("日常浏览免管理员；仅应用或还原时按需请求一次 UAC，不重启主程序", "Non-elevated browsing; prompts UAC once only on apply or restore without restarting PureUtils"))
				}
			})
		})

		// Preset profile buttons (equal width row; full explanation in hover Tooltip).
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			for _, ps := range presets {
				selected := v.selectedPreset == ps.ID
				countInPreset := len(v.mgr.Catalog().Tweaks(v.activeCat))
				if ps.ID != engine.PresetDeep {
					m := v.mgr.PresetDesiredMap(v.activeCat, ps.ID)
					n := 0
					for _, on := range m {
						if on {
							n++
						}
					}
					countInPreset = n
				}
				tip := ""
				if ps.Summary != nil {
					tip = ps.Summary()
				}
				v.renderPresetButton(
					c.Key("preset-"+string(ps.ID)), pal,
					ps.Title(), i18n.F("%d 项", "%d tweaks", countInPreset), tip, selected,
					func() {
						v.applyPresetToDraft(ps.ID)
						v.invalidate()
					},
				)
			}

			customSelected := v.selectedPreset == engine.PresetCustom
			v.renderPresetButton(
				c.Key("preset-custom"), pal,
				i18n.S("自定义", "Custom"), i18n.F("已选 %d 项", "%d picked", v.draftSelectedCount()),
				i18n.S("在下方列表中逐条开关所需优化项后点击“应用优化”", "Toggle individual policies below, then click Apply"),
				customSelected,
				func() {
					v.selectedPreset = engine.PresetCustom
					v.invalidate()
				},
			)
		})

		// Action row.
		ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			applyBtn := ui.PrimaryButton(c, i18n.S("应用优化", "Apply")).Shrink(0)
			if v.busy {
				applyBtn.Disabled(true)
			}
			if applyBtn.Clicked() {
				v.applyDraft(c)
			}

			if pending > 0 {
				pureui.PillBadge(c, i18n.F("待应用 %d 项", "%d pending", pending), pal.Accent, pal.AccentSoft)
			}

			restBtn := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(7).Gap(5).AlignItems(ui.Center).Shrink(0).
				Label(i18n.S("全部还原", "Restore All")).
				Background(pal.ControlBg).Border(1, pal.Border).Transition(pureui.HoverTransition)
			restDisabled := v.busy || (appCount == 0 && v.backupCount == 0)
			if restDisabled {
				restBtn.Disabled(true)
			}
			restFg := pal.Text
			if restDisabled {
				restFg = pal.TextMuted
			}
			restBtn.Children(func() {
				ui.Icon(c, pureui.IconRotateCcw).Size(13, 13).TextColor(restFg)
				ui.Text(c, i18n.S("全部还原", "Restore All")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(restFg)
			})
			if restBtn.Clicked() {
				v.confirmRestoreAll = true
			}

			refBtn := pureui.IconButton(c, pureui.IconRefreshCw,
				i18n.S("刷新", "Refresh"),
				i18n.S("刷新当前注册表策略状态", "Refresh live registry policy status"),
				false, false, pal).Shrink(0)
			if v.busy {
				refBtn.Disabled(true)
			}
			if refBtn.Clicked() {
				v.refreshState()
				v.statusMsg = i18n.S("已刷新策略状态", "Policy status refreshed")
				v.statusLevel = 0
				v.invalidate()
			}

			polBtn := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(7).Gap(5).AlignItems(ui.Center).Shrink(0).
				Label("edge://policy").
				Tooltip(i18n.S("复制 edge://policy 到剪贴板，在 Edge 地址栏粘贴查看生效策略", "Copy edge://policy and paste in Edge address bar to inspect")).
				Background(pal.ControlBg).Border(1, pal.Border).Transition(pureui.HoverTransition)
			polBtn.Children(func() {
				ui.Icon(c, pureui.IconCopy).Size(12, 12).TextColor(pal.TextSecondary)
				ui.Text(c, "edge://policy").FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
			})
			polBtn.OnClick(func() {
				v.copyPolicyURL(c)
			})
		})

		if v.statusMsg != "" {
			fg := pal.TextSecondary
			if v.statusLevel == 1 {
				fg = pal.Success
			} else if v.statusLevel == 2 {
				fg = pal.Danger
			}
			ui.Text(c, v.statusMsg).FontSize(11.5).SingleLine().TextColor(fg)
		}
	})

	// Compact Edge restart prompt banner (shown only after changes needing restart).
	if v.showRestartHint {
		ui.Row(c.Key("restart-hint")).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
			Radius(10).Background(pal.AccentSoft).Border(1, pal.AccentBorder).Children(func() {
			ui.Icon(c, pureui.IconInfo).Size(15, 15).TextColor(pal.Accent).Shrink(0)
			ui.Text(c, i18n.S("已更新，请重启 Edge 生效", "Updated — restart Edge to apply")).
				FontSize(12).SingleLine().TextColor(pal.Text).Grow(1).MinWidth(0).Shrink(1)
			pureui.IconButton(c, pureui.IconCopy, i18n.S("复制地址", "Copy URL"), i18n.S("复制 edge://policy", "Copy edge://policy"), false, false, pal).
				Shrink(0).OnClick(func() {
				v.copyPolicyURL(c)
			})
			pureui.IconButton(c, pureui.IconClose, i18n.S("知道了", "Dismiss"), i18n.S("关闭提示", "Dismiss"), false, false, pal).
				Shrink(0).OnClick(func() {
				v.showRestartHint = false
				v.invalidate()
			})
		})
	}

	// Grouped policy cards (strictly single-line rows; policy keys & descriptions in InfoTip).
	for _, grp := range groups {
		tweaks := v.mgr.Catalog().TweaksByGroup(v.activeCat, grp.ID)
		if len(tweaks) == 0 {
			continue
		}
		grpID := grp.ID
		grpDraftOn := 0
		for _, t := range tweaks {
			if v.tweakDraft[t.ID] {
				grpDraftOn++
			}
		}
		ui.Column(c.Key("grp-"+grpID)).FillWidth().Gap(5).Children(func() {
			ui.Row(c).FillWidth().Padding(0, 2).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, grp.Title()).FontSize(13).FontWeight(600).SingleLine().TextColor(pal.Text).Grow(1).MinWidth(0)
				pureui.PillBadge(c, i18n.F("%d / %d", "%d / %d", grpDraftOn, len(tweaks)), pal.TextSecondary, pal.ControlBg)
				pureui.IconButton(c.Key("grp-all-"+grpID), pureui.IconCheck,
					i18n.S("全选", "All"), i18n.S("全选本组", "Select all in group"),
					false, false, pal).Size(24, 24).Radius(6).Shrink(0).OnClick(func() {
					v.setGroupSelection(grpID, true)
				})
				pureui.IconButton(c.Key("grp-none-"+grpID), pureui.IconXCircle,
					i18n.S("清空", "None"), i18n.S("清空本组", "Clear group selection"),
					false, false, pal).Size(24, 24).Radius(6).Shrink(0).OnClick(func() {
					v.setGroupSelection(grpID, false)
				})
			})

			card := ui.Column(c).FillWidth().Padding(10, 14).Gap(6).Radius(10).Background(pal.CardBg).
				Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular)
			if !pal.Dark {
				card.Shadow(0, 1, 3, 0, ui.RGBA(15, 23, 42, 0.04))
			}
			card.Children(func() {
				for idx, tw := range tweaks {
					if idx > 0 {
						ui.Divider(c)
					}
					v.renderTweakRow(c.Key("tw-"+tw.ID), pal, tw)
				}
			})
		})
	}

	// Bottom notifications preference card.
	pureui.SettingCard(c, i18n.S("通知", "Notifications"), "", pal, func() {
		pureui.SettingRowTip(
			c,
			i18n.S("策略更新后显示应用内通知", "Notify When Policies Change"),
			i18n.S("应用或还原系统策略后弹出应用内 Mica 通知提醒", "Show an in-app Mica notification after policies are applied or restored"),
			pal,
			func() {
				ui.Switch(c, &v.draft.ShowApplyNotification).Label(i18n.S("开关：应用内通知", "Toggle: Apply Notification"))
			},
		)
	})
}

func (v *settingsTabView) renderPresetButton(c *ui.Context, pal pureui.Palette, title, sub, tooltip string, selected bool, onClick func()) {
	b := ui.ButtonBase(c).Grow(1).MinWidth(0).Padding(8, 9).Radius(8).
		Label(title).Transition(pureui.HoverTransition)
	if tooltip != "" {
		b.Tooltip(tooltip)
	}
	bg := pal.ControlBg
	border := pal.Border
	if selected {
		bg = pal.AccentSoft
		border = pal.Accent
	} else if b.Hovered() {
		bg = pal.CardHover
		border = pal.BorderStrong
	}
	b.Background(bg).Border(1, border)
	b.Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			fg := pal.Text
			if selected {
				fg = pal.Accent
			}
			ui.Text(c, title).FontSize(11.5).FontWeight(600).SingleLine().TextColor(fg)
			ui.Text(c, sub).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
		})
	})
	if b.Clicked() && onClick != nil {
		onClick()
	}
}

func (v *settingsTabView) renderTweakRow(c *ui.Context, pal pureui.Palette, tw engine.TweakSpec) {
	st := v.statusByID[tw.ID]
	live := st.State == engine.StateApplied
	draftOn := v.tweakDraft[tw.ID]

	var badgeText string
	var badgeFG, badgeBG ui.Color
	switch {
	case draftOn != live:
		if draftOn {
			badgeText = i18n.S("待优化", "Pending")
			badgeFG, badgeBG = pal.Accent, pal.AccentSoft
		} else {
			badgeText = i18n.S("待还原", "Revert")
			badgeFG, badgeBG = pal.Warning, pal.WarningSoft
		}
	case st.State == engine.StateApplied:
		badgeText = i18n.S("已优化", "Applied")
		badgeFG, badgeBG = pal.Success, pal.SuccessSoft
	case st.State == engine.StateExternal:
		badgeText = i18n.S("外部策略", "External")
		badgeFG, badgeBG = pal.Warning, pal.WarningSoft
	case st.State == engine.StatePartial:
		badgeText = i18n.S("部分生效", "Partial")
		badgeFG, badgeBG = pal.Warning, pal.WarningSoft
	default:
		badgeText = i18n.S("默认", "Default")
		badgeFG, badgeBG = pal.TextMuted, pal.ControlBg
	}

	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(1, 0).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Text(c, tw.Title()).FontSize(12.5).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
			if tip := tweakTooltip(tw); tip != "" {
				pureui.InfoTip(c, tip, pal)
			}
		})

		ui.Row(c).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
			pureui.PillBadge(c, badgeText, badgeFG, badgeBG)
			if st.HasBackup {
				rb := pureui.IconButton(
					c, pureui.IconRotateCcw,
					i18n.S("还原此项", "Restore item"),
					i18n.S("仅将此策略还原至修改前初始状态", "Restore only this policy to baseline"),
					false, false, pal,
				)
				if v.busy {
					rb.Disabled(true)
				}
				if rb.Clicked() {
					v.restoreSingle(tw.ID, c)
				}
			}
			swVal := draftOn
			sw := ui.Switch(c, &swVal).Label(i18n.S("开关：", "Toggle: ") + tw.Title())
			if v.busy {
				sw.Disabled(true)
			}
			if sw.Changed() {
				v.tweakDraft[tw.ID] = swVal
				v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.tweakDraft)
				v.invalidate()
			}
		})
	})
}

func categoryInfoTip(cat engine.CategorySpec) string {
	var parts []string
	if cat.Subtitle != nil {
		if s := strings.TrimSpace(cat.Subtitle()); s != "" {
			parts = append(parts, s)
		}
	}
	if cat.ID == engine.CategoryEdge {
		parts = append(parts, i18n.S(
			"策略路径：HKLM\\"+engine.EdgePolicyKeyPath+"。修改前自动记录基线快照，按需申请一次 UAC 授权，不重启 PureUtils；全部还原后自动清理空键，Edge 中的“由你的组织管理”提示同步消失。",
			"Policy path: HKLM\\"+engine.EdgePolicyKeyPath+". Baselines are backed up before edits and elevated once on demand without restarting PureUtils. Restoring all removes empty keys and clears \"Managed by your organization\".",
		))
	} else if cat.Notice != nil {
		if n := strings.TrimSpace(cat.Notice()); n != "" {
			parts = append(parts, n)
		}
	}
	return strings.Join(parts, "\n\n")
}

func tweakTooltip(tw engine.TweakSpec) string {
	var desc string
	if tw.Description != nil {
		desc = strings.TrimSpace(tw.Description())
	}
	key := strings.TrimSpace(tw.PolicyKey)
	switch {
	case desc == "" && key == "":
		return ""
	case desc == "":
		return key
	case key == "" || strings.Contains(desc, key):
		return desc
	default:
		return desc + " (" + key + ")"
	}
}
