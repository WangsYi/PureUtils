//go:build windows

package puretune

import (
	"errors"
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

const (
	defaultTuneWinW = 920
	defaultTuneWinH = 640
)

type tuneView struct {
	mu     sync.Mutex
	plugin *Plugin
	mgr    *engine.Manager
	win    *mygo.Window

	activeCat         string
	selectedPreset    engine.PresetID
	statuses          []engine.TweakStatus
	statusByID        map[string]engine.TweakStatus
	draft             map[string]bool
	backupCount       int
	elevated          bool
	busy              bool
	confirmRestoreAll bool
	showRestartHint   bool
	statusMsg         string
	statusLevel       int // 0=neutral, 1=success, 2=error
	closed            bool
}

func newTuneView(p *Plugin, mgr *engine.Manager, cfg config.PureTuneConfig) *tuneView {
	v := &tuneView{
		plugin:     p,
		mgr:        mgr,
		activeCat:  engine.CategoryEdge,
		statusByID: make(map[string]engine.TweakStatus),
		draft:      make(map[string]bool),
	}
	v.refreshState()
	preset := engine.PresetID(cfg.DefaultPreset)
	if v.appliedCount() == 0 && (preset == engine.PresetRecommended || preset == engine.PresetDeep) {
		v.applyPresetToDraft(preset)
	}
	return v
}

// OpenWindow opens or focuses PureTune's Windows 11 Mica optimization window.
func (p *Plugin) OpenWindow() {
	if p.headless() {
		p.mu.Lock()
		cfg := p.cfg.Clone()
		if p.view == nil || p.view.closed {
			p.view = newTuneView(p, p.mgr, cfg)
		} else {
			p.view.refreshState()
		}
		p.mu.Unlock()
		return
	}
	mygo.RunOnMain(func() {
		p.openWindowOnMain()
	})
}

func (p *Plugin) openWindowOnMain() {
	p.mu.Lock()
	cfg := p.cfg.Clone()
	v := p.view
	win := p.win
	if v == nil || v.closed {
		v = newTuneView(p, p.mgr, cfg)
		p.view = v
	} else {
		v.refreshState()
	}

	if win != nil && !win.IsDestroyed() {
		v.win = win
		p.mu.Unlock()
		win.Show()
		win.Focus()
		win.Invalidate()
		return
	}

	w := cfg.WindowWidth
	h := cfg.WindowHeight
	if w <= 0 {
		w = defaultTuneWinW
	}
	if h <= 0 {
		h = defaultTuneWinH
	}

	win = mygo.NewWindow(mygo.WindowOptions{
		Title:          i18n.S("PureTune — 系统与 Edge 优化", "PureTune — System & Edge Optimizer"),
		Width:          w,
		Height:         h,
		MinWidth:       720,
		MinHeight:      520,
		Hidden:         true,
		StateKey:       "puretune-main",
		Vibrancy:       mygo.VibrancyMica,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(v.view),
	})
	_ = win.SetIcon(tuneIconPNG)
	win.OnClose(func(e *mygo.CloseEvent) {
		v.close()
		p.mu.Lock()
		if p.win == win {
			p.win = nil
		}
		if p.view == v {
			p.view = nil
		}
		host := p.host
		onClosed := p.onClosed
		p.mu.Unlock()

		if host != nil {
			host.NotifyWindowClosed()
		}
		if onClosed != nil {
			onClosed()
		}
	})
	v.win = win
	p.win = win
	p.mu.Unlock()

	win.Show()
	win.Focus()
	win.Invalidate()
}

func (v *tuneView) close() {
	v.mu.Lock()
	v.closed = true
	v.mu.Unlock()
}

func (v *tuneView) invalidate() {
	if v.win != nil && !v.win.IsDestroyed() {
		v.win.Invalidate()
	}
}

func (v *tuneView) headless() bool {
	return v.plugin == nil || v.plugin.headless()
}

func (v *tuneView) refreshState() {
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
	v.draft = draft
	v.backupCount = v.mgr.SnapshotCount()
	v.elevated = v.mgr.HasElevatedPermissions()
	v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.draft)
}

