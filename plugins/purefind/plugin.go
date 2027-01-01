//go:build windows

package purefind

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/windows"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purefind/engine"
	"pureutils/plugins/purefind/usn"
)

// PluginID is the stable identifier of the PureFind global search plugin.
const PluginID = "purefind"

//go:embed find.png
var findIconPNG []byte

var (
	findHelperSeq      atomic.Uint64
	modShell32Find     = windows.NewLazySystemDLL("shell32.dll")
	procShellExecFindW = modShell32Find.NewProc("ShellExecuteW")
)

// Plugin implements PureUtils' self-built NTFS MFT/USN + user-mode instant global search module.
type Plugin struct {
	mu      sync.RWMutex
	host    purekit.Host
	cfg     config.PureFindConfig
	eng     *engine.Manager
	engOpts *engine.Options // optional override used in tests
	view    *searchView
	win     *mygo.Window

	onSearchClosed func()
	openHook       func(path string) // optional override in tests

	idleMu    sync.Mutex
	idleTimer *time.Timer

	usnOpMu     sync.Mutex
	usnOpBusy   bool
	usnOpStatus string
	usnOpErr    string

	metaInvalidatePending atomic.Bool
	indexRefreshPending   atomic.Bool
}

// NewPlugin constructs an uninitialized PureFind plugin instance.
func NewPlugin() *Plugin {
	return &Plugin{}
}

func (p *Plugin) ID() string { return PluginID }

func (p *Plugin) Info() purekit.PluginInfo {
	return purekit.PluginInfo{
		ID:          PluginID,
		Name:        "PureFind",
		Description: i18n.S("全盘文件与应用极速搜索（NTFS USN 引擎、拼音检索与桌面预览联动）", "Instant global file & app search with NTFS USN indexing, Pinyin matching, and suite integration"),
		Version:     core.AppVersion,
		ModuleID:    core.ModuleFind,
		IconPNG:     findIconPNG,
	}
}

// SetEngineOptionsForTest injects isolated engine options (e.g. mock VolumeSource or temp folders) before Init.
func (p *Plugin) SetEngineOptionsForTest(opts engine.Options) {
	p.mu.Lock()
	cp := opts
	p.engOpts = &cp
	p.mu.Unlock()
}

func (p *Plugin) Init(host purekit.Host) error {
	if host == nil {
		return errors.New("purefind: nil host")
	}
	cfg := config.LoadPureFind(host.Config(PluginID))

	p.mu.Lock()
	p.host = host
	p.cfg = cfg
	override := p.engOpts
	p.mu.Unlock()

	opts := p.buildEngineOptions(host, cfg, override)
	mgr := engine.NewManager(opts)

	p.mu.Lock()
	p.eng = mgr
	p.mu.Unlock()
	return nil
}

func (p *Plugin) buildEngineOptions(host purekit.Host, cfg config.PureFindConfig, override *engine.Options) engine.Options {
	opts := engine.Options{
		SnapshotPath:    filepath.Join(host.Paths().PluginDir(PluginID), "index.bin"),
		EnableNTFS:      cfg.EnableNTFS,
		Volumes:         append([]string(nil), cfg.IncludeVolumes...),
		ExtraFolders:    append([]string(nil), cfg.ExtraFolders...),
		ExcludePatterns: append([]string(nil), cfg.ExcludePatterns...),
		EnablePinyin:    cfg.EnablePinyin,
		OnChanged:       p.onIndexUpdated,
		OnMetaUpdated:   p.onMetaUpdated,
	}
	if host.Headless() {
		opts.DisableDefaultUserRoots = true
		opts.EnableNTFS = false
	}
	if override != nil {
		if override.SourceOverride != nil {
			opts.SourceOverride = override.SourceOverride
			opts.EnableNTFS = override.EnableNTFS
		}
		if override.SnapshotPath != "" {
			opts.SnapshotPath = override.SnapshotPath
		}
		if override.PipeName != "" {
			opts.PipeName = override.PipeName
		}
		if override.USNPollInterval > 0 {
			opts.USNPollInterval = override.USNPollInterval
		}
		if len(override.ExtraFolders) > 0 {
			opts.ExtraFolders = append([]string(nil), override.ExtraFolders...)
		}
		if override.DisableDefaultUserRoots {
			opts.DisableDefaultUserRoots = true
		}
	}
	return opts
}

