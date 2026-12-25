package purezip

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purezip/archive"
	"pureutils/plugins/purezip/zipshell"
)

type settingsTabView struct {
	plugin *Plugin
	host   purekit.Host

	saved config.PureZipConfig
	draft config.PureZipConfig

	zipFormat          string
	zipLevelIdx        int
	zipEncIdx          int
	zipOverIdx         int
	zipEncLabel        string
	zipCtxRegistered   bool
	zipAssocRegistered bool
	status             string
}

func newSettingsTabView(p *Plugin, host purekit.Host) *settingsTabView {
	cur := p.Config()
	cur.Normalize()
	v := &settingsTabView{
		plugin: p,
		host:   host,
	}
	if host != nil && !host.Headless() {
		v.zipCtxRegistered = zipshell.ContextMenuRegistered()
		v.zipAssocRegistered = zipshell.FileAssocRegistered()
	}
	v.syncFrom(cur)
	return v
}

func (v *settingsTabView) headless() bool {
	return v.host == nil || v.host.Headless()
}

func (v *settingsTabView) syncFrom(cfg config.PureZipConfig) {
	cfg.Normalize()
	v.saved = cfg
	v.draft = cfg
	v.syncControls()
}

func (v *settingsTabView) syncControls() {
	v.zipFormat = archive.CreatableFormats[zipFormatIndex(v.draft.DefaultFormat)].Label()
	v.zipLevelIdx = zipLevelIndex(v.draft.Level)
	v.zipEncIdx = 0
	if v.draft.Encryption == "zipcrypto" {
		v.zipEncIdx = 1
	}
	v.zipOverIdx = 0
	for i, k := range zipOverwriteKeys {
		if k == v.draft.OverwriteMode {
			v.zipOverIdx = i
			break
		}
	}
	v.zipEncLabel = zipEncodingLabel(v.draft.NameEncoding)
}

func (v *settingsTabView) syncDraftFromControls() {
	v.draft.DefaultFormat = string(zipFormatFromLabel(v.zipFormat))
	v.draft.Level = zipLevelValues[clampInt(v.zipLevelIdx, 0, len(zipLevelValues)-1)]
	if v.zipEncIdx == 1 {
		v.draft.Encryption = "zipcrypto"
	} else {
		v.draft.Encryption = "aes256"
	}
	v.draft.OverwriteMode = zipOverwriteKeys[clampInt(v.zipOverIdx, 0, len(zipOverwriteKeys)-1)]
	v.draft.NameEncoding = zipEncodingCode(v.zipEncLabel)
}

func zipSettingsEqual(a, b config.PureZipConfig) bool {
	return a.DefaultFormat == b.DefaultFormat &&
		a.Level == b.Level &&
		a.Encryption == b.Encryption &&
		a.OverwriteMode == b.OverwriteMode &&
		a.NameEncoding == b.NameEncoding &&
		a.OpenFolderAfterExtract == b.OpenFolderAfterExtract &&
		a.CloseAfterExtract == b.CloseAfterExtract &&
		a.ImagePreview == b.ImagePreview &&
		strings.TrimSpace(a.DefaultExtractFolder) == strings.TrimSpace(b.DefaultExtractFolder)
}

func (v *settingsTabView) Dirty() bool {
	v.syncDraftFromControls()
	cand := v.draft
	cand.Normalize()
	return !zipSettingsEqual(cand, v.saved)
}

func (v *settingsTabView) Validate() error { return nil }

func (v *settingsTabView) Save() error {
	v.syncDraftFromControls()
	cur := v.plugin.Config()
	cand := v.draft
	cand.RecentArchives = append([]string(nil), cur.RecentArchives...)
	cand.Normalize()
	if err := v.plugin.ApplyConfig(cand); err != nil {
		return err
	}
	v.syncFrom(v.plugin.Config())
	return nil
}

