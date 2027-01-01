package pureedit

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

type settingsTabView struct {
	plugin *Plugin
	host   purekit.Host

	saved config.PureEditConfig
	draft config.PureEditConfig

	ctxMenuRegistered bool
	ctxMenuMsg        string
}

func newSettingsTabView(p *Plugin, host purekit.Host) *settingsTabView {
	v := &settingsTabView{
		plugin:            p,
		host:              host,
		ctxMenuRegistered: IsContextMenuRegistered(),
	}
	v.syncFrom(p.Config())
	return v
}

func (v *settingsTabView) syncFrom(cfg config.PureEditConfig) {
	cfg.Normalize()
	v.saved = cfg.Clone()
	v.draft = cfg.Clone()
}

func (v *settingsTabView) Dirty() bool {
	c := v.draft.Clone()
	c.Normalize()
	s := v.saved.Clone()
	s.Normalize()
	return !c.Equal(s)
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
	v.draft = config.DefaultPureEditConfig()
	v.saved = v.plugin.Config()
}

func (v *settingsTabView) invalidate() {
	if inv, ok := v.host.(purekit.SettingsInvalidator); ok {
		inv.InvalidateSettings()
	}
}

func (v *settingsTabView) Render(c *ui.Context, pal pureui.Palette) {
	ui.Column(c).FillWidth().Gap(14).Children(func() {
		pureui.SettingCardTip(c, i18n.S("编辑体验", "Editing"), i18n.S("控制字体、缩进、换行与行号默认状态", "Default font, indentation, wrap, and gutter settings"), pal, func() {
			pureui.SettingRowTip(c, i18n.S("字号", "Font size"), i18n.S("编辑器默认字号（支持 Ctrl+加减号临时缩放）", "Default editor font size (use Ctrl+=/- to zoom temporarily)"), pal, func() {
				if ui.Button(c, "-").Size(28, 26).Clicked() && v.draft.FontSize > 10 {
					v.draft.FontSize -= 0.5
					v.invalidate()
				}
				ui.Text(c, fmt.Sprintf("%.1f px", v.draft.FontSize)).FontSize(12).TextColor(pal.Text).Width(56).TextAlign(ui.Center)
				if ui.Button(c, "+").Size(28, 26).Clicked() && v.draft.FontSize < 28 {
					v.draft.FontSize += 0.5
					v.invalidate()
				}
			})
			pureui.SettingRowTip(c, i18n.S("缩进宽度", "Tab size"), i18n.S("Tab 与自动缩进占用的列数", "Columns per tab and indent level"), pal, func() {
				idx := 1
				opts := []int{2, 4, 8}
				for i, n := range opts {
					if v.draft.TabSize == n {
						idx = i
					}
				}
				prev := idx
				ui.Segmented(c, &idx, "2", "4", "8").Label(i18n.S("缩进宽度", "Tab size"))
				if idx != prev {
					v.draft.TabSize = opts[idx]
					v.invalidate()
				}
			})
			pureui.SettingRowTip(c, i18n.S("使用空格缩进", "Use spaces"), i18n.S("关闭时插入制表符 Tab", "Insert tab characters when off"), pal, func() {
				ui.Switch(c, &v.draft.UseSpaces).Label(i18n.S("使用空格缩进", "Use spaces"))
			})
			pureui.SettingRowTip(c, i18n.S("自动换行", "Word wrap"), i18n.S("长行自动按窗口宽度折行显示", "Wrap long lines at editor width"), pal, func() {
				ui.Switch(c, &v.draft.SoftWrap).Label(i18n.S("自动换行", "Word wrap"))
			})
			pureui.SettingRowTip(c, i18n.S("显示行号", "Line numbers"), i18n.S("在左侧槽显示绝对行号", "Show absolute line numbers in gutter"), pal, func() {
				ui.Switch(c, &v.draft.LineNumbers).Label(i18n.S("显示行号", "Line numbers"))
			})
			pureui.SettingRowTip(c, i18n.S("显示空白符", "Show whitespace"), i18n.S("始终显示空格点与制表符箭头", "Always render spaces and tabs"), pal, func() {
				ui.Switch(c, &v.draft.ShowWhitespace).Label(i18n.S("显示空白符", "Show whitespace"))
			})
		})

		pureui.SettingCardTip(c, i18n.S("Markdown 与草稿", "Markdown & Session"), i18n.S("新打开 Markdown 的默认视图及关闭后自动恢复未保存内容", "Default Markdown mode and Notepad++-style session restore"), pal, func() {
			pureui.SettingBlockTip(c, i18n.S("默认 Markdown 模式", "Default Markdown mode"), i18n.S("打开 .md 文件时默认使用的模式；专注模式类似 Typora 即输即渲染", "Initial view for .md files; Focus mode renders live like Typora"), pal, func() {
				modes := []string{"source", "split", "preview", "focus"}
				idx := 1
				for i, m := range modes {
					if v.draft.DefaultMarkdownMode == m {
						idx = i
					}
				}
				prev := idx
				ui.Segmented(
					c,
					&idx,
					i18n.S("源码", "Source"),
					i18n.S("分栏", "Split"),
					i18n.S("预览", "Preview"),
					i18n.S("专注", "Focus"),
				).Label(i18n.S("默认 Markdown 模式", "Default Markdown mode"))
				if idx != prev {
					v.draft.DefaultMarkdownMode = modes[idx]
					v.invalidate()
				}
			})
			pureui.SettingRowTip(c, i18n.S("自动恢复标签与草稿", "Restore session & drafts"), i18n.S("关闭窗口无需逐一确认保存，下次启动自动还原全部标签与未保存内容", "Close without save prompts and restore all tabs & drafts on reopen"), pal, func() {
				ui.Switch(c, &v.draft.RestoreSession).Label(i18n.S("自动恢复标签与草稿", "Restore session & drafts"))
			})
		})

		pureui.SettingCardTip(c, i18n.S("编码与系统集成", "Encoding & Integration"), i18n.S("新建文件的默认编码、换行符与资源管理器右键菜单", "Default encoding, EOL, and Explorer context menu"), pal, func() {
			pureui.SettingRowTip(c, i18n.S("默认编码", "Default encoding"), i18n.S("新建文件保存时使用的字符编码", "Encoding used when saving new files"), pal, func() {
				encs := []string{"utf-8", "utf-8-bom", "gb18030", "utf-16le"}
				labels := []string{"UTF-8", "UTF-8 BOM", "GB18030", "UTF-16 LE"}
				idx := 0
				for i, e := range encs {
					if v.draft.DefaultEncoding == e {
						idx = i
					}
				}
				prev := idx
				ui.Segmented(c, &idx, labels...).Label(i18n.S("默认编码", "Default encoding"))
				if idx != prev {
					v.draft.DefaultEncoding = encs[idx]
					v.invalidate()
				}
			})
			pureui.SettingRowTip(c, i18n.S("默认换行符", "Default line ending"), i18n.S("新建文件默认使用 CRLF（Windows）或 LF", "Line ending for new files"), pal, func() {
				idx := 0
				if v.draft.DefaultEOL == "lf" {
					idx = 1
				}
				prev := idx
				ui.Segmented(c, &idx, "CRLF", "LF").Label(i18n.S("默认换行符", "Default line ending"))
				if idx != prev {
					if idx == 1 {
						v.draft.DefaultEOL = "lf"
					} else {
						v.draft.DefaultEOL = "crlf"
					}
					v.invalidate()
				}
			})
			pureui.SettingRowTip(c, i18n.S("右键菜单「用 PureEdit 打开」", "Explorer context menu"), i18n.S("仅写入当前用户注册表（HKCU），无需管理员权限", "Registers under HKCU without administrator rights"), pal, func() {
				on := v.ctxMenuRegistered
				prev := on
				ui.Switch(c, &on).Label(i18n.S("右键菜单「用 PureEdit 打开」", "Explorer context menu"))
				if on != prev {
					var err error
					if on {
						err = RegisterContextMenu()
					} else {
						err = UnregisterContextMenu()
					}
					if err != nil {
						v.ctxMenuMsg = err.Error()
					} else {
						v.ctxMenuRegistered = on
						v.ctxMenuMsg = ""
					}
					v.invalidate()
				}
			})
			if v.ctxMenuMsg != "" {
				ui.Text(c, v.ctxMenuMsg).FontSize(11).TextColor(pal.Danger)
			}
		})
	})
}
