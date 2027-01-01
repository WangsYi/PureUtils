package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"

	"pureutils/internal/host"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

func main() {
	debug.SetGCPercent(50)
	args := os.Args[1:]
	if core.HasHelp(args) {
		i18n.SetPreference(i18n.PrefAuto)
		fmt.Println(i18n.S(
			"PureUtils — PureShot 截图贴图 / PureRecord 录屏转码 / PureClip 剪贴板历史 / PureImage 看图 / PureVideo 视频 / PureZip 压缩管理 / PureMonitor 系统监控 / PureFind 极速搜索 / PureTune 系统优化 / PureEdit 文本编辑",
			"PureUtils — PureShot Capture / PureRecord Recorder / PureClip Clipboard / PureImage Viewer / PureVideo Player / PureZip Archive / PureMonitor Monitor / PureFind Search / PureTune Optimizer / PureEdit Editor",
		))
		fmt.Println(i18n.S(
			"用法: PureUtils [命令 | 图片或视频路径 | 压缩文件路径 | 目录路径]",
			"Usage: PureUtils [command | image/video path | archive path | folder path]",
		))
		fmt.Println(i18n.S("命令:", "Commands:"))
		for _, v := range core.Verbs {
			fmt.Printf("  %-22s %s\n", v.Arg, v.LocalizedDescription())
		}
		fmt.Printf("  %-22s %s\n", "--background", i18n.S("仅在后台托盘驻留，不主动打开窗口", "Stay in system tray without opening a window"))
		return
	}
	if handled, code := host.RunMonitorHelper(args); handled {
		os.Exit(code)
	}
	if handled, code := host.RunFindHelper(args); handled {
		os.Exit(code)
	}
	if handled, code := host.RunTuneHelper(args); handled {
		os.Exit(code)
	}
	var waitPID uint32
	waitPID, args = core.StripWaitPID(args)
	if waitPID != 0 {
		platform.WaitProcessExit(waitPID, 8*time.Second)
	}
	req := core.ParseArgs(args)

	// Forward arguments to an existing resident instance before loading config,
	// logs, or initializing UI state so Explorer file launches feel instant.
	appName := "PureUtils"
	if inst := strings.TrimSpace(os.Getenv("PUREUTILS_INSTANCE_ID")); inst != "" {
		appName = "PureUtils-" + inst
	}
	mygo.App.SetName(appName)
	mygo.App.SetVersion(core.AppVersion)
	mygo.App.SetLanguages("en", "zh-Hans")

	singleLock, acquired, lockErr := platform.AcquireSingleInstanceLock(appName, args)
	if lockErr == nil && !acquired {
		if req.COMServer {
			if paths, ok := platform.ServeShellDropTargetOnce(platform.PureImageDropTargetCLSID, 5*time.Second); ok && len(paths) > 0 {
				_ = platform.ForwardSingleInstanceArgs(appName, append([]string{"--view"}, paths...))
			}
		}
		return
	}
	if singleLock != nil {
		defer singleLock.Close()
	}

	gpuInfo, softRender := platform.ConfigureSoftwareRendererIfNeeded()

	i18n.SetPreference(i18n.PrefAuto)
	paths := core.ResolvePaths()
	if err := paths.Ensure(); err != nil {
		fmt.Fprintln(os.Stderr, i18n.S("无法创建数据目录:", "Failed to create data directory:"), err)
		os.Exit(1)
	}
	_, crashErr := core.SetupCrashOutput(paths.Logs)
	cfgMgr := config.Load(paths.Settings)
	hc := cfgMgr.Host()
	lang := i18n.SetPreference(hc.Appearance.Language)
	logger, err := core.OpenLogger(paths.Logs, hc.Advanced.VerboseLogging)
	if err != nil {
		fmt.Fprintln(os.Stderr, i18n.S("无法打开日志:", "Failed to open log file:"), err)
		os.Exit(1)
	}
	if crashErr != nil {
		logger.Warnf("初始化崩溃日志失败: %v", crashErr)
	}
	renderMode := "gpu"
	if softRender {
		renderMode = "software"
	}
	logger.Infof("图形适配器: %s (vendor=0x%04X device=0x%04X vram=%dMB flags=0x%X), 渲染模式=%s",
		gpuInfo.Description, gpuInfo.VendorID, gpuInfo.DeviceID, gpuInfo.DedicatedVideoMemory/(1024*1024), gpuInfo.Flags, renderMode)

	exeDir := "."
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	modules := core.LoadModuleConfig(exeDir, host.ViewerCompiled())

	mygo.App.SetLocale(i18n.MyGoLocale(lang))
	mygo.Theme.SetSource(mygo.ThemeSource(hc.ThemeSource()))

	a, err := host.NewAppWithModules(paths, cfgMgr, modules, logger)
	if err != nil {
		logger.Errorf("启动失败: %v", err)
		logger.Close()
		fmt.Fprintln(os.Stderr, i18n.S("启动失败:", "Failed to start:"), err)
		os.Exit(1)
	}

	mygo.App.OnWindowAllClosed(func() {
		if !a.ShouldStayInTray() {
			mygo.App.Quit()
		}
	})
	mygo.App.OnBeforeQuit(func(_ *mygo.QuitEvent) {
		if singleLock != nil {
			singleLock.Close()
		}
		a.Shutdown()
	})
	mygo.App.WhenReady(func() {
		a.Start(args)
		if singleLock != nil {
			singleLock.SetHandler(func(secondArgs []string) {
				mygo.RunOnMain(func() {
					a.HandleArgs(secondArgs)
				})
			})
		}
	})

	if err := mygo.App.Run(); err != nil {
		logger.Errorf("事件循环退出: %v", err)
		log.Fatal(err)
	}
}