func (v *tuneView) applyPresetToDraft(presetID engine.PresetID) {
	if v.mgr == nil {
		return
	}
	v.draft = v.mgr.PresetDesiredMap(v.activeCat, presetID)
	v.selectedPreset = presetID
}

func (v *tuneView) syncDraftToLive() {
	for _, st := range v.statuses {
		v.draft[st.Spec.ID] = st.State == engine.StateApplied
	}
	if v.mgr != nil {
		v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.draft)
	}
}

func (v *tuneView) appliedCount() int {
	cnt := 0
	for _, st := range v.statuses {
		if st.State == engine.StateApplied {
			cnt++
		}
	}
	return cnt
}

func (v *tuneView) draftSelectedCount() int {
	cnt := 0
	for _, st := range v.statuses {
		if v.draft[st.Spec.ID] {
			cnt++
		}
	}
	return cnt
}

func (v *tuneView) pendingDiffCount() int {
	diffs := 0
	for _, st := range v.statuses {
		live := st.State == engine.StateApplied
		if v.draft[st.Spec.ID] != live {
			diffs++
		}
	}
	return diffs
}

func (v *tuneView) setGroupSelection(groupID string, enabled bool) {
	if v.mgr == nil || v.busy {
		return
	}
	for _, tw := range v.mgr.Catalog().TweaksByGroup(v.activeCat, groupID) {
		v.draft[tw.ID] = enabled
	}
	v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.draft)
	v.invalidate()
}

func (v *tuneView) applyDraft(c *ui.Context) {
	if v.mgr == nil || v.busy {
		return
	}
	desiredCopy := make(map[string]bool, len(v.draft))
	for k, val := range v.draft {
		desiredCopy[k] = val
	}
	v.runEngineTask(c, true, func() (engine.ApplyReport, error) {
		return v.mgr.ApplySelection(v.activeCat, desiredCopy)
	})
}

func (v *tuneView) restoreAll(c *ui.Context) {
	if v.mgr == nil || v.busy {
		return
	}
	v.runEngineTask(c, false, func() (engine.ApplyReport, error) {
		return v.mgr.RestoreAll(v.activeCat)
	})
}

func (v *tuneView) restoreSingle(tweakID string, c *ui.Context) {
	if v.mgr == nil || v.busy {
		return
	}
	v.runEngineTask(c, false, func() (engine.ApplyReport, error) {
		return v.mgr.RestoreTweak(tweakID)
	})
}