func (p *Plugin) Start() error {
	p.mu.RLock()
	eng := p.eng
	p.mu.RUnlock()
	if eng != nil {
		return eng.Start()
	}
	return nil
}

func (p *Plugin) Stop() error {
	p.cancelIdleWindowRelease()
	p.mu.Lock()
	eng := p.eng
	view := p.view
	win := p.win
	p.view = nil
	p.win = nil
	p.mu.Unlock()

	if view != nil {
		view.close()
	}
	if win != nil && !p.headless() {
		mygo.RunOnMain(func() {
			if !win.IsDestroyed() {
				win.Close()
			}
		})
	}
	if eng != nil {
		eng.Stop()
	}
	return nil
}

func (p *Plugin) headless() bool {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h == nil || h.Headless()
}

// Config returns a copy of the active PureFind configuration.
func (p *Plugin) Config() config.PureFindConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cfg.Clone()
}

// ApplyConfig persists next configuration, updates running engine options, and refreshes open views.
func (p *Plugin) ApplyConfig(next config.PureFindConfig) error {
	next.Normalize()
	p.mu.Lock()
	h := p.host
	eng := p.eng
	override := p.engOpts
	p.cfg = next.Clone()
	p.mu.Unlock()

	if h != nil {
		if err := config.SavePureFind(h.Config(PluginID), next); err != nil {
			return err
		}
		if eng != nil {
			eng.ApplyOptions(p.buildEngineOptions(h, next, override))
		}
		p.invalidateSearchWindow()
	}
	return nil
}

// Stats returns live index statistics from the Flat Arena manager.
func (p *Plugin) Stats() engine.Stats {
	p.mu.RLock()
	eng := p.eng
	p.mu.RUnlock()
	if eng == nil {
		return engine.Stats{Mode: engine.ModeUserFallback}
	}
	return eng.Stats()
}

// Search executes a query against the live index.
func (p *Plugin) Search(ctx context.Context, req engine.SearchRequest) engine.SearchResponse {
	p.mu.RLock()
	eng := p.eng
	p.mu.RUnlock()
	if eng == nil {
		return engine.SearchResponse{}
	}
	return eng.Search(ctx, req)
}

// LookupRowMeta fetches or schedules lazy file size & mtime metadata for a result row.
func (p *Plugin) LookupRowMeta(path string) (engine.FileMeta, bool) {
	p.mu.RLock()
	eng := p.eng
	p.mu.RUnlock()
	if eng == nil {
		return engine.FileMeta{}, false
	}
	return eng.LookupRowMeta(path)
}

// Reindex triggers a full index refresh on the active backend.
func (p *Plugin) Reindex() {
	p.mu.RLock()
	eng := p.eng
	p.mu.RUnlock()
	if eng != nil {
		eng.TriggerReindex()
	}
}

func (p *Plugin) onMetaUpdated() {
	p.mu.RLock()
	win := p.win
	headless := p.host == nil || p.host.Headless()
	p.mu.RUnlock()
	if headless || win == nil || win.IsDestroyed() || !win.IsVisible() {
		return
	}
	if !p.metaInvalidatePending.CompareAndSwap(false, true) {
		return
	}
	mygo.RunOnMain(func() {
		p.metaInvalidatePending.Store(false)
		if !win.IsDestroyed() && win.IsVisible() {
			win.Invalidate()
		}
	})
}

func (p *Plugin) onIndexUpdated() {
	p.mu.RLock()
	v := p.view
	win := p.win
	headless := p.host == nil || p.host.Headless()
	p.mu.RUnlock()
	if v == nil || v.closed || headless {
		return
	}
	if win == nil || win.IsDestroyed() || !win.IsVisible() {
		return
	}
	if !p.indexRefreshPending.CompareAndSwap(false, true) {
		return
	}
	mygo.RunOnMain(func() {
		p.indexRefreshPending.Store(false)
		if !v.closed && !win.IsDestroyed() && win.IsVisible() {
			v.refreshFromEngine()
		}
	})
}

