//go:build windows

package purefind

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purefind/engine"
	"pureutils/plugins/purefind/usn"
)

type settingsTabView struct {
	plugin *Plugin
	host   purekit.Host

	saved config.PureFindConfig
	draft config.PureFindConfig

	volumesInput string
	excludeInput string
	newFolderIn  string
	status       string

	svcInstalled bool
	svcRunning   bool
	svcChecked   bool
}

func newSettingsTabView(p *Plugin, host purekit.Host) *settingsTabView {
	cur := p.Config()
	cur.Normalize()
	v := &settingsTabView{
		plugin: p,
		host:   host,
	}
	v.syncFrom(cur)
	v.refreshServiceStatus()
	return v
}

func (v *settingsTabView) headless() bool {
	return v.host == nil || v.host.Headless()
}

func (v *settingsTabView) refreshServiceStatus() {
	if v.headless() {
		v.svcChecked = true
		v.svcInstalled = false
		v.svcRunning = false
		return
	}
	inst, run, _, err := usn.ServiceStatus()
	if err == nil {
		v.svcChecked = true
		v.svcInstalled = inst
		v.svcRunning = run
	}
}

func (v *settingsTabView) syncFrom(cfg config.PureFindConfig) {
	cfg.Normalize()
	v.saved = cfg.Clone()
	v.draft = cfg.Clone()
	v.volumesInput = strings.Join(v.draft.IncludeVolumes, ", ")
	v.excludeInput = strings.Join(v.draft.ExcludePatterns, ", ")
}