func (v *tuneView) runEngineTask(c *ui.Context, isApply bool, op func() (engine.ApplyReport, error)) {
	v.busy = true
	if isApply {
		v.statusMsg = i18n.S("正在写入系统策略（如需要会请求一次 UAC 确认）…", "Applying system policies (one-time UAC prompt if needed)…")
	} else {
		v.statusMsg = i18n.S("正在还原原始策略配置（如需要会请求一次 UAC 确认）…", "Restoring original baseline policies (one-time UAC prompt if needed)…")
	}
	v.statusLevel = 0
	v.invalidate()

	finish := func(rep engine.ApplyReport, err error) {
		v.mu.Lock()
		closed := v.closed
		v.mu.Unlock()
		if closed {
			return
		}
		v.busy = false

		if errors.Is(err, platform.ErrElevationCanceled) {
			v.statusMsg = i18n.S("已取消管理员授权，未修改任何系统策略", "Administrator authorization canceled; no changes made")
			v.statusLevel = 0
			v.invalidate()
			return
		}

		// Reload live state & snapshot count after any execution attempt.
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
			v.statusMsg = i18n.S("当前系统状态已与所选配置一致，无需修改", "System state already matches your selection")
			v.statusLevel = 0
			if c != nil && v.headless() {
				c.Toast(v.statusMsg)
			}
			v.invalidate()
			return
		}

		if err == nil {
			v.syncDraftToLive()
			v.statusLevel = 1
			switch {
			case rep.AppliedCount > 0 && rep.RestoredCount > 0:
				v.statusMsg = i18n.F("已应用 %d 项优化并还原 %d 项策略；请重启 Edge 使设置生效。", "Applied %d tweaks and restored %d policies; restart Edge to take effect.", rep.AppliedCount, rep.RestoredCount)
			case rep.AppliedCount > 0:
				v.statusMsg = i18n.F("已完成 %d 项 Edge 优化并记录基线快照；请重启 Edge 使设置生效。", "Applied %d Edge optimizations with baseline backup; restart Edge to take effect.", rep.AppliedCount)
			case len(rep.CleanupRemoved) > 0:
				v.statusMsg = i18n.F("已还原 %d 项策略并清理空策略目录（“由你的组织管理”提示将同步消失）。", "Restored %d policies and removed the empty policy key cleanly.", rep.RestoredCount)
			default:
				v.statusMsg = i18n.F("已还原 %d 项策略至初始状态；请重启 Edge 使设置生效。", "Restored %d policies to baseline; restart Edge to take effect.", rep.RestoredCount)
			}
			if rep.NeedsEdgeRestart {
				v.showRestartHint = true
			}
			if v.plugin != nil && !v.headless() {
				v.notifyResult(v.statusMsg)
			}
		} else {
			v.statusLevel = 2
			if rep.AppliedCount > 0 || rep.RestoredCount > 0 {
				v.showRestartHint = true
			}
			v.statusMsg = i18n.F("部分操作未完成（成功 %d 项，失败 %d 项）: %v", "Completed with partial errors (ok=%d, failed=%d): %v", rep.AppliedCount+rep.RestoredCount, rep.FailedCount, err)
		}
		v.invalidate()
	}

	if v.headless() {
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

func (v *tuneView) notifyResult(msg string) {
	if v.plugin == nil {
		return
	}
	v.plugin.mu.RLock()
	h := v.plugin.host
	cfg := v.plugin.cfg
	v.plugin.mu.RUnlock()
	if h == nil || !cfg.ShowApplyNotification {
		return
	}
	purekit.NotifyRich(h, purekit.Notification{
		Title:       i18n.S("PureTune 策略已更新", "PureTune Policies Updated"),
		Body:        msg,
		Kind:        purekit.NotifySuccess,
		Icon:        pureui.IconSliders,
		SettingsTab: PluginID,
	})
}

func (v *tuneView) copyPolicyURL(c *ui.Context) {
	if v.plugin != nil {
		if err := v.plugin.CopyEdgePolicyURL(); err != nil {
			v.statusMsg = i18n.F("复制失败: %v", "Copy failed: %v", err)
			v.statusLevel = 2
			v.invalidate()
			return
		}
	}
	msg := i18n.S("已复制 edge://policy，可在 Edge 地址栏粘贴查看生效策略", "Copied edge://policy — paste in Edge address bar to inspect")
	v.statusMsg = msg
	v.statusLevel = 1
	if c != nil {
		c.Toast(msg)
	}
	v.invalidate()
}

func (v *tuneView) view(c *ui.Context) {
	pal := pureui.ApplyTheme(c)
	shellBg := pal.Bg
	if pal.Vibrant {
		shellBg = ui.Transparent
	}

	if switchIdx := ui.AlertDialog(c, &v.confirmRestoreAll,
		i18n.S("还原全部 Edge 优化？", "Restore all Edge optimizations?"),
		i18n.S("将按初始备份精准还原或清理 PureTune 写入的 Edge 策略项；若本机无其他残留策略，“由你的组织管理”提示将同步消失。", "Restores backed-up baseline values and removes applied Edge policies cleanly."),
		i18n.S("取消", "Cancel"),
		i18n.S("确认还原", "Restore"),
	); switchIdx == 1 {
		v.restoreAll(c)
	}

	ui.Column(c).Fill().Background(shellBg).Children(func() {
		pureui.WindowTitleBar(
			c, pal,
			pureui.IconSliders, pal.Accent, pal.AccentEnd,
			i18n.S("PureTune 系统优化", "PureTune Optimizer"),
			"Edge", 40, nil,
		)
		ui.Divider(c)

		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			v.renderNavRail(c, pal)
			ui.Box(c).Width(1).FillHeight().Background(pal.Border)
			v.renderMainPane(c, pal)
		})
	})
}

