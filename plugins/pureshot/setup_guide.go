//go:build windows

package pureshot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/pureshot/ocr"
)

var _ purekit.SetupGuideProvider = (*Plugin)(nil)

func formatOCRDownloadError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return i18n.S("已取消下载", "Download canceled")
	case errors.Is(err, ocr.ErrEngineReleaseNotFound):
		return i18n.S(
			"远程组件包（pureocr-engine）尚未发布，内置 Windows OCR 已可离线使用，或可导入本地 .7z 包",
			"Remote pureocr-engine release is not published yet. Built-in Windows OCR works offline, or import a local .7z bundle.",
		)
	default:
		return i18n.S("下载失败：", "Download failed: ") + err.Error()
	}
}

func formatOCRDownloadProgress(stage, source string, done, total int64) string {
	if stage == "install" {
		return i18n.S("正在解压并校验引擎…", "Extracting & verifying engine…")
	}
	if total > 0 {
		pct := done * 100 / total
		if source != "" {
			return fmt.Sprintf("%s · %.1f / %.1f MB (%d%%)", source, float64(done)/(1024*1024), float64(total)/(1024*1024), pct)
		}
		return fmt.Sprintf("%.1f / %.1f MB (%d%%)", float64(done)/(1024*1024), float64(total)/(1024*1024), pct)
	}
	if done > 0 {
		if source != "" {
			return i18n.F("%s · 已下载 %.1f MB", "%s · Downloaded %.1f MB", source, float64(done)/(1024*1024))
		}
		return i18n.F("已下载 %.1f MB", "Downloaded %.1f MB", float64(done)/(1024*1024))
	}
	if source != "" {
		return i18n.F("正在通过镜像源 (%s) 连接…", "Connecting via %s…", source)
	}
	return i18n.S("正在通过镜像加速源连接…", "Connecting via mirror…")
}

func (p *Plugin) notifyOCRDownloadChange() {
	p.ocrDlMu.Lock()
	cb := p.ocrDlOnChange
	p.ocrDlMu.Unlock()
	if cb != nil {
		cb()
	}
	if inv, ok := p.host.(purekit.SettingsInvalidator); ok && p.host != nil && !p.host.Headless() {
		inv.InvalidateSettings()
	}
}