func (p *Plugin) invalidateSearchWindow() {
	p.mu.RLock()
	v := p.view
	win := p.win
	headless := p.host == nil || p.host.Headless()
	p.mu.RUnlock()
	if headless {
		return
	}
	if win != nil || v != nil {
		mygo.RunOnMain(func() {
			if win != nil && !win.IsDestroyed() {
				win.Invalidate()
			}
		})
	}
}

func (p *Plugin) openFindShortcut() string {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return "Alt+F"
	}
	return strings.TrimSpace(h.HostConfig().Hotkeys.OpenFind)
}

func (p *Plugin) Features() []purekit.Feature {
	shortcut := p.openFindShortcut()
	return []purekit.Feature{
		{
			ID:       "purefind.open",
			PluginID: PluginID,
			Title:    i18n.S("PureFind 极速文件搜索", "PureFind Instant File Search"),
			Subtitle: i18n.S("秒搜全盘文件、文件夹与已安装应用", "Search files, folders, and apps instantaneously"),
			Keywords: []string{"find", "search", "everything", "files", "app", "搜索", "查找", "文件", "应用", "全盘"},
			Command:  core.CmdOpenFind,
			Shortcut: shortcut,
			Badge:    "PureFind",
			Icon:     pureui.IconSearch,
			Run: func(_ context.Context, in purekit.ActionInput) error {
				q := strings.TrimSpace(in.Query)
				if strings.HasPrefix(strings.ToLower(q), "f ") || strings.HasPrefix(strings.ToLower(q), "find ") {
					_, rest, _ := strings.Cut(q, " ")
					q = strings.TrimSpace(rest)
				}
				p.OpenSearch(q)
				return nil
			},
		},
		{
			ID:       "purefind.reindex",
			PluginID: PluginID,
			Title:    i18n.S("重建 PureFind 文件索引", "Rebuild PureFind File Index"),
			Subtitle: i18n.S("重新扫描 NTFS 卷与自定义目录索引", "Rescan NTFS volumes and configured folders"),
			Keywords: []string{"reindex", "rescan", "find", "refresh", "重建索引", "刷新索引", "搜索"},
			Badge:    "PureFind",
			Icon:     pureui.IconRotateCcw,
			Run: func(_ context.Context, _ purekit.ActionInput) error {
				p.Reindex()
				return nil
			},
		},
	}
}

func (p *Plugin) Matchers() []purekit.Matcher {
	return []purekit.Matcher{&findMatcher{plugin: p}}
}

func (p *Plugin) SettingsTab() *purekit.SettingsTab {
	return &purekit.SettingsTab{
		ID:       PluginID,
		Title:    i18n.S("PureFind · 搜索", "PureFind · Find"),
		Subtitle: "",
		Icon:     pureui.IconSearch,
		Order:    75,
		NewView: func(host purekit.Host) purekit.SettingsTabView {
			return newSettingsTabView(p, host)
		},
	}
}

func (p *Plugin) Hotkeys() []purekit.HotkeySpec {
	return []purekit.HotkeySpec{
		{
			ID:             "purefind.open",
			Command:        core.CmdOpenFind,
			Label:          i18n.S("打开 PureFind 全局搜索", "Open PureFind Search"),
			DefaultGesture: "Alt+F",
			CurrentGesture: func() string {
				if p.host == nil {
					return "Alt+F"
				}
				return p.host.HostConfig().Hotkeys.OpenFind
			},
			SetGesture: func(g string) error {
				if p.host == nil {
					return nil
				}
				hc := p.host.HostConfig()
				hc.Hotkeys.OpenFind = g
				if err := p.host.SaveHostConfig(hc); err != nil {
					return err
				}
				p.invalidateSearchWindow()
				return nil
			},
			Callback: func() { p.OpenSearch("") },
		},
	}
}