func (v *tuneView) renderNavRail(c *ui.Context, pal pureui.Palette) {
	totalCount := len(v.statuses)
	appCount := v.appliedCount()

	ui.Column(c).Width(216).FillHeight().Shrink(0).Padding(12, 10).Gap(10).Children(func() {
		ui.Text(c, i18n.S("优化模块", "MODULES")).FontSize(10.5).FontWeight(600).TextColor(pal.TextMuted).Padding(0, 6)

		for _, cat := range v.mgr.Catalog().Categories() {
			selected := cat.ID == v.activeCat
			b := ui.ButtonBase(c.Key("nav-"+cat.ID)).FillWidth().Padding(8, 10).Radius(8).
				Label(cat.Title()).Transition(pureui.HoverTransition)
			bg := ui.Transparent
			if selected {
				bg = pal.AccentSoft
			} else if b.Hovered() {
				bg = pal.CardHover
			}
			b.Background(bg)
			if selected {
				b.Border(1, pal.AccentBorder)
			}
			b.Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					fg := pal.TextSecondary
					if selected {
						fg = pal.Accent
					}
					ui.Icon(c, pureui.IconShield).Size(14, 14).TextColor(fg)
					ui.Text(c, cat.Title()).FontSize(12.5).FontWeight(600).SingleLine().
						TextColor(pal.Text).Grow(1).MinWidth(0).Shrink(1)
					pureui.PillBadge(c, i18n.F("%d/%d", "%d/%d", appCount, totalCount), pal.Accent, pal.AccentSoft)
				})
			})
			if b.Clicked() {
				v.activeCat = cat.ID
				v.refreshState()
			}
		}

		ui.Column(c).FillWidth().Padding(10, 10).Gap(4).Radius(9).Background(pal.CardBg).Border(1, pal.Border).Children(func() {
			ui.Text(c, i18n.S("可扩展规则引擎", "Extensible Engine")).FontSize(11.5).FontWeight(600).TextColor(pal.TextSecondary)
			ui.Text(c, i18n.S("首期聚焦 Microsoft Edge 清理，已预留 Windows 系统项与外观优化扩展能力。", "Starts with Microsoft Edge cleanup; architected for future Windows system tweaks.")).
				FontSize(10.5).LineHeight(1.4).TextColor(pal.TextMuted)
		})

		ui.Spacer(c)

		ui.Column(c).FillWidth().Padding(10, 10).Gap(6).Radius(9).Background(pal.CardBg).Border(1, pal.Border).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.S("基线快照", "Snapshot")).FontSize(11).TextColor(pal.TextMuted).Grow(1).MinWidth(0)
				pureui.PillBadge(c, i18n.F("%d 项", "%d saved", v.backupCount), pal.TextSecondary, pal.ControlBg)
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.S("执行权限", "Elevation")).FontSize(11).TextColor(pal.TextMuted).Grow(1).MinWidth(0)
				if v.elevated {
					pureui.PillBadge(c, i18n.S("管理员", "Admin"), pal.Success, pal.SuccessSoft)
				} else {
					pureui.PillBadge(c, i18n.S("按需 UAC", "On-Demand"), pal.Accent, pal.AccentSoft)
				}
			})
		})
	})
}

