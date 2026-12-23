//go:build windows

package purerecord

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purerecord/engine"
)

type settingsTabView struct {
	plugin *Plugin
	host   purekit.Host

	saved config.PureRecordConfig
	draft config.PureRecordConfig

	engineDownloading bool
	engineProbing     bool
	lastProbeFF       string
	engineMsg         string
	status            string
}

func newSettingsTabView(p *Plugin, host purekit.Host) *settingsTabView {
	v := &settingsTabView{
		plugin: p,
		host:   host,
	}
	v.syncFrom(p.Config())
	return v
}

func (v *settingsTabView) headless() bool {
	return v.host == nil || v.host.Headless()
}

func (v *settingsTabView) syncFrom(cfg config.PureRecordConfig) {
	cfg.Normalize()
	v.saved = cfg
	v.draft = cfg
}

func (v *settingsTabView) candidate() config.PureRecordConfig {
	cand := v.draft
	cand.Normalize()
	return cand
}

func (v *settingsTabView) Dirty() bool {
	return v.candidate() != v.saved
}

func (v *settingsTabView) Validate() error { return nil }

func (v *settingsTabView) Save() error {
	cand := v.candidate()
	if err := v.plugin.ApplyConfig(cand); err != nil {
		return err
	}
	v.syncFrom(v.plugin.Config())
	return nil
}

func (v *settingsTabView) ResetDefaults() {
	v.draft = config.DefaultPureRecordConfig()
}

func (v *settingsTabView) downloadEngine() {
	if v.headless() || v.host == nil || v.engineDownloading {
		return
	}
	v.engineDownloading = true
	v.engineMsg = i18n.S("正在下载 purerecord_engine.dll…", "Downloading purerecord_engine.dll…")
	pluginDir := v.host.Paths().PluginDir(PluginID)
	src := v.host.HostConfig().Update.DownloadSource
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		mgr := engine.NewEngineManager(pluginDir)
		err := mgr.Download(ctx, src, "")
		mygo.RunOnMain(func() {
			v.engineDownloading = false
			if err != nil {
				v.engineMsg = i18n.S("下载失败: ", "Download failed: ") + err.Error()
				return
			}
			engine.SetEnginePluginDir(pluginDir)
			v.engineMsg = i18n.S("录屏引擎下载完成并已激活", "Recorder engine downloaded and active")
		})
	}()
}