func (v *settingsTabView) syncDraftFromInputs() {
	var vols []string
	for _, part := range strings.FieldsFunc(v.volumesInput, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		p := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(part), `\`), `:`))
		if len(p) == 1 && p[0] >= 'A' && p[0] <= 'Z' && !slices.Contains(vols, p) {
			vols = append(vols, p)
		}
	}
	v.draft.IncludeVolumes = vols

	var ex []string
	for _, part := range strings.FieldsFunc(v.excludeInput, func(r rune) bool { return r == ',' || r == ';' }) {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" && !slices.Contains(ex, p) {
			ex = append(ex, p)
		}
	}
	if ex == nil {
		ex = []string{}
	}
	v.draft.ExcludePatterns = ex
}

func (v *settingsTabView) Dirty() bool {
	v.syncDraftFromInputs()
	cand := v.draft.Clone()
	cand.Normalize()
	ref := v.saved.Clone()
	ref.Normalize()
	return !cand.Equal(ref)
}

func (v *settingsTabView) Validate() error {
	v.syncDraftFromInputs()
	return nil
}

func (v *settingsTabView) Save() error {
	v.syncDraftFromInputs()
	next := v.draft.Clone()
	next.Normalize()
	if err := v.plugin.ApplyConfig(next); err != nil {
		return err
	}
	v.syncFrom(next)
	return nil
}

func (v *settingsTabView) ResetDefaults() {
	v.syncFrom(config.DefaultPureFindConfig())
	v.draft = config.DefaultPureFindConfig()
	// Keep saved untouched until user clicks Save so Dirty() reflects unsaved reset cleanly.
	v.saved = v.plugin.Config()
	v.volumesInput = strings.Join(v.draft.IncludeVolumes, ", ")
	v.excludeInput = strings.Join(v.draft.ExcludePatterns, ", ")
}

func (v *settingsTabView) Render(c *ui.Context, pal pureui.Palette) {
	if !v.svcChecked {
		v.refreshServiceStatus()
	}
	st := v.plugin.Stats()
	modeLabel, modeFG, modeBG := engineModeBadge(st)
	memMB := float64(st.ApproxMemBytes) / (1024.0 * 1024.0)

	// 1. Engine & Service Status Card
	pureui.SettingCardTip(
		c,
		i18n.S("PureFind 全盘索引与 NTFS 服务", "PureFind Index & NTFS Service"),
		i18n.S(
			"普通用户权限下采用用户目录极速扫描；安装独立的 PureUtilsUSN 系统服务（仅一次 UAC，安装至 Program Files）后可秒级读取全盘 NTFS MFT 并通过 USN 日志实时零开销同步。",
			"Indexes user folders without UAC; installing the standalone PureUtilsUSN service (single UAC into Program Files) enables instant full-volume NTFS MFT + real-time USN journal syncing without elevating the main app.",
		),
		pal,
		func() {
			pureui.SettingRowTip(c, i18n.S("当前索引引擎", "Active Engine Mode"), i18n.F("已索引 %d 个文件 · %d 个目录（约 %.1f MB 内存）", "%d files & %d folders indexed (~%.1f MB RAM)", st.TotalFiles, st.TotalDirs, memMB), pal, func() {
				pureui.PillBadge(c, modeLabel, modeFG, modeBG)
			})

			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if !v.svcInstalled || !v.svcRunning {
					btnLabel := i18n.S("安装并启动 NTFS 服务", "Install & Start NTFS Service")
					if v.svcInstalled {
						btnLabel = i18n.S("启动 NTFS 服务", "Start NTFS Service")
					}
					ui.PrimaryButton(c, btnLabel).OnClick(func() {
						if !v.headless() {
							go func() {
								if err := v.plugin.InstallUSNService(); err != nil {
									v.status = i18n.F("安装 NTFS 服务失败: %v", "Failed to install NTFS service: %v", err)
								} else {
									v.refreshServiceStatus()
									v.status = i18n.S("PureUtilsUSN 服务已启动，全盘 NTFS 实时索引已激活", "PureUtilsUSN service running; full NTFS real-time indexing active")
								}
							}()
						}
					})
				}
				if v.svcInstalled {
					pureui.IconButton(c, pureui.IconTrash, i18n.S("卸载 NTFS 服务", "Uninstall NTFS Service"), i18n.S("卸载 PureUtilsUSN 服务", "Uninstall PureUtilsUSN service"), false, true, pal).OnClick(func() {
						if !v.headless() {
							go func() {
								if err := v.plugin.UninstallUSNService(); err != nil {
									v.status = i18n.F("卸载 NTFS 服务失败: %v", "Failed to uninstall NTFS service: %v", err)
								} else {
									v.refreshServiceStatus()
									v.status = i18n.S("已卸载 PureUtilsUSN 系统服务", "Uninstalled PureUtilsUSN service")
								}
							}()
						}
					})
				}
				if st.Mode == engine.ModeUserFallback {
					pureui.IconButton(c, pureui.IconShield, i18n.S("临时提权扫描 NTFS", "Start Elevated Helper"), i18n.S("临时提权扫描 NTFS 卷", "Start temporary elevated NTFS helper"), false, false, pal).OnClick(func() {
						if !v.headless() {
							go func() {
								if err := v.plugin.StartElevatedHelper(); err != nil {
									v.status = i18n.F("启动临时提权扫描失败: %v", "Failed to start elevated helper: %v", err)
								} else {
									v.status = i18n.S("已连接便携提权 NTFS 采集子进程", "Elevated helper connected for NTFS indexing")
								}
							}()
						}
					})
				}
				pureui.IconButton(c, pureui.IconRefreshCw, i18n.S("立即重建索引", "Rebuild Index"), i18n.S("立即重建索引", "Rebuild index"), false, false, pal).OnClick(func() {
					v.plugin.Reindex()
					v.status = i18n.S("已触发后台重建索引", "Background reindex started")
				})
				pureui.IconButton(c, pureui.IconExternalLink, i18n.S("打开搜索窗口", "Open Search Window"), i18n.S("打开搜索窗口", "Open search window"), false, false, pal).OnClick(func() {
					if !v.headless() {
						v.plugin.OpenSearch("")
					}
				})
			})
			if v.status != "" {
				ui.Text(c, v.status).FontSize(11.5).TextColor(pal.TextMuted)
			}
		},
	)

	// 2. Scope & Matching Preferences Card
	pureui.SettingCard(c, i18n.S("索引范围与检索选项", "Index Scope & Matching"), "", pal, func() {
		pureui.SettingRowTip(c, i18n.S("启用 NTFS 卷快速索引", "Enable NTFS Volume Indexing"), i18n.S("连接本地服务或提权进程后秒级建库", "Uses PureUtilsUSN service or elevation when available"), pal, func() {
			ui.Switch(c, &v.draft.EnableNTFS).Label(i18n.S("开关：NTFS 快速索引", "Toggle: NTFS Indexing"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("中文拼音与首字母检索", "Pinyin & Initials Matching"), i18n.S("输入 jietu 或 jt 可匹配「截图」等中文文件名", "Match Chinese filenames via full Pinyin or initials"), pal, func() {
			ui.Switch(c, &v.draft.EnablePinyin).Label(i18n.S("开关：中文拼音检索", "Toggle: Pinyin Search"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("显示隐藏文件", "Show Hidden & Dot Files"), "", pal, func() {
			ui.Switch(c, &v.draft.ShowHidden).Label(i18n.S("开关：显示隐藏文件", "Toggle: Show Hidden Files"))
		})
		ui.Divider(c)
		pureui.SettingBlockTip(c, i18n.S("索引 NTFS 盘符", "NTFS Drive Letters"), i18n.S("留空为全部固定磁盘；以逗号分隔，例如 C, D, E", "Blank = all fixed NTFS drives; comma-separated, e.g. C, D"), pal, func() {
			ui.Box(c).FillWidth().Padding(4, 8).Radius(7).Background(pal.ControlBg).Border(1, winUICardBorder(pal)).Children(func() {
				ui.TextInput(c, &v.volumesInput).
					Placeholder(i18n.S("全部 NTFS 磁盘", "All fixed NTFS drives")).
					Grow(1).MinWidth(0).
					Label(i18n.S("NTFS 盘符", "NTFS Drive Letters")).
					Border(0, ui.Transparent).FocusRing(false)
			})
		})
		ui.Divider(c)
		pureui.SettingBlockTip(c, i18n.S("额外监听目录", "Extra Indexed Folders"), i18n.S("适用于非 NTFS、网络盘或自定义路径", "For non-NTFS, network, or custom paths"), pal, func() {
			ui.Row(c).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Padding(4, 8).Radius(7).Background(pal.ControlBg).Border(1, winUICardBorder(pal)).Children(func() {
					ui.TextInput(c, &v.newFolderIn).
						Placeholder(`D:\WorkSpace`).
						Grow(1).MinWidth(0).
						Label(i18n.S("添加目录路径", "Add folder path")).
						Border(0, ui.Transparent).FocusRing(false)
				})
				pureui.IconButton(c, pureui.IconPlus, i18n.S("添加", "Add"), i18n.S("添加监听目录", "Add folder"), false, false, pal).Shrink(0).OnClick(func() {
					clean := strings.TrimSpace(v.newFolderIn)
					if clean != "" {
						clean = filepath.Clean(clean)
						if !slices.Contains(v.draft.ExtraFolders, clean) {
							v.draft.ExtraFolders = append(v.draft.ExtraFolders, clean)
						}
						v.newFolderIn = ""
					}
				})
			})
			if len(v.draft.ExtraFolders) > 0 {
				ui.Row(c).Gap(6).Wrap().FillWidth().Children(func() {
					for i, folder := range v.draft.ExtraFolders {
						idx := i
						b := ui.ButtonBase(c.Key(fmt.Sprintf("ef-%d", idx))).
							Padding(3, 8).Radius(6).Gap(4).AlignItems(ui.Center).
							Background(pal.CardBg).Border(1, winUICardBorder(pal)).
							Label(folder + " ×").Tooltip(i18n.S("移除此目录", "Remove folder"))
						b.Children(func() {
							ui.Text(c, folder).FontSize(11).SingleLine().TextColor(pal.TextSecondary)
							ui.Icon(c, pureui.IconClose).Size(10, 10).TextColor(pal.TextMuted)
						})
						b.OnClick(func() {
							v.draft.ExtraFolders = append(v.draft.ExtraFolders[:idx], v.draft.ExtraFolders[idx+1:]...)
						})
					}
				})
			}
		})
		ui.Divider(c)
		pureui.SettingBlockTip(c, i18n.S("排除目录名", "Excluded Directory Names"), i18n.S("逗号分隔需跳过的目录（如 node_modules, .git, $recycle.bin）", "Comma-separated folder names skipped from indexing"), pal, func() {
			ui.Box(c).FillWidth().Padding(4, 8).Radius(7).Background(pal.ControlBg).Border(1, winUICardBorder(pal)).Children(func() {
				ui.TextInput(c, &v.excludeInput).
					Placeholder("node_modules, .git, $recycle.bin").
					Grow(1).MinWidth(0).
					Label(i18n.S("排除目录列表", "Exclude Patterns")).
					Border(0, ui.Transparent).FocusRing(false)
			})
		})
	})

	// 3. Quick Launcher Integration Card
	pureui.SettingCardTip(
		c,
		i18n.S("快捷启动器融合", "Quick Launcher Integration"),
		i18n.F("独立搜索窗口快捷键：%s（可在「常规与外观 → 全局快捷键」中修改）", "Standalone window shortcut: %s (customizable under General → Global Hotkeys)", v.openHotkeyDisplay()),
		pal,
		func() {
			pureui.SettingRowTip(c, i18n.S("在快捷启动器中展示搜索结果", "Include File & App Hits in Launcher"), i18n.S("输入关键词时异步融合高相关文件，输入 f 关键词可优先搜文件", "Asynchronously merges top hits on query; prefix with 'f ' to focus files"), pal, func() {
				ui.Switch(c, &v.draft.ShowInLauncher).Label(i18n.S("开关：融合快捷启动器", "Toggle: Launcher Integration"))
			})
			ui.Divider(c)
			pureui.SettingRow(c, i18n.S("启动器最多返回条数", "Max Launcher File Results"), "", pal, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					pureui.IconButton(c, pureui.IconMinus, i18n.S("减少", "Decrease"), i18n.S("减少条数", "Decrease"), false, false, pal).OnClick(func() {
						if v.draft.LauncherMaxResults > 1 {
							v.draft.LauncherMaxResults--
						}
					})
					ui.Text(c, fmt.Sprintf("%d", v.draft.LauncherMaxResults)).FontSize(13).FontWeight(600).Width(28).TextAlign(ui.Center).TextColor(pal.Text)
					pureui.IconButton(c, pureui.IconPlus, i18n.S("增加", "Increase"), i18n.S("增加条数", "Increase"), false, false, pal).OnClick(func() {
						if v.draft.LauncherMaxResults < 15 {
							v.draft.LauncherMaxResults++
						}
					})
				})
			})
		},
	)

	v.syncDraftFromInputs()
}

func (v *settingsTabView) openHotkeyDisplay() string {
	hk := ""
	if v.plugin != nil {
		hk = v.plugin.openFindShortcut()
	}
	if hk == "" {
		return i18n.S("未设置", "Unbound")
	}
	return hk
}