func (v *tuneView) renderMainPane(c *ui.Context, pal pureui.Palette) {
	cat, _ := v.mgr.Catalog().Category(v.activeCat)
	presets := v.mgr.Catalog().Presets(v.activeCat)
	groups := v.mgr.Catalog().Groups(v.activeCat)
	pending := v.pendingDiffCount()
	totalCount := len(v.statuses)
	appCount := v.appliedCount()

	ui.Scroll(c).Grow(1).FillHeight().MinWidth(0).Children(func() {
		ui.Column(c).FillWidth().Padding(14, 16).Gap(12).Children(func() {
			// Hero & Presets card
			ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(10).Background(pal.CardBg).
				Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						if cat.Title != nil {
							ui.Text(c, cat.Title()).FontSize(15).FontWeight(700).TextColor(pal.Text)
						}
						if cat.Subtitle != nil {
							ui.Text(c, cat.Subtitle()).FontSize(11.5).LineHeight(1.4).TextColor(pal.TextMuted)
						}
					})
					pureui.PillBadge(c, i18n.F("已优化 %d / %d", "%d / %d Applied", appCount, totalCount), pal.Success, pal.SuccessSoft)
				})

				if cat.Notice != nil {
					ui.Row(c).FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).
						Radius(8).Background(pal.ControlBg).Border(1, pal.Border).Children(func() {
						ui.Icon(c, pureui.IconInfo).Size(14, 14).TextColor(pal.TextSecondary)
						ui.Text(c, cat.Notice()).FontSize(11).LineHeight(1.4).TextColor(pal.TextSecondary).Grow(1).MinWidth(0)
					})
				}

				ui.Text(c, i18n.S("预配置方案", "Preset Profiles")).FontSize(12.5).FontWeight(600).TextColor(pal.Text)

				var activeSummary string
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					for _, ps := range presets {
						selected := v.selectedPreset == ps.ID
						if selected && ps.Summary != nil {
							activeSummary = ps.Summary()
						}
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
						v.renderPresetButton(c.Key("preset-"+string(ps.ID)), pal, ps.Title(), i18n.F("%d 项策略", "%d tweaks", countInPreset), selected, func() {
							v.applyPresetToDraft(ps.ID)
							v.invalidate()
						})
					}

					customSelected := v.selectedPreset == engine.PresetCustom
					if customSelected {
						activeSummary = i18n.S("已在下方高级选项中按需微调开关，点击“一键应用优化”立即写入所选条目。", "Customized selection in Advanced Options below. Click Apply Optimizations to write changes.")
					}
					v.renderPresetButton(c.Key("preset-custom"), pal, i18n.S("自定义", "Custom"), i18n.F("已选 %d 项", "%d picked", v.draftSelectedCount()), customSelected, func() {
						v.selectedPreset = engine.PresetCustom
						v.invalidate()
					})
				})

				if activeSummary != "" {
					ui.Text(c, activeSummary).FontSize(11).LineHeight(1.4).TextColor(pal.TextMuted).Padding(0, 2)
				}

				ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					applyBtn := ui.PrimaryButton(c, i18n.S("一键应用优化", "Apply Optimizations")).Shrink(0)
					if v.busy {
						applyBtn.Disabled(true)
					}
					if applyBtn.Clicked() {
						v.applyDraft(c)
					}

					if pending > 0 {
						pureui.PillBadge(c, i18n.F("%d 项待变更", "%d pending", pending), pal.Accent, pal.AccentSoft)
					}

					restBtn := ui.Button(c, i18n.S("一键全部还原", "Restore All")).Shrink(0)
					if v.busy || (appCount == 0 && v.backupCount == 0) {
						restBtn.Disabled(true)
					}
					if restBtn.Clicked() {
						v.confirmRestoreAll = true
					}

					refBtn := ui.Button(c, i18n.S("刷新状态", "Refresh")).Shrink(0)
					if v.busy {
						refBtn.Disabled(true)
					}
					if refBtn.Clicked() {
						v.refreshState()
						v.statusMsg = i18n.S("已刷新当前注册表策略状态", "Refreshed live registry policy status")
						v.statusLevel = 0
						v.invalidate()
					}

					ui.Button(c, i18n.S("复制 edge://policy", "Copy edge://policy")).Shrink(0).OnClick(func() {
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
					ui.Text(c, v.statusMsg).FontSize(11.5).LineHeight(1.4).TextColor(fg)
				}
			})

			// Restart Edge Hint Banner (User decision #3: prompt without killing Edge)
			if v.showRestartHint {
				ui.Row(c.Key("restart-hint")).FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center).
					Radius(10).Background(pal.AccentSoft).Border(1, pal.AccentBorder).Children(func() {
					ui.Icon(c, pureui.IconInfo).Size(16, 16).TextColor(pal.Accent)
					ui.Text(c, i18n.S("策略已更新：请重启 Microsoft Edge 使设置生效（可在地址栏粘贴 edge://policy 查看详情）。", "Policies updated: please restart Microsoft Edge to take effect (paste edge://policy to verify).")).
						FontSize(12).LineHeight(1.4).TextColor(pal.Text).Grow(1).MinWidth(0)
					ui.Button(c, i18n.S("复制地址", "Copy URL")).Shrink(0).OnClick(func() {
						v.copyPolicyURL(c)
					})
					ui.Button(c, i18n.S("知道了", "Dismiss")).Shrink(0).Border(0, ui.Transparent).OnClick(func() {
						v.showRestartHint = false
						v.invalidate()
					})
				})
			}

			// Advanced section heading
			ui.Column(c).FillWidth().Padding(2, 2).Gap(2).Children(func() {
				ui.Text(c, i18n.S("高级选项", "Advanced Options")).FontSize(13.5).FontWeight(600).TextColor(pal.Text)
				ui.Text(c, i18n.S("可按组或逐条微调，每条均自动记录原始基线以便随时还原", "Fine-tune per group or policy; baselines are backed up before changes")).
					FontSize(11).LineHeight(1.35).TextColor(pal.TextMuted)
			})

			// Grouped policy cards
			for _, grp := range groups {
				tweaks := v.mgr.Catalog().TweaksByGroup(v.activeCat, grp.ID)
				if len(tweaks) == 0 {
					continue
				}
				grpID := grp.ID
				grpDraftOn := 0
				for _, t := range tweaks {
					if v.draft[t.ID] {
						grpDraftOn++
					}
				}
				ui.Column(c.Key("grp-"+grpID)).FillWidth().Gap(5).Children(func() {
					ui.Row(c).FillWidth().Padding(0, 2).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, grp.Title()).FontSize(13).FontWeight(600).TextColor(pal.Text).Grow(1).MinWidth(0)
						pureui.PillBadge(c, i18n.F("%d / %d", "%d / %d", grpDraftOn, len(tweaks)), pal.TextSecondary, pal.ControlBg)
						ui.Button(c.Key("grp-all-"+grpID), i18n.S("全选", "All")).Shrink(0).Padding(3, 8).FontSize(11).
							Border(0, ui.Transparent).OnClick(func() {
							v.setGroupSelection(grpID, true)
						})
						ui.Button(c.Key("grp-none-"+grpID), i18n.S("清空", "None")).Shrink(0).Padding(3, 8).FontSize(11).
							Border(0, ui.Transparent).OnClick(func() {
							v.setGroupSelection(grpID, false)
						})
					})

					ui.Column(c).FillWidth().Padding(10, 14).Gap(6).Radius(10).Background(pal.CardBg).
						Border(1, pal.Border).InsetShadow(0, 1, 0, 0, pal.Specular).Children(func() {
						for idx, tw := range tweaks {
							if idx > 0 {
								ui.Divider(c)
							}
							v.renderTweakRow(c.Key("tw-"+tw.ID), pal, tw)
						}
					})
				})
			}
		})
	})
}