func (p *Plugin) TrayItems() []purekit.TrayItemSpec {
	return []purekit.TrayItemSpec{
		{
			ID:          "purefind.open",
			Section:     purekit.TraySectionPrimary,
			Kind:        purekit.TrayItemAction,
			Label:       i18n.S("PureFind 极速搜索", "PureFind Search"),
			Accelerator: p.openFindShortcut(),
			Command:     core.CmdOpenFind,
			OnClick:     func() { p.OpenSearch("") },
		},
	}
}

func (p *Plugin) CLICommands() []purekit.CLICommandSpec {
	return []purekit.CLICommandSpec{
		{
			Command:    core.CmdOpenFind,
			Aliases:    []string{"--find"},
			TakesPaths: true,
			Execute: func(paths []string) {
				p.OpenSearch(strings.TrimSpace(strings.Join(paths, " ")))
			},
		},
	}
}

func (p *Plugin) HasOpenWindows() bool {
	p.mu.RLock()
	v := p.view
	win := p.win
	headless := p.host == nil || p.host.Headless()
	p.mu.RUnlock()
	if v == nil || v.closed {
		return false
	}
	if headless {
		return true
	}
	return win != nil && !win.IsDestroyed() && win.IsVisible()
}

func (p *Plugin) ShouldStayInTray() bool { return true }

func (p *Plugin) IsBusyForGlobalHooks() bool { return false }

// InstallUSNService locates PureUtilsUSN.exe and elevates once to install and start the LocalSystem service.
func (p *Plugin) InstallUSNService() error {
	if p.headless() {
		return nil
	}
	srcExe, err := locateServiceExe()
	if err != nil {
		return err
	}
	if err := usn.InstallServiceElevated(srcExe); err != nil {
		return err
	}
	p.Reindex()
	return nil
}

// UninstallUSNService stops and deletes PureUtilsUSN service via single UAC elevation.
func (p *Plugin) UninstallUSNService() error {
	if p.headless() {
		return nil
	}
	fallback, _ := locateServiceExe()
	if err := usn.UninstallServiceElevated(fallback); err != nil {
		return err
	}
	p.Reindex()
	return nil
}

// StartElevatedHelper launches a temporary portable elevated `PureUtils.exe --find-helper`
// child process for users who prefer not to install a persistent Windows Service.
func (p *Plugin) StartElevatedHelper() error {
	if p.headless() {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	seq := findHelperSeq.Add(1)
	pipeName := fmt.Sprintf(`\\.\pipe\PureUtils.FindHelper.%d.%d`, os.Getpid(), seq)
	args := fmt.Sprintf(`--find-helper --pipe "%s" --parent-pid %d`, pipeName, os.Getpid())

	verb, _ := windows.UTF16PtrFromString("runas")
	filePtr, _ := windows.UTF16PtrFromString(exe)
	paramPtr, _ := windows.UTF16PtrFromString(args)
	r, _, callErr := procShellExecFindW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(paramPtr)),
		0,
		uintptr(windows.SW_HIDE),
	)
	runtime.KeepAlive(verb)
	runtime.KeepAlive(filePtr)
	runtime.KeepAlive(paramPtr)
	if r <= 32 {
		if callErr == windows.ERROR_CANCELLED || r == 5 {
			return usn.ErrElevationCanceled
		}
		return fmt.Errorf("ShellExecuteW(--find-helper) failed (%d): %v", r, callErr)
	}

	cli := usn.NewPipeClient(pipeName)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		_, perr := cli.Ping(ctx)
		cancel()
		if perr == nil {
			p.mu.RLock()
			eng := p.eng
			p.mu.RUnlock()
			if eng != nil {
				eng.AttachHelperSource(cli)
			}
			return nil
		}
		time.Sleep(120 * time.Millisecond)
	}
	return errors.New(i18n.S("等待便携 NTFS 提权进程连接超时", "Timed out waiting for elevated NTFS helper process"))
}