// StartOCREngineDownload downloads and verifies the optional PP-OCRv5 enhanced engine in the background.
func (p *Plugin) StartOCREngineDownload(onChange func()) {
	if onChange != nil {
		p.ocrDlMu.Lock()
		p.ocrDlOnChange = onChange
		p.ocrDlMu.Unlock()
	}
	svc := p.OCRService()
	if p.headless() || svc == nil || svc.Manager() == nil {
		return
	}
	p.ocrDlMu.Lock()
	if p.ocrDlActive {
		p.ocrDlMu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	p.ocrDlActive = true
	p.ocrDlDone = 0
	p.ocrDlTotal = 0
	p.ocrDlSource = ""
	p.ocrDlStage = ""
	p.ocrDlErr = ""
	p.ocrDlCancel = cancel
	p.ocrDlMu.Unlock()
	p.notifyOCRDownloadChange()

	source := "auto"
	if p.host != nil {
		if s := strings.TrimSpace(p.host.HostConfig().Update.DownloadSource); s != "" {
			source = s
		}
	}

	go func() {
		var lastTick time.Time
		var lastStage, lastSource string
		err := svc.Manager().DownloadWithProgress(ctx, source, "", func(pr ocr.DownloadProgress) {
			now := time.Now()
			changedStage := pr.Stage != lastStage || pr.SourceLabel != lastSource
			if !changedStage && pr.Total > 0 && pr.Downloaded < pr.Total && now.Sub(lastTick) < 150*time.Millisecond {
				return
			}
			lastTick = now
			lastStage = pr.Stage
			lastSource = pr.SourceLabel
			p.ocrDlMu.Lock()
			p.ocrDlDone = pr.Downloaded
			p.ocrDlTotal = pr.Total
			p.ocrDlSource = pr.SourceLabel
			p.ocrDlStage = pr.Stage
			p.ocrDlMu.Unlock()
			p.notifyOCRDownloadChange()
		})
		cancel()
		p.ocrDlMu.Lock()
		p.ocrDlCancel = nil
		p.ocrDlActive = false
		if err != nil {
			p.ocrDlErr = formatOCRDownloadError(err)
		} else {
			p.ocrDlErr = ""
		}
		p.ocrDlMu.Unlock()
		p.notifyOCRDownloadChange()
	}()
}

// ImportOCREngineLocal lets the user pick a local pureocr-engine-x64.7z archive and install it offline.
func (p *Plugin) ImportOCREngineLocal(onChange func()) {
	if onChange != nil {
		p.ocrDlMu.Lock()
		p.ocrDlOnChange = onChange
		p.ocrDlMu.Unlock()
	}
	svc := p.OCRService()
	if p.headless() || svc == nil || svc.Manager() == nil {
		return
	}
	p.ocrDlMu.Lock()
	active := p.ocrDlActive
	p.ocrDlMu.Unlock()
	if active {
		return
	}

	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title: i18n.S("选择本地 PP-OCRv5 引擎包 (.7z)", "Select Local PP-OCRv5 Engine Bundle (.7z)"),
			Filters: []mygo.FileFilter{
				{Name: i18n.S("PP-OCRv5 组件包 (*.7z)", "PP-OCRv5 Bundle (*.7z)"), Extensions: []string{"7z"}},
				{Name: i18n.S("所有文件", "All Files"), Extensions: []string{"*"}},
			},
		})
		if err != nil {
			p.ocrDlMu.Lock()
			p.ocrDlErr = i18n.S("选择文件失败：", "Failed to open file: ") + err.Error()
			p.ocrDlMu.Unlock()
			p.notifyOCRDownloadChange()
			return
		}
		if len(paths) == 0 {
			return
		}
		if err := svc.Manager().ImportLocal(paths[0]); err != nil {
			p.ocrDlMu.Lock()
			p.ocrDlErr = i18n.S("导入失败：", "Import failed: ") + err.Error()
			p.ocrDlMu.Unlock()
			p.notifyOCRDownloadChange()
			return
		}
		p.ocrDlMu.Lock()
		p.ocrDlErr = ""
		p.ocrDlDone = 0
		p.ocrDlTotal = 0
		p.ocrDlSource = ""
		p.ocrDlStage = ""
		p.ocrDlMu.Unlock()
		p.notifyOCRDownloadChange()
	}()
}