func (v *settingsTabView) ResetDefaults() {
	recent := append([]string(nil), v.draft.RecentArchives...)
	v.draft = config.DefaultPureZipConfig()
	v.draft.RecentArchives = recent
	v.syncControls()
}

func (v *settingsTabView) Render(c *ui.Context, pal pureui.Palette) {
	pureui.SettingCard(c, i18n.S("默认压缩设置", "Default Compression"), "", pal, func() {
		pureui.SettingRowTip(c, i18n.S("默认压缩格式", "Default Format"), i18n.S("ZIP 兼容性最好；7Z 压缩率更高；TAR 系列适合 Linux", "ZIP for best compatibility, 7Z for highest ratio, TAR for Linux"), pal, func() {
			ui.Select(c, &v.zipFormat, zipFormatLabels()).Width(130).Label(i18n.S("默认压缩格式", "Default Format")).Border(0, ui.Transparent)
		})
		ui.Divider(c)
		pureui.SettingBlockTip(c, i18n.S("默认压缩级别", "Default Compression Level"), i18n.S("级别越高体积越小但耗时更久", "Higher levels yield smaller files but take longer"), pal, func() {
			ui.Segmented(c, &v.zipLevelIdx, zipLevelLabels()...).Label(i18n.S("默认压缩级别", "Default Compression Level")).Border(0, ui.Transparent)
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("ZIP 默认加密方式", "Default ZIP Encryption"), i18n.S("AES-256 安全性更高；ZipCrypto 兼容 Windows 自带解压", "AES-256 is stronger; ZipCrypto is compatible with Windows built-in extractor"), pal, func() {
			ui.Segmented(c, &v.zipEncIdx, "AES-256", "ZipCrypto").Label(i18n.S("ZIP 默认加密", "Default ZIP Encryption")).Border(0, ui.Transparent)
		})
	})

	pureui.SettingCard(c, i18n.S("解压与浏览", "Extraction & Browsing"), "", pal, func() {
		pureui.SettingBlock(c, i18n.S("文件冲突处理", "File Conflict Policy"), "", pal, func() {
			ui.Segmented(c, &v.zipOverIdx, zipOverwriteLabels()...).Label(i18n.S("默认覆盖方式", "Default Overwrite Mode")).Border(0, ui.Transparent)
		})
		ui.Divider(c)
		v.zipEncLabel = zipEncodingLabel(v.draft.NameEncoding)
		pureui.SettingRowTip(c, i18n.S("默认文件名编码", "Default Filename Encoding"), i18n.S("打开无 UTF-8 标记的旧版 ZIP 时使用的编码", "Encoding used for legacy ZIP archives without UTF-8 flags"), pal, func() {
			sel := ui.Select(c, &v.zipEncLabel, zipEncodingLabels()).Width(200).Label(i18n.S("默认文件名编码", "Default Filename Encoding")).Border(0, ui.Transparent)
			if sel.Changed() {
				v.draft.NameEncoding = zipEncodingCode(v.zipEncLabel)
			}
		})
		ui.Divider(c)
		ui.Column(c).Gap(6).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.S("默认解压目录", "Default Extract Folder")).FontSize(13).FontWeight(500).TextColor(pal.Text)
				pureui.InfoTip(c, i18n.S("留空则解压到压缩包所在目录", "Leave blank to extract beside the archive"), pal)
			})
			ui.Row(c).Gap(8).Children(func() {
				ui.TextInput(c, &v.draft.DefaultExtractFolder).
					Placeholder(i18n.S("留空：压缩包同目录", "Blank: beside archive")).
					Grow(1).MinWidth(0).
					Label(i18n.S("默认解压目录", "Default Extract Folder")).
					Border(0, ui.Transparent).FocusRing(false)
				pureui.IconButton(c, pureui.IconFolder, i18n.S("浏览…", "Browse…"), i18n.S("选择默认解压目录", "Select default extract folder"), false, false, pal).Shrink(0).OnClick(func() {
					if v.headless() {
						return
					}
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Title:       i18n.S("选择默认解压目录", "Select Default Extract Folder"),
							Directory:   true,
							DefaultPath: strings.TrimSpace(v.draft.DefaultExtractFolder),
						})
						mygo.RunOnMain(func() {
							if err != nil {
								v.status = i18n.S("选择目录失败: ", "Failed to select folder: ") + err.Error()
							} else if len(paths) > 0 {
								v.draft.DefaultExtractFolder = paths[0]
								v.status = i18n.S("已选择默认解压目录", "Selected default extract folder")
							}
						})
					}()
				})
				if !v.headless() && strings.TrimSpace(v.draft.DefaultExtractFolder) != "" {
					pureui.IconButton(c, pureui.IconExternalLink, i18n.S("打开目录", "Open Folder"), i18n.S("打开目录", "Open folder"), false, false, pal).Shrink(0).OnClick(func() {
						_ = mygo.Shell.OpenPath(strings.TrimSpace(v.draft.DefaultExtractFolder))
					})
				}
			})
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("解压后打开文件夹", "Open Folder After Extract"), "", pal, func() {
			ui.Switch(c, &v.draft.OpenFolderAfterExtract).Label(i18n.S("开关：解压后打开文件夹", "Toggle: Open Folder After Extract"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("包内图片用 PureImage 查看", "Open Archive Images in PureImage"), "", pal, func() {
			ui.Switch(c, &v.draft.ImagePreview).Label(i18n.S("开关：包内图片用 PureImage 查看", "Toggle: Open Archive Images in PureImage"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("PureZip 压缩管理器", "PureZip Archive Manager"), "", pal, func() {
			pureui.IconButton(c, pureui.IconExternalLink, i18n.S("打开 PureZip 压缩管理器", "Open Archive Manager"), i18n.S("打开 PureZip 压缩管理器", "Open Archive Manager"), false, false, pal).OnClick(func() {
				if !v.headless() {
					v.plugin.OpenZipManager("")
				}
			})
		})
	})

	pureui.SettingCardTip(c, i18n.S("资源管理器集成与文件关联", "Explorer Integration & Associations"), i18n.S("在资源管理器右键提供经典级联压缩/解压菜单，并将 13 种压缩格式注册到系统默认应用（HKCU 无需管理员权限）", "Adds PureZip submenu to Explorer context menu and registers 13 archive formats in HKCU (no admin required)"), pal, func() {
		pureui.SettingRow(c, i18n.S("右键菜单集成", "Explorer Context Menu"), "", pal, func() {
			if v.zipCtxRegistered {
				pureui.PillBadge(c, i18n.S("已注册", "Registered"), pal.Success, pal.SuccessSoft)
			} else {
				pureui.PillBadge(c, i18n.S("未注册", "Not Registered"), pal.TextMuted, pal.Bg)
			}
		})
		ui.Row(c).Gap(8).Wrap().Children(func() {
			ctxBtn := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(7).Gap(5).AlignItems(ui.Center).
				Label(i18n.S("注册右键菜单", "Register Context Menu")).
				Tooltip(i18n.S("添加资源管理器级联压缩/解压菜单", "Add Explorer context menu submenu")).
				Background(pal.ControlBg).Border(1, winUICardBorder(pal)).Transition(pureui.HoverTransition)
			ctxBtn.Children(func() {
				ui.Icon(c, pureui.IconPlus).Size(13, 13).TextColor(pal.TextSecondary)
				ui.Text(c, i18n.S("注册右键菜单", "Register")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
			})
			ctxBtn.OnClick(func() {
				if !v.headless() {
					if err := zipshell.RegisterContextMenu(); err != nil {
						v.status = i18n.F("注册右键菜单失败: %v", "Failed to register context menu: %v", err)
					} else {
						v.zipCtxRegistered = zipshell.ContextMenuRegistered()
						v.status = i18n.S("已注册资源管理器右键菜单", "Registered Explorer context menu")
						c.Toast(i18n.S("已注册右键菜单", "Context menu registered"))
					}
				}
			})
			pureui.IconButton(c, pureui.IconTrash, i18n.S("移除右键菜单", "Remove Context Menu"), i18n.S("移除右键菜单", "Remove context menu"), false, true, pal).OnClick(func() {
				if !v.headless() {
					if err := zipshell.UnregisterContextMenu(); err != nil {
						v.status = i18n.F("移除右键菜单失败: %v", "Failed to remove context menu: %v", err)
					} else {
						v.zipCtxRegistered = zipshell.ContextMenuRegistered()
						v.status = i18n.S("已移除资源管理器右键菜单", "Removed Explorer context menu")
						c.Toast(i18n.S("已移除右键菜单", "Context menu removed"))
					}
				}
			})
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("压缩文件关联状态", "File Association Status"), i18n.S("将 zip、7z、rar、tar 等格式加入系统“打开方式”与默认应用", "Registers zip, 7z, rar, tar, and more in Windows Open With & Default Apps"), pal, func() {
			if v.zipAssocRegistered {
				pureui.PillBadge(c, i18n.S("已注册", "Registered"), pal.Success, pal.SuccessSoft)
			} else {
				pureui.PillBadge(c, i18n.S("未注册", "Not Registered"), pal.TextMuted, pal.Bg)
			}
		})
		ui.Row(c).Gap(8).Wrap().Children(func() {
			assocBtn := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(7).Gap(5).AlignItems(ui.Center).
				Label(i18n.S("加入“打开方式”列表", "Add to Open With List")).
				Tooltip(i18n.S("将 13 种压缩格式加入系统打开方式", "Add 13 archive formats to Windows Open With")).
				Background(pal.ControlBg).Border(1, winUICardBorder(pal)).Transition(pureui.HoverTransition)
			assocBtn.Children(func() {
				ui.Icon(c, pureui.IconPlus).Size(13, 13).TextColor(pal.TextSecondary)
				ui.Text(c, i18n.S("注册打开方式", "Register")).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
			})
			assocBtn.OnClick(func() {
				if !v.headless() {
					if err := zipshell.RegisterFileAssoc(); err != nil {
						v.status = i18n.F("注册压缩关联失败: %v", "Failed to register file associations: %v", err)
					} else {
						v.zipAssocRegistered = zipshell.FileAssocRegistered()
						v.status = i18n.S("已将压缩格式加入“打开方式”列表", "Added archive formats to Open With list")
						c.Toast(i18n.S("已加入打开方式列表", "Added to Open With list"))
					}
				}
			})
			pureui.IconButton(c, pureui.IconTrash, i18n.S("移除文件关联", "Remove Associations"), i18n.S("移除文件关联", "Remove file associations"), false, true, pal).OnClick(func() {
				if !v.headless() {
					if err := zipshell.UnregisterFileAssoc(); err != nil {
						v.status = i18n.F("移除压缩关联失败: %v", "Failed to remove file associations: %v", err)
					} else {
						v.zipAssocRegistered = zipshell.FileAssocRegistered()
						v.status = i18n.S("已移除压缩文件关联", "Removed archive file associations")
						c.Toast(i18n.S("已移除压缩文件关联", "Removed file associations"))
					}
				}
			})
			pureui.IconButton(c, pureui.IconExternalLink, i18n.S("打开系统默认应用设置", "Open Windows Default Apps"), i18n.S("打开系统默认应用设置", "Open Windows Default Apps"), false, false, pal).OnClick(func() {
				if !v.headless() {
					if !zipshell.FileAssocRegistered() {
						if err := zipshell.RegisterFileAssoc(); err == nil {
							v.zipAssocRegistered = zipshell.FileAssocRegistered()
						}
					}
					_ = mygo.Shell.OpenExternal(zipshell.DefaultAppsURI)
				}
			})
		})
		if v.status != "" {
			ui.Text(c, v.status).FontSize(11.5).TextColor(pal.TextMuted)
		}
	})
	v.syncDraftFromControls()
}