func locateServiceExe() (string, error) {
	var candidates []string
	if exe, err := os.Executable(); err == nil && exe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), usn.ServiceExeName))
	}
	if wd, err := os.Getwd(); err == nil && wd != "" {
		candidates = append(candidates,
			filepath.Join(wd, usn.ServiceExeName),
			filepath.Join(wd, "artifacts", usn.ServiceExeName),
		)
	}
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New(i18n.S(
		"未找到 PureUtilsUSN.exe 服务组件，请通过安装包安装或构建 PureUtilsUSN.exe",
		"PureUtilsUSN.exe was not found next to PureUtils.exe; install via PureUtils setup or build PureUtilsUSN.exe",
	))
}

// SmartOpen records launch affinity and opens path via the best matching suite plugin
// (PureImage, PureVideo, PureZip) or Windows Shell default handler.
func (p *Plugin) SmartOpen(fullPath string) error {
	fullPath = strings.TrimSpace(fullPath)
	if fullPath == "" {
		return nil
	}
	p.mu.RLock()
	h := p.host
	eng := p.eng
	hook := p.openHook
	p.mu.RUnlock()

	if eng != nil {
		eng.RecordLaunch(fullPath)
	}
	if hook != nil {
		hook(fullPath)
		return nil
	}

	ext := strings.ToLower(filepath.Ext(fullPath))
	if h != nil && h.Bus() != nil {
		bus := h.Bus()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		if p.extMatches(ctx, ext, purekit.CapImagePreview, purekit.CallImagePreviewSupportedExts) {
			if err := purekit.CallImagePreviewPath(ctx, bus, fullPath); err == nil {
				return nil
			}
		}
		if p.extMatches(ctx, ext, purekit.CapVideoPreview, purekit.CallVideoPreviewSupportedExts) {
			if err := purekit.CallVideoPreviewPath(ctx, bus, fullPath); err == nil {
				return nil
			}
		}
		if p.extMatches(ctx, ext, purekit.CapArchiveOpen, purekit.CallArchiveSupportedExts) {
			if err := purekit.CallArchiveOpenPath(ctx, bus, fullPath); err == nil {
				return nil
			}
		}
	}
	return platform.OpenPath(fullPath)
}

// QuickPreview toggles PureImage's floating space-preview popup for image paths.
func (p *Plugin) QuickPreview(fullPath string) error {
	fullPath = strings.TrimSpace(fullPath)
	if fullPath == "" {
		return nil
	}
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil || h.Bus() == nil || !h.Bus().Has(purekit.CapImagePreview) {
		return p.SmartOpen(fullPath)
	}
	ext := strings.ToLower(filepath.Ext(fullPath))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !p.extMatches(ctx, ext, purekit.CapImagePreview, purekit.CallImagePreviewSupportedExts) {
		return nil
	}
	return purekit.CallImageQuickPreviewPath(ctx, h.Bus(), fullPath)
}

// CopyPathToClipboard places the full file path on the clipboard without polluting PureClip spam if unneeded.
func (p *Plugin) CopyPathToClipboard(fullPath string) error {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil || h.Clipboard() == nil || fullPath == "" {
		return nil
	}
	return h.Clipboard().WriteText(fullPath, PluginID)
}

// CopyFileToClipboard copies the selected file as a shell CF_HDROP payload to clipboard.
func (p *Plugin) CopyFileToClipboard(fullPath string) error {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil || h.Clipboard() == nil || fullPath == "" {
		return nil
	}
	return h.Clipboard().Write(&core.ClipboardContent{
		Files: []string{fullPath},
	}, clipboard.WriteOptions{Source: PluginID})
}

// RunAsAdmin launches an executable/script path elevated via ShellExecuteW("runas").
func (p *Plugin) RunAsAdmin(fullPath string) error {
	fullPath = strings.TrimSpace(fullPath)
	if fullPath == "" {
		return nil
	}
	if p.headless() {
		return nil
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	filePtr, _ := windows.UTF16PtrFromString(fullPath)
	dirPtr, _ := windows.UTF16PtrFromString(filepath.Dir(fullPath))
	r, _, callErr := procShellExecFindW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(windows.SW_SHOWNORMAL),
	)
	runtime.KeepAlive(verb)
	runtime.KeepAlive(filePtr)
	runtime.KeepAlive(dirPtr)
	if r <= 32 {
		if callErr == windows.ERROR_CANCELLED || r == 5 {
			return usn.ErrElevationCanceled
		}
		return fmt.Errorf("ShellExecuteW(runas %s) failed (%d): %v", fullPath, r, callErr)
	}
	return nil
}