// CancelOCREngineDownload aborts any active PP-OCRv5 engine download.
func (p *Plugin) CancelOCREngineDownload() {
	p.ocrDlMu.Lock()
	cancel := p.ocrDlCancel
	p.ocrDlCancel = nil
	p.ocrDlMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetupGuideItems exposes PureShot's optional PP-OCRv5 enhanced engine onboarding item.
func (p *Plugin) SetupGuideItems(onChange func()) []purekit.SetupGuideItem {
	p.ocrDlMu.Lock()
	p.ocrDlOnChange = onChange
	active := p.ocrDlActive
	done := p.ocrDlDone
	total := p.ocrDlTotal
	dlSource := p.ocrDlSource
	dlStage := p.ocrDlStage
	dlErr := p.ocrDlErr
	p.ocrDlMu.Unlock()

	svc := p.OCRService()
	installed := svc != nil && svc.EnhancedAvailable()
	headless := p.headless()

	state := purekit.SetupStateOptional
	statusText := i18n.S("未安装", "Optional")
	detail := i18n.S(
		"默认已启用 Windows 原生离线识别；安装 ~13 MB PP-OCRv5 后可显著提升中英混排、表格与代码准确率，空闲 60 秒自动释放内存。",
		"Built-in Windows OCR already works offline; add ~13 MB PP-OCRv5 for higher accuracy on CJK, tables & code (auto-unloads after 60s idle).",
	)
	var progress float64
	var progressText string
	var actions []purekit.SetupAction

	switch {
	case installed:
		state = purekit.SetupStateReady
		statusText = i18n.S("已就绪", "Ready")
		if svc != nil {
			snap := svc.Snapshot()
			detail = i18n.F("%s · 离线就绪 (%.1f MB)", "%s · Offline ready (%.1f MB)", snap.EnhancedModel, float64(snap.EnhancedDiskBytes)/(1024*1024))
		}
	case active:
		state = purekit.SetupStateBusy
		statusText = i18n.S("下载中", "Downloading")
		progressText = formatOCRDownloadProgress(dlStage, dlSource, done, total)
		if total > 0 {
			progress = float64(done) / float64(total)
			if progress > 1 {
				progress = 1
			}
		}
		actions = append(actions, purekit.SetupAction{
			ID:    "pureshot.ocr_cancel",
			Label: i18n.S("取消", "Cancel"),
			Run: func() error {
				p.CancelOCREngineDownload()
				return nil
			},
		})
	default:
		dlLabel := i18n.S("下载组件", "Download")
		if dlErr != "" {
			dlLabel = i18n.S("重试", "Retry")
		}
		actions = append(actions, purekit.SetupAction{
			ID:      "pureshot.ocr_download",
			Label:   dlLabel,
			Primary: true,
			Run: func() error {
				if headless {
					return nil
				}
				p.StartOCREngineDownload(onChange)
				return nil
			},
		})
		if dlErr != "" && !headless {
			actions = append(actions, purekit.SetupAction{
				ID:    "pureshot.ocr_import",
				Label: i18n.S("导入本地包", "Import .7z"),
				Run: func() error {
					p.ImportOCREngineLocal(onChange)
					return nil
				},
			})
		}
	}

	cfg := p.Config()
	defSaveFolder := config.DefaultSaveFolder()
	curSaveFolder := strings.TrimSpace(cfg.Capture.SaveFolder)
	if curSaveFolder == "" {
		curSaveFolder = defSaveFolder
	}
	savePathState := purekit.SetupStateReady
	savePathStatus := i18n.S("默认", "Default")
	if curSaveFolder != defSaveFolder {
		savePathStatus = i18n.S("自定义", "Custom")
	}

	return []purekit.SetupGuideItem{
		{
			ID:          "pureshot.save_folder",
			PluginID:    PluginID,
			ModuleName:  "PureShot",
			Category:    purekit.SetupCategoryPaths,
			Order:       10,
			Icon:        pureui.IconCrop,
			Title:       i18n.S("截图与贴图", "Screenshots & Pins"),
			Summary:     i18n.S("截图与贴图默认保存目录", "Default folder for saved screenshots and pins"),
			Detail:      i18n.S("点击保存完成通知可直接打开图片或所在目录", "Click any completion toast to open the image or folder"),
			State:       savePathState,
			StatusText:  savePathStatus,
			SettingsTab: PluginID,
			PathConfig: &purekit.SetupPathConfig{
				Current:     curSaveFolder,
				Default:     defSaveFolder,
				Placeholder: defSaveFolder,
				DialogTitle: i18n.S("选择截图默认保存目录", "Select Default Screenshot Folder"),
				AllowEmpty:  false,
				Apply: func(dir string) error {
					next := p.Config()
					next.Capture.SaveFolder = strings.TrimSpace(dir)
					return p.ApplyConfig(next)
				},
			},
		},
		{
			ID:           "pureshot.ocr",
			PluginID:     PluginID,
			ModuleName:   "PureShot",
			Category:     purekit.SetupCategoryComponents,
			Order:        10,
			Icon:         pureui.IconScanText,
			Title:        i18n.S("OCR 增强识别", "Enhanced OCR"),
			Summary:      i18n.S("离线精准识别中英文与代码（约 13 MB）", "Offline PP-OCRv5 for CJK & code (~13 MB)"),
			Detail:       detail,
			State:        state,
			StatusText:   statusText,
			Progress:     progress,
			ProgressText: progressText,
			ErrorText:    dlErr,
			SettingsTab:  PluginID,
			Actions:      actions,
		},
	}
}
