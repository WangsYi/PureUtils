package pureedit

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

// PluginID is the stable identifier of the PureEdit plugin.
const PluginID = "pureedit"

//go:embed edit.png
var editIconPNG []byte

// Plugin implements PureEdit: a lightweight Notepad++ replacement with syntax
// highlighting, 3-mode Markdown editing (Source / Split / Preview / Focus),
// session draft restore, DiffView, and daily text utilities.
type Plugin struct {
	mu      sync.RWMutex
	host    purekit.Host
	cfg     config.PureEditConfig
	session *SessionStore
	win     *editorWindow
}

// NewPlugin constructs an uninitialized PureEdit plugin instance.
func NewPlugin() *Plugin {
	return &Plugin{}
}

func (p *Plugin) ID() string { return PluginID }

func (p *Plugin) Info() purekit.PluginInfo {
	return purekit.PluginInfo{
		ID:          PluginID,
		Name:        "PureEdit",
		Description: i18n.S("轻量代码与 Markdown 编辑器（语法高亮、分栏/专注写作、草稿恢复与文本对比）", "Lightweight code & Markdown editor with highlighting, split/focus writing, session restore & diff"),
		Version:     core.AppVersion,
		ModuleID:    core.ModuleEdit,
		IconPNG:     editIconPNG,
		Capabilities: []purekit.CapabilityDescriptor{
			{
				Name:        purekit.CapTextEdit,
				Description: i18n.S("打开文本/代码/Markdown 文件或内存文本草稿", "Open text, code, or Markdown files and in-memory drafts"),
			},
		},
	}
}

func (p *Plugin) Init(host purekit.Host) error {
	if host == nil {
		return errors.New("pureedit: nil host")
	}
	cfg := config.LoadPureEdit(host.Config(PluginID))
	session := NewSessionStore(host.Paths().PluginDir(PluginID))

	p.mu.Lock()
	p.host = host
	p.cfg = cfg
	p.session = session
	p.mu.Unlock()

	if host.Bus() != nil {
		if err := host.Bus().Register(purekit.CapTextEdit, p.handleTextEdit); err != nil {
			return fmt.Errorf("pureedit: register %s: %w", purekit.CapTextEdit, err)
		}
	}
	return nil
}

func (p *Plugin) Start() error {
	return nil
}

func (p *Plugin) Stop() error {
	p.mu.Lock()
	host := p.host
	win := p.win
	p.win = nil
	p.mu.Unlock()

	if host != nil && host.Bus() != nil {
		host.Bus().Unregister(purekit.CapTextEdit)
	}
	if win != nil {
		win.closeAndFlush()
	}
	return nil
}

func (p *Plugin) Config() config.PureEditConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cfg.Clone()
}

func (p *Plugin) ApplyConfig(cfg config.PureEditConfig) error {
	cfg.Normalize()
	p.mu.Lock()
	host := p.host
	p.cfg = cfg.Clone()
	win := p.win
	p.mu.Unlock()

	if host != nil {
		if sec := host.Config(PluginID); sec != nil {
			if err := config.SavePureEdit(sec, cfg); err != nil {
				return err
			}
		}
	}
	if win != nil {
		win.applyConfig(cfg)
	}
	return nil
}

func (p *Plugin) recordRecentFile(path string) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return
	}
	cfg := p.Config()
	next := make([]string, 0, config.MaxRecentEditFiles)
	next = append(next, trimmed)
	key := strings.ToLower(filepath.Clean(trimmed))
	for _, old := range cfg.RecentFiles {
		if strings.ToLower(filepath.Clean(old)) == key {
			continue
		}
		next = append(next, old)
		if len(next) >= config.MaxRecentEditFiles {
			break
		}
	}
	cfg.RecentFiles = next
	_ = p.ApplyConfig(cfg)
}

func (p *Plugin) handleTextEdit(_ context.Context, raw any) (any, error) {
	req, ok := raw.(purekit.TextEditRequest)
	if !ok {
		return nil, fmt.Errorf("pureedit: unexpected request type %T", raw)
	}
	switch req.Action {
	case "open_path":
		if strings.TrimSpace(req.Path) != "" {
			p.OpenPaths([]string{req.Path})
		} else {
			p.OpenPaths(nil)
		}
		return purekit.TextEditResponse{}, nil
	case "open_text":
		p.OpenText(req.Title, req.Text, req.Language)
		return purekit.TextEditResponse{}, nil
	case "supported_exts":
		return purekit.TextEditResponse{Extensions: SupportedTextExtensions()}, nil
	default:
		return nil, fmt.Errorf("pureedit: unknown %s action %q", purekit.CapTextEdit, req.Action)
	}
}