func (p *Plugin) extMatches(ctx context.Context, ext string, capName string, query func(context.Context, *purekit.Bus) ([]string, error)) bool {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil || h.Bus() == nil || !h.Bus().Has(capName) || ext == "" {
		return false
	}
	exts, err := query(ctx, h.Bus())
	if err != nil {
		return false
	}
	for _, candidate := range exts {
		norm := "." + strings.TrimPrefix(strings.ToLower(strings.TrimSpace(candidate)), ".")
		if norm == ext {
			return true
		}
	}
	return false
}

// findMatcher integrates PureFind into Quick Launcher via purekit.AsyncMatcher.
type findMatcher struct {
	plugin *Plugin
}

func (m *findMatcher) ID() string    { return "purefind.launcher" }
func (m *findMatcher) Title() string { return "PureFind" }

func (m *findMatcher) Match(mc purekit.MatchContext) []purekit.MatchResult {
	return m.MatchAsync(context.Background(), mc)
}

func (m *findMatcher) MatchAsync(ctx context.Context, mc purekit.MatchContext) []purekit.MatchResult {
	if m == nil || m.plugin == nil {
		return nil
	}
	cfg := m.plugin.Config()
	if !cfg.ShowInLauncher {
		return nil
	}
	rawQ := strings.TrimSpace(mc.Query)
	if rawQ == "" {
		return nil
	}

	boosted := false
	lowerQ := strings.ToLower(rawQ)
	searchQ := rawQ
	if strings.HasPrefix(lowerQ, "f ") {
		searchQ = strings.TrimSpace(rawQ[2:])
		boosted = true
	} else if strings.HasPrefix(lowerQ, "find ") {
		searchQ = strings.TrimSpace(rawQ[5:])
		boosted = true
	}
	if searchQ == "" {
		return nil
	}

	limit := cfg.LauncherMaxResults
	if limit <= 0 {
		limit = 6
	}
	resp := m.plugin.Search(ctx, engine.SearchRequest{
		Query:      searchQ,
		ShowHidden: cfg.ShowHidden,
		SortBy:     engine.SortRelevance,
		MaxResults: limit,
	})
	if len(resp.Results) == 0 {
		return nil
	}

	baseScore := 180
	if boosted {
		baseScore = 1600
	}

	out := make([]purekit.MatchResult, 0, len(resp.Results)+1)
	for i, hit := range resp.Results {
		targetPath := hit.FullPath
		s := baseScore + hit.Score/10 - i*5
		if s < 60 {
			s = 60
		}
		out = append(out, purekit.MatchResult{
			FeatureID: "purefind.hit:" + targetPath,
			PluginID:  PluginID,
			Title:     hit.Name,
			Subtitle:  hit.Dir,
			Score:     s,
			PreScored: true,
			Badge:     categoryShortLabel(hit.Category),
			Icon:      categoryIcon(hit.Category),
			Actions:   m.plugin.launcherFileActions(hit),
			Execute: func(_ context.Context) error {
				return m.plugin.SmartOpen(targetPath)
			},
		})
	}

	if resp.TotalMatches > len(resp.Results) {
		qCopy := searchQ
		out = append(out, purekit.MatchResult{
			FeatureID: "purefind.open_more",
			PluginID:  PluginID,
			Title:     i18n.F("在 PureFind 中查看全部 %d 条结果", "View all %d results in PureFind", resp.TotalMatches),
			Subtitle:  i18n.F("关键词: %s", "Query: %s", qCopy),
			Score:     baseScore - 10,
			PreScored: true,
			Badge:     "PureFind",
			Shortcut:  m.plugin.openFindShortcut(),
			Icon:      pureui.IconSearch,
			Execute: func(_ context.Context) error {
				m.plugin.OpenSearch(qCopy)
				return nil
			},
		})
	}
	return out
}