func (v *tuneView) renderPresetButton(c *ui.Context, pal pureui.Palette, title, sub string, selected bool, onClick func()) {
	b := ui.ButtonBase(c).Grow(1).MinWidth(0).Padding(9, 10).Radius(8).
		Label(title).Transition(pureui.HoverTransition)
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
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			fg := pal.Text
			if selected {
				fg = pal.Accent
			}
			ui.Text(c, title).FontSize(12).FontWeight(600).SingleLine().TextColor(fg)
			ui.Text(c, sub).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
		})
	})
	if b.Clicked() && onClick != nil {
		onClick()
	}
}

func (v *tuneView) renderTweakRow(c *ui.Context, pal pureui.Palette, tw engine.TweakSpec) {
	st := v.statusByID[tw.ID]
	live := st.State == engine.StateApplied
	draftOn := v.draft[tw.ID]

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

	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(2, 0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
				ui.Text(c, tw.Title()).FontSize(12.5).FontWeight(500).TextColor(pal.Text).Shrink(1).MinWidth(0)
				if tw.Description != nil {
					pureui.InfoTip(c, tw.Description(), pal)
				}
			})
			ui.Text(c, tw.PolicyKey).FontSize(10.5).TextColor(pal.TextMuted)
		})

		ui.Row(c).AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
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
				v.draft[tw.ID] = swVal
				v.selectedPreset = v.mgr.Catalog().DetectPreset(v.activeCat, v.draft)
				v.invalidate()
			}
		})
	})
}