// OpenPaths opens the given file paths in PureEdit tabs (or restores the window).
func (p *Plugin) OpenPaths(paths []string) {
	win := p.ensureWindow()
	if win == nil {
		return
	}
	if len(paths) > 0 {
		for _, path := range paths {
			if strings.TrimSpace(path) != "" {
				win.openFile(path)
			}
		}
	}
	win.showAndFocus()
}

// OpenText opens an in-memory text scratchpad tab in PureEdit.
func (p *Plugin) OpenText(title, text, langName string) {
	win := p.ensureWindow()
	if win == nil {
		return
	}
	win.openTextTab(title, text, langName)
	win.showAndFocus()
}

func (p *Plugin) ensureWindow() *editorWindow {
	p.mu.Lock()
	if p.win != nil && !p.win.closed {
		w := p.win
		p.mu.Unlock()
		return w
	}
	host := p.host
	cfg := p.cfg.Clone()
	session := p.session
	p.mu.Unlock()

	if host == nil {
		return nil
	}
	w := newEditorWindow(p, host, cfg, session)
	p.mu.Lock()
	p.win = w
	p.mu.Unlock()
	w.initWindow()
	return w
}

func (p *Plugin) onWindowClosed(w *editorWindow) {
	p.mu.Lock()
	if p.win == w {
		p.win = nil
	}
	host := p.host
	p.mu.Unlock()
	if host != nil {
		host.NotifyWindowClosed()
	}
}

func (p *Plugin) HasOpenWindows() bool {
	p.mu.RLock()
	w := p.win
	p.mu.RUnlock()
	return w != nil && !w.closed
}

func (p *Plugin) ShouldStayInTray() bool {
	return false
}

func (p *Plugin) IsBusyForGlobalHooks() bool {
	return false
}

func (p *Plugin) Features() []purekit.Feature {
	return []purekit.Feature{
		{
			ID:       "pureedit.open",
			PluginID: PluginID,
			Title:    i18n.S("打开 PureEdit", "Open PureEdit"),
			Subtitle: i18n.S("轻量代码与 Markdown 编辑器", "Lightweight code & Markdown editor"),
			Keywords: []string{"pureedit", "edit", "editor", "notepad", "markdown", "md", "text", "code", "编辑器", "记事本", "文本"},
			Command:  core.CmdOpenEdit,
			Badge:    "PureEdit",
			Icon:     pureui.IconFileCode,
			Run: func(_ context.Context, in purekit.ActionInput) error {
				if len(in.Files) > 0 {
					p.OpenPaths(in.Files)
				} else if in.Text != "" {
					p.OpenText("", in.Text, "")
				} else {
					p.OpenPaths(nil)
				}
				return nil
			},
		},
		{
			ID:       "pureedit.from_clipboard",
			PluginID: PluginID,
			Title:    i18n.S("在 PureEdit 中编辑剪贴板文本", "Edit clipboard text in PureEdit"),
			Subtitle: i18n.S("新建临时草稿标签页", "Open as a new scratchpad tab"),
			Keywords: []string{"edit clipboard", "paste", "scratchpad", "草稿", "剪贴板"},
			Badge:    "PureEdit",
			Icon:     pureui.IconFilePlus,
			Run: func(_ context.Context, in purekit.ActionInput) error {
				text := in.Text
				if text == "" && in.Clipboard != nil {
					text = in.Clipboard.Text
				}
				p.OpenText("", text, "")
				return nil
			},
		},
	}
}

func (p *Plugin) Matchers() []purekit.Matcher {
	return []purekit.Matcher{editMatcher{plugin: p}}
}

type editMatcher struct {
	plugin *Plugin
}

func (m editMatcher) ID() string    { return "pureedit.context" }
func (m editMatcher) Title() string { return "PureEdit" }