func (p *Plugin) launcherFileActions(hit engine.SearchResult) []purekit.MatchAction {
	targetPath := hit.FullPath
	actions := make([]purekit.MatchAction, 0, 9)
	actions = append(actions, purekit.MatchAction{
		ID:       "open",
		Label:    i18n.S("打开", "Open"),
		Shortcut: "Enter",
		Icon:     pureui.IconExternalLink,
		Execute: func(_ context.Context) error {
			return p.SmartOpen(targetPath)
		},
	})
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if hit.Category == engine.CatImage && h != nil && h.Bus() != nil {
		actions = append(actions, purekit.MatchAction{
			ID:    "preview",
			Label: i18n.S("空格预览", "Quick Preview"),
			Icon:  pureui.IconEye,
			Execute: func(_ context.Context) error {
				return p.QuickPreview(targetPath)
			},
		})
	}
	actions = append(actions, purekit.MatchAction{
		ID:       "reveal",
		Label:    i18n.S("在资源管理器中定位", "Reveal in Explorer"),
		Shortcut: "Ctrl+Enter",
		Icon:     pureui.IconFolder,
		Execute: func(_ context.Context) error {
			if p.headless() {
				return nil
			}
			return platform.RevealInFolder(targetPath)
		},
	})
	actions = append(actions, purekit.MatchAction{Separator: true})
	actions = append(actions, purekit.MatchAction{
		ID:       "copy-path",
		Label:    i18n.S("复制完整路径", "Copy Full Path"),
		Shortcut: "Ctrl+Shift+C",
		Icon:     pureui.IconCopy,
		Execute: func(_ context.Context) error {
			return p.CopyPathToClipboard(targetPath)
		},
	})
	actions = append(actions, purekit.MatchAction{
		ID:       "copy-file",
		Label:    i18n.S("复制文件", "Copy File"),
		Shortcut: "Ctrl+C",
		Icon:     pureui.IconFiles,
		Execute: func(_ context.Context) error {
			return p.CopyFileToClipboard(targetPath)
		},
	})
	if isExecutablePath(targetPath) {
		actions = append(actions, purekit.MatchAction{
			ID:    "admin",
			Label: i18n.S("以管理员身份运行", "Run as Administrator"),
			Icon:  pureui.IconShield,
			Execute: func(_ context.Context) error {
				return p.RunAsAdmin(targetPath)
			},
		})
	}
	actions = append(actions, purekit.MatchAction{Separator: true})
	actions = append(actions, purekit.MatchAction{
		ID:    "props",
		Label: i18n.S("属性", "Properties"),
		Icon:  pureui.IconInfo,
		Execute: func(_ context.Context) error {
			if p.headless() {
				return nil
			}
			return platform.ShowFileProperties(0, targetPath)
		},
	})
	return actions
}

func categoryShortLabel(cat engine.Category) string {
	switch cat {
	case engine.CatApp:
		return i18n.S("应用", "App")
	case engine.CatFolder:
		return i18n.S("文件夹", "Folder")
	case engine.CatImage:
		return i18n.S("图片", "Image")
	case engine.CatVideo:
		return i18n.S("视频", "Video")
	case engine.CatArchive:
		return i18n.S("压缩包", "Archive")
	case engine.CatDoc:
		return i18n.S("文档", "Doc")
	case engine.CatCode:
		return i18n.S("代码", "Code")
	default:
		return i18n.S("文件", "File")
	}
}

func categoryIcon(cat engine.Category) *ui.SVG {
	switch cat {
	case engine.CatApp:
		return pureui.IconExternalLink
	case engine.CatFolder:
		return pureui.IconFolder
	case engine.CatImage:
		return pureui.IconImage
	case engine.CatVideo:
		return pureui.IconFilm
	case engine.CatArchive:
		return pureui.IconPackage
	case engine.CatDoc:
		return pureui.IconFileText
	case engine.CatCode:
		return pureui.IconCode
	default:
		return pureui.IconFiles
	}
}