func (v *settingsTabView) Render(c *ui.Context, pal pureui.Palette) {
	ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(10).AlignItems(ui.Center).
		Background(pal.WarningSoft).Border(1, pal.Warning.Alpha(0.32)).Children(func() {
		pureui.PillBadge(c, i18n.S("测试", "Beta"), pal.Warning, pal.WarningSoft)
		ui.Text(c, i18n.S("测试阶段，部分场景仍在完善中", "Beta — compatibility is still evolving")).
			FontSize(11.5).TextColor(pal.TextSecondary).Grow(1).MinWidth(0).
			Tooltip(i18n.S("录屏功能当前处于测试阶段，部分场景与编码适配仍在持续完善中。", "Screen recording is currently in beta; capture and encoding compatibility are still being refined."))
	})

	pureui.SettingCardTip(c, i18n.S("默认微信预置与导出路径", "Default WeChat Preset & Save Path"), i18n.S("支持区域、窗口、全屏与游戏零注入录制；录完自动适配体积并写入剪贴板，去微信按 Ctrl+V 直接发送", "Record regions, windows, displays, or games; auto-convert to WeChat limits and copy file path"), pal, func() {
		pureui.SettingBlock(c, i18n.S("默认导出预置", "Default Export Preset"), "", pal, func() {
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				for _, p := range engine.AllPresets() {
					pID := p.ID
					selected := v.draft.DefaultPreset == pID
					btn := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(8).Center().Label(p.Title()).Tooltip(p.Summary())
					if selected {
						btn.Background(pal.AccentSoft).Border(1, pal.Accent)
					} else if btn.Hovered() {
						btn.Background(pal.CardHover).Border(1, pal.Border)
					} else {
						btn.Background(pal.CardBg).Border(1, pal.Border)
					}
					fg := pal.Text
					if selected {
						fg = pal.AccentHover
					}
					btn.Children(func() {
						ui.Text(c, p.Title()).FontSize(11.5).FontWeight(500).SingleLine().TextColor(fg)
					})
					btn.OnClick(func() {
						v.draft.DefaultPreset = pID
					})
				}
			})
		})
		ui.Divider(c)
		ui.Column(c).Gap(6).Children(func() {
			ui.Text(c, i18n.S("录屏保存目录", "Recording Save Folder")).FontSize(13).FontWeight(500).TextColor(pal.Text)
			ui.Row(c).Gap(8).Children(func() {
				ui.TextInput(c, &v.draft.SaveFolder).Grow(1).MinWidth(0).Label(i18n.S("录屏保存目录", "Recording Save Folder")).Border(0, ui.Transparent).FocusRing(false)
				pureui.IconButton(c, pureui.IconFolder, i18n.S("浏览…", "Browse…"), i18n.S("选择录屏保存目录", "Select recording save folder"), false, false, pal).Shrink(0).OnClick(func() {
					if v.headless() {
						return
					}
					go func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Title:       i18n.S("选择录屏保存目录", "Select Recording Save Folder"),
							Directory:   true,
							DefaultPath: v.draft.SaveFolder,
						})
						mygo.RunOnMain(func() {
							if err != nil {
								v.status = i18n.S("选择目录失败: ", "Failed to select folder: ") + err.Error()
							} else if len(paths) > 0 {
								v.draft.SaveFolder = paths[0]
							}
						})
					}()
				})
				if !v.headless() {
					pureui.IconButton(c, pureui.IconExternalLink, i18n.S("打开目录", "Open Folder"), i18n.S("打开录屏保存目录", "Open recording save folder"), false, false, pal).Shrink(0).OnClick(func() {
						folder := strings.TrimSpace(v.draft.SaveFolder)
						if folder == "" {
							folder = config.DefaultRecordFolder()
						}
						_ = mygo.Shell.OpenPath(folder)
					})
				}
			})
		})
		ui.Divider(c)
		ui.Column(c).Gap(6).Children(func() {
			ui.Text(c, i18n.S("录屏文件名模板", "Filename Template")).FontSize(13).FontWeight(500).TextColor(pal.Text)
			ui.TextInput(c, &v.draft.FileNamePattern).Label(i18n.S("录屏文件名模板", "Filename Template")).Border(0, ui.Transparent).FocusRing(false)
		})
	})

	pureui.SettingCard(c, i18n.S("录制、音频与取景框行为", "Capture, Audio & Border Options"), "", pal, func() {
		pureui.SettingRowTip(c, i18n.S("显示红色录制边界框", "Show Recording Border Frame"), i18n.S("区域与窗口录制时在屏幕边缘显示穿透提示框（已排除录屏捕获，不会录进视频）", "Shows click-through outline around region/window (excluded from capture)"), pal, func() {
			ui.Switch(c, &v.draft.ShowRecordingBorder).Label(i18n.S("开关：显示红色录制边界框", "Toggle: Recording border"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("录制系统声音", "Record System Audio"), "", pal, func() {
			ui.Switch(c, &v.draft.RecordSystemAudio).Label(i18n.S("开关：录制系统声音", "Toggle: Record system audio"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("录制麦克风", "Record Microphone"), "", pal, func() {
			ui.Switch(c, &v.draft.RecordMicAudio).Label(i18n.S("开关：录制麦克风", "Toggle: Record mic"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("游戏/窗口模式隔离进程音频", "Isolate Window/Game Process Audio"), i18n.S("过滤浏览器、语音软件与背景音乐，仅录目标进程声音 (Win10 21H2 / Win11)", "Capture only the target process audio stream when supported"), pal, func() {
			ui.Switch(c, &v.draft.GameProcessAudioOnly).Label(i18n.S("开关：隔离进程音频", "Toggle: Process audio isolation"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("录屏包含鼠标指针", "Include Mouse Cursor"), "", pal, func() {
			ui.Switch(c, &v.draft.IncludeCursor).Label(i18n.S("开关：录屏包含鼠标指针", "Toggle: Include cursor"))
		})
		ui.Divider(c)
		pureui.SettingRowTip(c, i18n.S("录完自动复制文件到剪贴板", "Auto-Copy File to Clipboard"), i18n.S("转码后写入系统文件剪贴板，在微信窗口直接按 Ctrl+V 发送", "Copies exported MP4/GIF path onto clipboard for Ctrl+V in WeChat"), pal, func() {
			ui.Switch(c, &v.draft.AutoCopyFile).Label(i18n.S("开关：自动复制文件到剪贴板", "Toggle: Auto-copy file"))
		})
		ui.Divider(c)
		pureui.SettingRow(c, i18n.S("优先使用硬件编码器 (Media Foundation)", "Prefer Hardware H.264 Encoder"), "", pal, func() {
			ui.Switch(c, &v.draft.PreferHardwareEnc).Label(i18n.S("开关：优先硬件编码", "Toggle: Hardware encoding"))
		})
	})

	pureui.SettingCardTip(c, i18n.S("录屏转码原生引擎", "Native Recorder Engine"), i18n.S("内置原生引擎 purerecord_engine.dll 包含 WGC 窗口抗遮挡捕获、WASAPI 内录与静态 x264/GIF 编码器；也可指定外部 ffmpeg.exe 路径兜底", "purerecord_engine.dll provides WGC window capture, WASAPI audio, and static x264/GIF; external ffmpeg.exe works as fallback"), pal, func() {
		var engName string
		var isNative, hasEng, probing bool
		if loaded, caps := engine.EngineLoadedFast(); loaded {
			engName = engine.FormatNativeEngineName(caps)
			isNative = true
			hasEng = true
			v.engineProbing = false
		} else if engine.HasEngineDLLFile() {
			engName = i18n.S("原生引擎已安装 (purerecord_engine.dll，按需加载)", "Native engine installed (purerecord_engine.dll, loads on demand)")
			isNative = true
			hasEng = true
			v.engineProbing = false
		} else {
			engName, isNative, hasEng, probing = engine.EngineSummaryFast(v.draft.ExternalFFmpegPath)
			if probing && !v.headless() && (!v.engineProbing || v.lastProbeFF != v.draft.ExternalFFmpegPath) {
				v.engineProbing = true
				v.lastProbeFF = v.draft.ExternalFFmpegPath
				ff := v.draft.ExternalFFmpegPath
				engine.WarmupBackendAsync(ff, func(engine.Backend) {
					mygo.RunOnMain(func() {
						v.engineProbing = false
						c.Invalidate()
					})
				})
			} else if !probing {
				v.engineProbing = false
			}
		}
		engStatus := i18n.S("未安装（请点击下载原生引擎，或安装 ffmpeg.exe）", "Not installed (download native engine or install ffmpeg.exe)")
		if probing {
			engStatus = i18n.S("检测引擎中…", "Checking engine…")
		} else if hasEng {
			engStatus = engName
		}
		pureui.SettingRowTip(c, i18n.S("当前引擎状态", "Active Engine Status"), engStatus, pal, func() {
			switch {
			case probing:
				pureui.PillBadge(c, i18n.S("检测中…", "Checking…"), pal.Accent, pal.AccentSoft)
			case !isNative:
				if v.engineDownloading {
					pureui.PillBadge(c, i18n.S("下载中…", "Downloading…"), pal.Accent, pal.AccentSoft)
				} else {
					pureui.IconButton(c, pureui.IconDownload, i18n.S("下载原生引擎", "Download Engine"), i18n.S("下载原生录屏引擎 purerecord_engine.dll", "Download native recorder engine"), false, false, pal).Shrink(0).OnClick(v.downloadEngine)
				}
			default:
				pureui.PillBadge(c, i18n.S("已就绪", "Ready"), pal.Success, pal.SuccessSoft)
			}
		})
		ui.Divider(c)
		ui.Column(c).Gap(6).Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.S("外部 FFmpeg 路径", "External FFmpeg Path")).FontSize(12.5).FontWeight(500).TextColor(pal.Text)
				pureui.InfoTip(c, i18n.S("可选；留空则自动探测 PATH 中的 ffmpeg.exe", "Optional; leave blank to auto-detect ffmpeg.exe in PATH"), pal)
			})
			ui.TextInput(c, &v.draft.ExternalFFmpegPath).Placeholder(i18n.S("自动探测", "Auto-detect")).Label(i18n.S("外部 FFmpeg 路径", "External FFmpeg Path")).Border(0, ui.Transparent).FocusRing(false)
		})
		if v.engineMsg != "" {
			ui.Text(c, v.engineMsg).FontSize(11).TextColor(pal.TextMuted)
		}
		if v.status != "" {
			ui.Text(c, v.status).FontSize(11).TextColor(pal.TextMuted)
		}
	})
}