func (m editMatcher) Match(ctx purekit.MatchContext) []purekit.MatchResult {
	var out []purekit.MatchResult
	if len(ctx.SelectedFiles) > 0 {
		first := ctx.SelectedFiles[0]
		if isEditablePath(first) {
			files := append([]string(nil), ctx.SelectedFiles...)
			out = append(out, purekit.MatchResult{
				FeatureID: "pureedit.open",
				PluginID:  PluginID,
				Title:     i18n.S("用 PureEdit 编辑", "Edit with PureEdit"),
				Subtitle:  filepath.Base(first),
				Score:     92,
				PreScored: true,
				Badge:     "PureEdit",
				Icon:      pureui.IconFileCode,
				Execute: func(_ context.Context) error {
					m.plugin.OpenPaths(files)
					return nil
				},
			})
		}
	}
	if ctx.Query == "" && ctx.Clipboard != nil && strings.TrimSpace(ctx.Clipboard.Text) != "" {
		text := ctx.Clipboard.Text
		preview := strings.TrimSpace(text)
		if len(preview) > 48 {
			preview = preview[:48] + "…"
		}
		out = append(out, purekit.MatchResult{
			FeatureID: "pureedit.from_clipboard",
			PluginID:  PluginID,
			Title:     i18n.S("在 PureEdit 中编辑剪贴板文本", "Edit clipboard text in PureEdit"),
			Subtitle:  strings.ReplaceAll(preview, "\n", " "),
			Score:     78,
			PreScored: true,
			Badge:     "PureEdit",
			Icon:      pureui.IconFilePlus,
			Execute: func(_ context.Context) error {
				m.plugin.OpenText("", text, "")
				return nil
			},
		})
	}
	if q := strings.ToLower(strings.TrimSpace(ctx.Query)); q != "" {
		cfg := m.plugin.Config()
		for _, recent := range cfg.RecentFiles {
			if strings.Contains(strings.ToLower(filepath.Base(recent)), q) {
				if _, err := os.Stat(recent); err != nil {
					continue
				}
				rp := recent
				out = append(out, purekit.MatchResult{
					FeatureID: "pureedit.open",
					PluginID:  PluginID,
					Title:     filepath.Base(rp),
					Subtitle:  rp,
					Score:     72,
					Badge:     "PureEdit",
					Icon:      pureui.IconFileText,
					Execute: func(_ context.Context) error {
						m.plugin.OpenPaths([]string{rp})
						return nil
					},
				})
			}
		}
	}
	return out
}

func isEditablePath(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	if err == nil && info.IsDir() {
		return false
	}
	base := filepath.Base(p)
	ext := strings.ToLower(filepath.Ext(base))
	if ext != "" && slices.Contains(SupportedTextExtensions(), ext) {
		return true
	}
	if LookupLanguageForFile(base) != nil {
		return true
	}
	return false
}

func (p *Plugin) SettingsTab() *purekit.SettingsTab {
	return &purekit.SettingsTab{
		ID:       PluginID,
		Title:    i18n.S("文本编辑", "Editor"),
		Subtitle: "PureEdit",
		Icon:     pureui.IconFileCode,
		Order:    95,
		NewView: func(host purekit.Host) purekit.SettingsTabView {
			return newSettingsTabView(p, host)
		},
	}
}

func (p *Plugin) Hotkeys() []purekit.HotkeySpec {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host == nil {
		return nil
	}
	return []purekit.HotkeySpec{
		{
			ID:             "pureedit.open",
			Command:        core.CmdOpenEdit,
			Label:          i18n.S("打开 PureEdit", "Open PureEdit"),
			DefaultGesture: "",
			CurrentGesture: func() string {
				return host.HostConfig().Hotkeys.OpenEdit
			},
			SetGesture: func(g string) error {
				hc := host.HostConfig()
				hc.Hotkeys.OpenEdit = g
				return host.SaveHostConfig(hc)
			},
			Callback: func() {
				p.OpenPaths(nil)
			},
		},
	}
}

func (p *Plugin) TrayItems() []purekit.TrayItemSpec {
	return []purekit.TrayItemSpec{
		{
			ID:      "pureedit.open",
			Section: purekit.TraySectionPrimary,
			Kind:    purekit.TrayItemAction,
			Label:   i18n.S("PureEdit 文本编辑", "PureEdit Text Editor"),
			Command: core.CmdOpenEdit,
			OnClick: func() {
				p.OpenPaths(nil)
			},
		},
	}
}

func (p *Plugin) CLICommands() []purekit.CLICommandSpec {
	return []purekit.CLICommandSpec{
		{
			Command:    core.CmdOpenEdit,
			TakesPaths: true,
			Execute: func(paths []string) {
				p.OpenPaths(paths)
			},
		},
	}
}
