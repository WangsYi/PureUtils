package pureedit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/richtext"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

type editorTab struct {
	id         string
	path       string
	title      string
	buf        *editor.Buffer
	edState    editor.State
	lang       *editor.Language
	enc        Encoding
	crlf       bool
	readOnly   bool
	largeFile  bool
	isBinary   bool
	rawCache   []byte // cached only for reopening with another encoding if small (<=2MB)
	draftFile  string
	diskMod    time.Time
	diskSize   int64
	diskStale  bool
	diskIgnore bool
	tailLog    bool
	bookmarks  []int

	// Markdown state
	mdMode         MarkdownMode
	mdOpts         markdown.Options
	mdScroll       ui.ScrollState
	lastEdScrollY  float64
	rtDoc          *richtext.Document
	rtStartVersion uint64
	rtSnapshot     string
	rtLossyTags    []string
	rtLossyDismiss bool

	savedVer uint64
	lastVer  uint64
}

func (t *editorTab) isMarkdown() bool {
	return IsMarkdownFile(t.path, t.lang)
}

func (t *editorTab) isDirty() bool {
	if t.buf == nil {
		return false
	}
	if t.mdMode == MDModeFocus && t.rtDoc != nil && t.rtDoc.Version() != t.rtStartVersion {
		return true
	}
	return t.buf.Version() != t.savedVer
}

func (t *editorTab) displayTitle() string {
	if t.path != "" {
		return filepath.Base(t.path)
	}
	if t.title != "" {
		return t.title
	}
	return i18n.S("未命名", "Untitled")
}

func (t *editorTab) syncGutterMarks(accent ui.Color) {
	if len(t.bookmarks) == 0 {
		t.edState.GutterMarks = nil
		return
	}
	marks := make([]editor.GutterMark, 0, len(t.bookmarks))
	for _, ln := range t.bookmarks {
		marks = append(marks, editor.GutterMark{Line: ln, Color: accent})
	}
	t.edState.GutterMarks = marks
}

func (t *editorTab) toggleBookmark(line int) {
	if line < 0 {
		return
	}
	if idx := slices.Index(t.bookmarks, line); idx >= 0 {
		t.bookmarks = slices.Delete(t.bookmarks, idx, idx+1)
		return
	}
	t.bookmarks = append(t.bookmarks, line)
	slices.Sort(t.bookmarks)
}

type popoverKind int

const (
	popNone popoverKind = iota
	popTools
	popEncoding
	popLanguage
	popDiffTarget
)

type editorWindow struct {
	mu      sync.Mutex
	plugin  *Plugin
	host    purekit.Host
	cfg     config.PureEditConfig
	session *SessionStore
	win     *mygo.Window

	closed      bool
	alwaysOnTop bool
	tabSeq      atomic.Uint64
	untitledSeq int

	tabs        []*editorTab
	activeIdx   int
	closedStack []ClosedTabSnapshot

	// UI toggles & popovers
	openPopover  popoverKind
	langFilter   string
	fontDelta    float32
	toastText    string
	toastIsError bool
	toastUntil   time.Time

	// Diff mode
	diffOpen   bool
	diffTarget string // "disk" | "clipboard" | "tab:<id>"
	diffState  editor.DiffState
	diffLabel  string

	// Find in Files drawer
	searchOpen      bool
	searchQuery     string
	searchGlob      string
	searchFolder    string
	searchScope     string // "tabs" | "folder"
	searchCase      bool
	searchWhole     bool
	searchRegex     bool
	searchBusy      bool
	searchErr       string
	searchMatches   []SearchMatch
	searchCancel    context.CancelFunc
	searchFocusOnce bool

	// Background timers
	saveTimerMu   sync.Mutex
	saveTimer     *time.Timer
	watchStop     chan struct{}
	watchStopOnce sync.Once
	lastWatchVer  uint64
}

func newEditorWindow(p *Plugin, host purekit.Host, cfg config.PureEditConfig, session *SessionStore) *editorWindow {
	cfg.Normalize()
	ew := &editorWindow{
		plugin:      p,
		host:        host,
		cfg:         cfg,
		session:     session,
		searchScope: "tabs",
		watchStop:   make(chan struct{}),
	}
	if cfg.RestoreSession && session != nil {
		ew.restoreSession()
	}
	if len(ew.tabs) == 0 {
		ew.newUntitledTab("")
	}
	return ew
}

func (ew *editorWindow) initWindow() {
	if ew.host.Headless() {
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          "PureEdit",
		Width:          ew.cfg.WindowWidth,
		Height:         ew.cfg.WindowHeight,
		MinWidth:       680,
		MinHeight:      460,
		StateKey:       "pureedit",
		Vibrancy:       mygo.VibrancyMica,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 40,
		Content:        ui.View(ew.render),
	})
	platform.ApplyWin10HiddenTitleBarFrameFix(platform.HWND(win.NativeHandle()))
	_ = win.SetIcon(editIconPNG)
	ew.win = win

	win.OnFileDrop(func(e *mygo.FileDropEvent) {
		if len(e.Paths) == 0 {
			return
		}
		mygo.RunOnMain(func() {
			for _, p := range e.Paths {
				if info, err := os.Stat(p); err == nil && info.IsDir() {
					ew.searchOpen = true
					ew.searchScope = "folder"
					ew.searchFolder = p
					continue
				}
				ew.openFile(p)
			}
			ew.invalidate()
		})
	})

	win.OnClose(func(e *mygo.CloseEvent) {
		ew.syncFocusDraftIfNeeded(ew.activeTab())
		if !ew.cfg.RestoreSession && ew.hasAnyDirtyTab() {
			res, err := mygo.Dialog.Message(mygo.MessageOptions{
				Parent:        win,
				Type:          mygo.MessageQuestion,
				Title:         "PureEdit",
				Message:       i18n.S("存在未保存的更改，是否仍要关闭？", "You have unsaved changes. Close anyway?"),
				Buttons:       []string{i18n.S("关闭", "Close"), i18n.S("取消", "Cancel")},
				DefaultButton: 1,
				CancelButton:  1,
			})
			if err == nil && res.Button == 1 {
				e.PreventDefault()
				return
			}
		}
		ew.flushSessionNow()
		ew.stopWatcher()
		ew.closed = true
		ew.plugin.onWindowClosed(ew)
	})

	ew.startWatcher()
}

func (ew *editorWindow) showAndFocus() {
	if ew.win == nil || ew.closed {
		return
	}
	mygo.RunOnMain(func() {
		if ew.win == nil || ew.closed {
			return
		}
		ew.win.Show()
		ew.win.Focus()
		_ = platform.FocusWindow(platform.HWND(ew.win.NativeHandle()))
		ew.invalidate()
	})
}

func (ew *editorWindow) closeAndFlush() {
	ew.cancelSearch()
	ew.stopWatcher()
	ew.saveTimerMu.Lock()
	if ew.saveTimer != nil {
		ew.saveTimer.Stop()
		ew.saveTimer = nil
	}
	ew.saveTimerMu.Unlock()
	ew.syncFocusDraftIfNeeded(ew.activeTab())
	ew.flushSessionNow()
	ew.closed = true
	if ew.win != nil && !ew.host.Headless() {
		win := ew.win
		ew.win = nil
		mygo.RunOnMain(func() {
			if !win.IsDestroyed() {
				win.Close()
			}
		})
	}
}

func (ew *editorWindow) invalidate() {
	if ew.win != nil && !ew.closed {
		ew.win.Invalidate()
	}
}

func (ew *editorWindow) applyConfig(cfg config.PureEditConfig) {
	cfg.Normalize()
	ew.mu.Lock()
	ew.cfg = cfg
	for _, t := range ew.tabs {
		if !t.largeFile {
			t.edState.SoftWrap = cfg.SoftWrap
		}
		t.edState.TabSize = cfg.TabSize
		if cfg.UseSpaces {
			t.edState.Indent = editor.IndentSpaces
		} else {
			t.edState.Indent = editor.IndentTabs
		}
		if cfg.LineNumbers {
			t.edState.LineNumbers = editor.LineNumbersOn
		} else {
			t.edState.LineNumbers = editor.LineNumbersOff
		}
		if cfg.ShowWhitespace {
			t.edState.Whitespace = editor.WhitespaceAll
		} else {
			t.edState.Whitespace = editor.WhitespaceSelection
		}
	}
	ew.mu.Unlock()
	ew.invalidate()
}

func (ew *editorWindow) startWatcher() {
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ew.watchStop:
				return
			case <-ticker.C:
				if ew.closed {
					return
				}
				ew.checkExternalChanges()
			}
		}
	}()
}

func (ew *editorWindow) stopWatcher() {
	ew.watchStopOnce.Do(func() {
		close(ew.watchStop)
	})
}

func (ew *editorWindow) checkExternalChanges() {
	ew.mu.Lock()
	type probe struct {
		tab     *editorTab
		path    string
		diskMod time.Time
		size    int64
		tail    bool
	}
	var probes []probe
	for _, t := range ew.tabs {
		if t.path == "" || t.diskIgnore {
			continue
		}
		probes = append(probes, probe{tab: t, path: t.path, diskMod: t.diskMod, size: t.diskSize, tail: t.tailLog})
	}
	ew.mu.Unlock()

	changed := false
	for _, pr := range probes {
		info, err := os.Stat(pr.path)
		if err != nil {
			continue
		}
		if info.ModTime().Equal(pr.diskMod) && info.Size() == pr.size {
			continue
		}
		if pr.tail {
			ew.reloadTabFromDisk(pr.tab, true)
			changed = true
		} else {
			pr.tab.diskStale = true
			changed = true
		}
	}
	if changed {
		mygo.RunOnMain(ew.invalidate)
	}
}

func (ew *editorWindow) activeTab() *editorTab {
	if len(ew.tabs) == 0 {
		return nil
	}
	if ew.activeIdx < 0 || ew.activeIdx >= len(ew.tabs) {
		ew.activeIdx = 0
	}
	return ew.tabs[ew.activeIdx]
}

func (ew *editorWindow) hasAnyDirtyTab() bool {
	for _, t := range ew.tabs {
		if t.isDirty() {
			return true
		}
	}
	return false
}

func (ew *editorWindow) nextTabID() string {
	return fmt.Sprintf("tab-%d-%d", time.Now().UnixNano(), ew.tabSeq.Add(1))
}

func (ew *editorWindow) configureEditorState(t *editorTab) {
	t.edState.Buffer = t.buf
	t.edState.TabSize = ew.cfg.TabSize
	if ew.cfg.UseSpaces {
		t.edState.Indent = editor.IndentSpaces
	} else {
		t.edState.Indent = editor.IndentTabs
	}
	t.edState.SoftWrap = ew.cfg.SoftWrap && !t.largeFile
	if ew.cfg.LineNumbers {
		t.edState.LineNumbers = editor.LineNumbersOn
	} else {
		t.edState.LineNumbers = editor.LineNumbersOff
	}
	if ew.cfg.ShowWhitespace {
		t.edState.Whitespace = editor.WhitespaceAll
	} else {
		t.edState.Whitespace = editor.WhitespaceSelection
	}
	t.edState.OnGutterClick = func(line int) {
		t.toggleBookmark(line)
		ew.scheduleSessionSave()
		ew.invalidate()
	}
	t.edState.ContextMenu = func(m *ui.Menu) {
		m.Separator()
		if m.Item(i18n.S("格式化 JSON", "Format JSON")).Chosen() {
			ew.applyTextTransform(FormatJSON, i18n.S("已格式化 JSON", "JSON formatted"))
		}
		if m.Item(i18n.S("Base64 编码", "Base64 Encode")).Chosen() {
			ew.applyTextTransform(func(s string) (string, error) { return Base64Encode(s), nil }, i18n.S("已编码 Base64", "Base64 encoded"))
		}
		if m.Item(i18n.S("与剪贴板对比", "Compare with Clipboard")).Chosen() {
			ew.openDiff("clipboard")
		}
		if t.path != "" {
			if m.Item(i18n.S("复制文件路径", "Copy File Path")).Chosen() {
				ew.writeClipboard(t.path)
			}
		}
	}
}

func (ew *editorWindow) newUntitledTab(text string) *editorTab {
	ew.untitledSeq++
	enc := ParseEncoding(ew.cfg.DefaultEncoding)
	crlf := ew.cfg.DefaultEOL != "lf"
	buf := editor.NewBuffer(text)
	if crlf {
		buf.SetLineEnding("\r\n")
	} else {
		buf.SetLineEnding("\n")
	}
	t := &editorTab{
		id:       ew.nextTabID(),
		title:    i18n.F("未命名 %d", "Untitled %d", ew.untitledSeq),
		buf:      buf,
		enc:      enc,
		crlf:     crlf,
		mdMode:   NormalizeMDMode(ew.cfg.DefaultMarkdownMode),
		savedVer: buf.Version(),
		lastVer:  buf.Version(),
	}
	ew.configureEditorState(t)
	ew.tabs = append(ew.tabs, t)
	ew.activeIdx = len(ew.tabs) - 1
	ew.scheduleSessionSave()
	return t
}

func (ew *editorWindow) openTextTab(title, text, langName string) *editorTab {
	t := ew.newUntitledTab(text)
	if strings.TrimSpace(title) != "" {
		t.title = strings.TrimSpace(title)
	}
	if lang := LookupLanguageByName(langName); lang != nil {
		t.lang = lang
		t.buf.SetLanguage(lang)
	} else if strings.HasSuffix(strings.ToLower(t.title), ".md") {
		t.lang = LookupLanguageByName("Markdown")
		t.buf.SetLanguage(t.lang)
	}
	if t.isMarkdown() {
		t.mdMode = NormalizeMDMode(ew.cfg.DefaultMarkdownMode)
		if t.mdMode == MDModeFocus {
			ew.enterFocusMode(t)
		}
	}
	ew.scheduleSessionSave()
	return t
}

func (ew *editorWindow) openFile(path string) *editorTab {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" {
		return nil
	}
	for i, existing := range ew.tabs {
		if existing.path != "" && strings.EqualFold(filepath.Clean(existing.path), cleaned) {
			ew.activeIdx = i
			ew.invalidate()
			return existing
		}
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		ew.setToast(i18n.F("无法打开文件：%s", "Failed to open file: %s", err.Error()), true)
		return nil
	}
	raw, err := os.ReadFile(cleaned)
	if err != nil {
		ew.setToast(i18n.F("读取失败：%s", "Read failed: %s", err.Error()), true)
		return nil
	}
	text, enc, isBinary, derr := DetectAndDecode(raw)
	if derr != nil {
		ew.setToast(i18n.F("解码失败：%s", "Decode failed: %s", derr.Error()), true)
		return nil
	}
	largeLimit := int64(ew.cfg.LargeFileThresholdMB) * 1024 * 1024
	large := info.Size() >= largeLimit
	lang := LookupLanguageForFile(cleaned)
	buf := editor.NewBuffer(text)
	if !large && !isBinary && lang != nil {
		buf.SetLanguage(lang)
	}
	crlf := DetectEOL(text) == "\r\n"
	if crlf {
		buf.SetLineEnding("\r\n")
	} else {
		buf.SetLineEnding("\n")
	}
	var rawCache []byte
	if len(raw) <= 2*1024*1024 && !isBinary {
		rawCache = raw
	}
	t := &editorTab{
		id:        ew.nextTabID(),
		path:      cleaned,
		title:     filepath.Base(cleaned),
		buf:       buf,
		lang:      lang,
		enc:       enc,
		crlf:      crlf,
		largeFile: large,
		isBinary:  isBinary,
		readOnly:  isBinary,
		rawCache:  rawCache,
		diskMod:   info.ModTime(),
		diskSize:  info.Size(),
		mdMode:    NormalizeMDMode(ew.cfg.DefaultMarkdownMode),
		savedVer:  buf.Version(),
		lastVer:   buf.Version(),
	}
	if t.isMarkdown() {
		t.mdOpts.LoadImage = markdown.FileImages(filepath.Dir(cleaned))
		if t.mdMode == MDModeFocus {
			ew.enterFocusMode(t)
		}
	}
	ew.configureEditorState(t)

	// Replace single untouched empty untitled tab for a clean Notepad++-like feel.
	if len(ew.tabs) == 1 && ew.tabs[0].path == "" && !ew.tabs[0].isDirty() && ew.tabs[0].buf.Len() == 0 {
		ew.tabs[0] = t
		ew.activeIdx = 0
	} else {
		ew.tabs = append(ew.tabs, t)
		ew.activeIdx = len(ew.tabs) - 1
	}
	ew.plugin.recordRecentFile(cleaned)
	ew.scheduleSessionSave()
	ew.invalidate()
	return t
}

func (ew *editorWindow) reloadTabFromDisk(t *editorTab, scrollEnd bool) {
	if t == nil || t.path == "" {
		return
	}
	info, err := os.Stat(t.path)
	if err != nil {
		return
	}
	raw, err := os.ReadFile(t.path)
	if err != nil {
		return
	}
	text, enc, isBinary, err := DetectAndDecode(raw)
	if err != nil {
		return
	}
	t.buf.Reset(text)
	t.enc = enc
	t.isBinary = isBinary
	t.crlf = DetectEOL(text) == "\r\n"
	if t.crlf {
		t.buf.SetLineEnding("\r\n")
	} else {
		t.buf.SetLineEnding("\n")
	}
	t.diskMod = info.ModTime()
	t.diskSize = info.Size()
	t.diskStale = false
	t.diskIgnore = false
	t.savedVer = t.buf.Version()
	t.lastVer = t.buf.Version()
	if t.mdMode == MDModeFocus {
		ew.enterFocusMode(t)
	}
	if scrollEnd && t.buf.LineCount() > 0 {
		lastLine := t.buf.LineCount() - 1
		t.edState.GoTo(editor.Pos{Line: lastLine, Col: len(t.buf.Line(lastLine))})
	}
	ew.invalidate()
}

func (ew *editorWindow) reopenTabWithEncoding(t *editorTab, enc Encoding) {
	if t == nil {
		return
	}
	var raw []byte
	var err error
	if len(t.rawCache) > 0 {
		raw = t.rawCache
	} else if t.path != "" {
		raw, err = os.ReadFile(t.path)
		if err != nil {
			ew.setToast(err.Error(), true)
			return
		}
	} else {
		t.enc = enc
		ew.setToast(i18n.F("已切换保存编码为 %s", "Save encoding set to %s", enc.Label()), false)
		return
	}
	text, err := DecodeWith(raw, enc)
	if err != nil {
		ew.setToast(err.Error(), true)
		return
	}
	t.buf.Reset(text)
	t.enc = enc
	t.savedVer = t.buf.Version()
	t.lastVer = t.buf.Version()
	ew.setToast(i18n.F("已按 %s 重新打开", "Reopened as %s", enc.Label()), false)
	ew.scheduleSessionSave()
	ew.invalidate()
}

func (ew *editorWindow) saveActiveTab(saveAs bool) bool {
	t := ew.activeTab()
	if t == nil {
		return false
	}
	return ew.saveTab(t, saveAs)
}

func (ew *editorWindow) saveTab(t *editorTab, saveAs bool) bool {
	if t == nil {
		return false
	}
	ew.syncFocusDraftIfNeeded(t)
	targetPath := t.path
	if targetPath == "" || saveAs {
		if ew.host.Headless() || ew.win == nil {
			return false
		}
		defaultName := t.displayTitle()
		if filepath.Ext(defaultName) == "" {
			if t.isMarkdown() {
				defaultName += ".md"
			} else {
				defaultName += ".txt"
			}
		}
		chosen, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      ew.win,
			Title:       i18n.S("保存文件", "Save File"),
			DefaultPath: defaultName,
		})
		if err != nil || strings.TrimSpace(chosen) == "" {
			return false
		}
		targetPath = filepath.Clean(chosen)
	}
	raw, err := EncodeWith(t.buf.String(), t.enc, t.crlf)
	if err != nil {
		ew.setToast(err.Error(), true)
		return false
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		ew.setToast(err.Error(), true)
		return false
	}
	tmp := targetPath + ".pureedit.tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		ew.setToast(err.Error(), true)
		return false
	}
	if err := os.Rename(tmp, targetPath); err != nil {
		_ = os.Remove(tmp)
		ew.setToast(err.Error(), true)
		return false
	}
	t.path = targetPath
	t.title = filepath.Base(targetPath)
	t.draftFile = ""
	t.savedVer = t.buf.Version()
	t.lastVer = t.buf.Version()
	t.diskStale = false
	t.diskIgnore = false
	if info, err := os.Stat(targetPath); err == nil {
		t.diskMod = info.ModTime()
		t.diskSize = info.Size()
	}
	if len(raw) <= 2*1024*1024 {
		t.rawCache = raw
	}
	if t.lang == nil {
		if l := LookupLanguageForFile(targetPath); l != nil {
			t.lang = l
			if !t.largeFile {
				t.buf.SetLanguage(l)
			}
		}
	}
	if t.isMarkdown() {
		t.mdOpts.LoadImage = markdown.FileImages(filepath.Dir(targetPath))
	}
	ew.plugin.recordRecentFile(targetPath)
	ew.setToast(i18n.F("已保存 %s", "Saved %s", t.title), false)
	ew.scheduleSessionSave()
	ew.invalidate()
	return true
}

func (ew *editorWindow) closeTab(idx int) {
	if idx < 0 || idx >= len(ew.tabs) {
		return
	}
	t := ew.tabs[idx]
	ew.syncFocusDraftIfNeeded(t)
	if !ew.cfg.RestoreSession && t.isDirty() && !ew.host.Headless() && ew.win != nil {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:        ew.win,
			Type:          mygo.MessageQuestion,
			Title:         "PureEdit",
			Message:       i18n.F("保存对「%s」的更改吗？", "Save changes to \"%s\"?", t.displayTitle()),
			Buttons:       []string{i18n.S("保存", "Save"), i18n.S("不保存", "Don't Save"), i18n.S("取消", "Cancel")},
			DefaultButton: 0,
			CancelButton:  2,
		})
		if err == nil {
			if res.Button == 2 {
				return
			}
			if res.Button == 0 && !ew.saveTab(t, false) {
				return
			}
		}
	}
	pos := t.edState.CursorPos()
	langName := ""
	if t.lang != nil {
		langName = t.lang.Name
	}
	ew.closedStack = append(ew.closedStack, ClosedTabSnapshot{
		Path:         t.path,
		Title:        t.title,
		Text:         t.buf.String(),
		Encoding:     t.enc,
		EOL:          eolString(t.crlf),
		LanguageName: langName,
		MDMode:       t.mdMode,
		Bookmarks:    slices.Clone(t.bookmarks),
		CursorLine:   pos.Line,
		CursorCol:    pos.Col,
		Dirty:        t.isDirty(),
	})
	if len(ew.closedStack) > 16 {
		ew.closedStack = ew.closedStack[len(ew.closedStack)-16:]
	}

	ew.tabs = slices.Delete(ew.tabs, idx, idx+1)
	if len(ew.tabs) == 0 {
		ew.newUntitledTab("")
	} else if ew.activeIdx >= len(ew.tabs) {
		ew.activeIdx = len(ew.tabs) - 1
	} else if ew.activeIdx > idx {
		ew.activeIdx--
	}
	ew.scheduleSessionSave()
	ew.invalidate()
}

func (ew *editorWindow) reopenClosedTab() {
	if len(ew.closedStack) == 0 {
		return
	}
	snap := ew.closedStack[len(ew.closedStack)-1]
	ew.closedStack = ew.closedStack[:len(ew.closedStack)-1]
	var t *editorTab
	if snap.Path != "" && !snap.Dirty {
		t = ew.openFile(snap.Path)
	}
	if t == nil {
		t = ew.openTextTab(snap.Title, snap.Text, snap.LanguageName)
		t.path = snap.Path
		t.enc = snap.Encoding
		t.crlf = snap.EOL != "lf"
		t.bookmarks = snap.Bookmarks
		if !snap.Dirty {
			t.savedVer = t.buf.Version()
		}
	}
	t.edState.GoTo(editor.Pos{Line: snap.CursorLine, Col: snap.CursorCol})
	ew.scheduleSessionSave()
	ew.invalidate()
}

func (ew *editorWindow) closeOtherTabs(keepIdx int) {
	if keepIdx < 0 || keepIdx >= len(ew.tabs) {
		return
	}
	keep := ew.tabs[keepIdx]
	ew.tabs = []*editorTab{keep}
	ew.activeIdx = 0
	ew.scheduleSessionSave()
	ew.invalidate()
}

func (ew *editorWindow) closeTabsRight(idx int) {
	if idx < 0 || idx >= len(ew.tabs)-1 {
		return
	}
	ew.tabs = ew.tabs[:idx+1]
	if ew.activeIdx >= len(ew.tabs) {
		ew.activeIdx = len(ew.tabs) - 1
	}
	ew.scheduleSessionSave()
	ew.invalidate()
}

func (ew *editorWindow) openFileDialog() {
	if ew.host.Headless() || ew.win == nil {
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:   ew.win,
		Title:    i18n.S("打开文件", "Open File"),
		Multiple: true,
	})
	if err != nil || len(paths) == 0 {
		return
	}
	for _, p := range paths {
		ew.openFile(p)
	}
}

func (ew *editorWindow) restoreSession() {
	data := ew.session.Load()
	if len(data.Tabs) == 0 {
		return
	}
	activeIdx := 0
	for _, st := range data.Tabs {
		var text string
		enc := ParseEncoding(string(st.Encoding))
		crlf := st.EOL != "lf"
		loaded := false
		if st.DraftFile != "" {
			if d, err := ew.session.ReadDraft(st.DraftFile); err == nil {
				text = d
				loaded = true
			}
		}
		if !loaded && st.Path != "" {
			if raw, err := os.ReadFile(st.Path); err == nil {
				if decoded, detEnc, isBin, derr := DetectAndDecode(raw); derr == nil && !isBin {
					text = decoded
					enc = detEnc
					crlf = DetectEOL(decoded) == "\r\n"
					loaded = true
				}
			}
		}
		if !loaded {
			continue
		}
		buf := editor.NewBuffer(text)
		if crlf {
			buf.SetLineEnding("\r\n")
		} else {
			buf.SetLineEnding("\n")
		}
		lang := LookupLanguageByName(st.LanguageName)
		if lang == nil && st.Path != "" {
			lang = LookupLanguageForFile(st.Path)
		}
		if lang != nil {
			buf.SetLanguage(lang)
		}
		t := &editorTab{
			id:        st.ID,
			path:      st.Path,
			title:     st.Title,
			buf:       buf,
			lang:      lang,
			enc:       enc,
			crlf:      crlf,
			readOnly:  st.ReadOnly,
			draftFile: st.DraftFile,
			bookmarks: st.Bookmarks,
			mdMode:    NormalizeMDMode(string(st.MDMode)),
			savedVer:  buf.Version(),
			lastVer:   buf.Version(),
		}
		if t.id == "" {
			t.id = ew.nextTabID()
		}
		if st.Dirty {
			t.savedVer = 0
		}
		if st.Path != "" {
			if info, err := os.Stat(st.Path); err == nil {
				t.diskMod = info.ModTime()
				t.diskSize = info.Size()
			}
			if t.isMarkdown() {
				t.mdOpts.LoadImage = markdown.FileImages(filepath.Dir(st.Path))
			}
		}
		ew.configureEditorState(t)
		t.edState.GoTo(editor.Pos{Line: st.CursorLine, Col: st.CursorCol})
		ew.tabs = append(ew.tabs, t)
		if st.ID != "" && st.ID == data.ActiveTabID {
			activeIdx = len(ew.tabs) - 1
		}
	}
	ew.activeIdx = activeIdx
}

func (ew *editorWindow) scheduleSessionSave() {
	if !ew.cfg.RestoreSession || ew.session == nil {
		return
	}
	ew.saveTimerMu.Lock()
	if ew.saveTimer != nil {
		ew.saveTimer.Stop()
	}
	ew.saveTimer = time.AfterFunc(800*time.Millisecond, ew.flushSessionNow)
	ew.saveTimerMu.Unlock()
}

func (ew *editorWindow) flushSessionNow() {
	if !ew.cfg.RestoreSession || ew.session == nil {
		return
	}
	ew.mu.Lock()
	tabs := append([]*editorTab(nil), ew.tabs...)
	activeID := ""
	if ew.activeIdx >= 0 && ew.activeIdx < len(tabs) {
		activeID = tabs[ew.activeIdx].id
	}
	ew.mu.Unlock()

	var sd SessionData
	sd.ActiveTabID = activeID
	for _, t := range tabs {
		dirty := t.isDirty()
		draftFile := ""
		if dirty || (t.path == "" && t.buf.Len() > 0) {
			if name, err := ew.session.WriteDraft(t.id, t.buf.String()); err == nil {
				draftFile = name
				t.draftFile = name
			}
		}
		langName := ""
		if t.lang != nil {
			langName = t.lang.Name
		}
		pos := t.edState.CursorPos()
		sd.Tabs = append(sd.Tabs, SessionTab{
			ID:           t.id,
			Path:         t.path,
			Title:        t.displayTitle(),
			DraftFile:    draftFile,
			Encoding:     t.enc,
			EOL:          eolString(t.crlf),
			LanguageName: langName,
			MDMode:       t.mdMode,
			ReadOnly:     t.readOnly,
			Bookmarks:    slices.Clone(t.bookmarks),
			CursorLine:   pos.Line,
			CursorCol:    pos.Col,
			Dirty:        dirty,
		})
	}
	_ = ew.session.Save(sd)
}

func (ew *editorWindow) enterFocusMode(t *editorTab) {
	if t == nil {
		return
	}
	src := t.buf.String()
	t.rtSnapshot = src
	t.rtDoc = richtext.NewDocument(richtext.ParseMarkdown(src))
	t.rtStartVersion = t.rtDoc.Version()
	t.rtLossyTags = HasLossyMarkdownConstructs(src)
	t.rtLossyDismiss = false
	t.mdMode = MDModeFocus
}

func (ew *editorWindow) syncFocusDraftIfNeeded(t *editorTab) {
	if t == nil || t.mdMode != MDModeFocus || t.rtDoc == nil {
		return
	}
	if t.rtDoc.Version() == t.rtStartVersion {
		return
	}
	md := t.rtDoc.Text().Markdown()
	t.buf.Reset(md)
	t.savedVer = 0 // mark dirty if content changed in Focus mode
	t.rtStartVersion = t.rtDoc.Version()
}

func (ew *editorWindow) setMarkdownMode(t *editorTab, next MarkdownMode) {
	if t == nil || t.mdMode == next {
		return
	}
	if t.mdMode == MDModeFocus {
		ew.syncFocusDraftIfNeeded(t)
	}
	if next == MDModeFocus {
		ew.enterFocusMode(t)
	} else {
		t.mdMode = next
	}
	ew.scheduleSessionSave()
	ew.invalidate()
}

func (ew *editorWindow) cycleMarkdownMode(t *editorTab) {
	if t == nil {
		return
	}
	order := []MarkdownMode{MDModeSource, MDModeSplit, MDModePreview, MDModeFocus}
	idx := slices.Index(order, t.mdMode)
	ew.setMarkdownMode(t, order[(idx+1)%len(order)])
}

func (ew *editorWindow) applyTextTransform(fn func(string) (string, error), okMsg string) {
	t := ew.activeTab()
	if t == nil || t.readOnly {
		return
	}
	sel := t.edState.Selection()
	if sel.Anchor != sel.Head {
		start, end := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
		orig := t.buf.Slice(start, end)
		next, err := fn(orig)
		if err != nil {
			ew.setToast(err.Error(), true)
			return
		}
		t.edState.Insert(next)
	} else {
		orig := t.buf.String()
		next, err := fn(orig)
		if err != nil {
			ew.setToast(err.Error(), true)
			return
		}
		t.buf.Edit(editor.Edit{Start: 0, End: t.buf.Len(), Text: next})
	}
	if okMsg != "" {
		ew.setToast(okMsg, false)
	}
	ew.scheduleSessionSave()
	ew.invalidate()
}

func (ew *editorWindow) setToast(msg string, isErr bool) {
	ew.toastText = msg
	ew.toastIsError = isErr
	ew.toastUntil = time.Now().Add(3 * time.Second)
	ew.invalidate()
}

func (ew *editorWindow) readClipboard() string {
	if cb := ew.host.Clipboard(); cb != nil {
		if c, err := cb.Read(); err == nil && c != nil {
			return c.Text
		}
	}
	if ew.host.Headless() {
		return ""
	}
	return mygo.Clipboard.ReadText()
}

func (ew *editorWindow) writeClipboard(text string) {
	if cb := ew.host.Clipboard(); cb != nil {
		_ = cb.WriteText(text, PluginID)
		return
	}
	if ew.host.Headless() {
		return
	}
	mygo.Clipboard.WriteText(text)
}

func (ew *editorWindow) revealInExplorer(path string) {
	if path == "" || ew.host.Headless() {
		return
	}
	_ = exec.Command("explorer.exe", "/select,", filepath.Clean(path)).Start()
}

func (ew *editorWindow) jumpBookmark(t *editorTab, dir int) {
	if t == nil || len(t.bookmarks) == 0 {
		return
	}
	cur := t.edState.CursorPos().Line
	target := t.bookmarks[0]
	if dir > 0 {
		for _, ln := range t.bookmarks {
			if ln > cur {
				target = ln
				break
			}
		}
	} else {
		target = t.bookmarks[len(t.bookmarks)-1]
		for i := len(t.bookmarks) - 1; i >= 0; i-- {
			if t.bookmarks[i] < cur {
				target = t.bookmarks[i]
				break
			}
		}
	}
	t.edState.GoTo(editor.Pos{Line: target, Col: 0})
	ew.invalidate()
}

func (ew *editorWindow) handleShortcuts(c *ui.Context, root ui.Element) {
	t := ew.activeTab()
	if root.Shortcut(ui.Cmd, ui.KeyN) {
		ew.newUntitledTab("")
	}
	if root.Shortcut(ui.Cmd, ui.KeyO) {
		ew.openFileDialog()
	}
	if root.Shortcut(ui.Cmd, ui.KeyS) {
		ew.saveActiveTab(false)
	}
	if root.Shortcut(ui.Cmd|ui.Shift, ui.KeyS) {
		ew.saveActiveTab(true)
	}
	if root.Shortcut(ui.Cmd, ui.KeyW) {
		ew.closeTab(ew.activeIdx)
	}
	if root.Shortcut(ui.Cmd|ui.Shift, ui.KeyT) {
		ew.reopenClosedTab()
	}
	if root.Shortcut(ui.Cmd|ui.Shift, ui.KeyF) {
		ew.searchOpen = !ew.searchOpen
		if ew.searchOpen {
			ew.searchFocusOnce = true
		}
	}
	if root.Shortcut(ui.Cmd|ui.Shift, ui.KeyP) && t != nil && t.isMarkdown() {
		ew.cycleMarkdownMode(t)
	}
	if root.Shortcut(ui.Alt, ui.KeyZ) && t != nil {
		t.edState.SoftWrap = !t.edState.SoftWrap
		ew.invalidate()
	}
	if root.Shortcut(ui.Cmd, ui.KeyF2) && t != nil {
		t.toggleBookmark(t.edState.CursorPos().Line)
		ew.scheduleSessionSave()
	}
	if root.Shortcut(0, ui.KeyF2) && t != nil {
		ew.jumpBookmark(t, 1)
	}
	if root.Shortcut(ui.Shift, ui.KeyF2) && t != nil {
		ew.jumpBookmark(t, -1)
	}
	if root.Shortcut(ui.Cmd, ui.KeyEqual) {
		ew.fontDelta = min(ew.fontDelta+1, 12)
	}
	if root.Shortcut(ui.Cmd, ui.KeyMinus) {
		ew.fontDelta = max(ew.fontDelta-1, -4)
	}
	if root.Shortcut(ui.Cmd, ui.Key0) {
		ew.fontDelta = 0
	}
	if root.Shortcut(ui.Cmd, ui.KeyTab) && len(ew.tabs) > 1 {
		ew.activeIdx = (ew.activeIdx + 1) % len(ew.tabs)
	}
	if root.Shortcut(ui.Cmd|ui.Shift, ui.KeyTab) && len(ew.tabs) > 1 {
		ew.activeIdx = (ew.activeIdx - 1 + len(ew.tabs)) % len(ew.tabs)
	}
	_ = c
}

func (ew *editorWindow) render(c *ui.Context) {
	pal := pureui.ApplyTheme(c)
	t := c.Theme()
	ew.mu.Lock()
	active := ew.activeTab()
	if active != nil && active.buf.Version() != active.lastVer {
		active.lastVer = active.buf.Version()
		ew.lastWatchVer = active.lastVer
		ew.scheduleSessionSave()
	}
	ew.mu.Unlock()

	shell := ui.Column(c).Fill()
	if pal.Vibrant {
		shell.Background(ui.Transparent).Radius(8).Border(1, pal.BorderStrong).InsetShadow(0, 1, 0, 0, pal.Specular).Clip()
	} else {
		shell.Background(pal.Bg)
	}

	ew.handleShortcuts(c, shell)

	shell.Children(func() {
		// 1. Integrated Mica TitleBar with icon-first primary toolbar.
		pureui.WindowTitleBar(c, pal, pureui.IconFileCode, ui.Hex("#4F46E5"), ui.Hex("#06B6D4"), "PureEdit", "", 40, func() {
			ew.renderToolbarActions(c, pal, active)
		})

		// 2. Sleek tab strip.
		ew.renderTabStrip(c, pal)

		// 3. Contextual banners (only rendered when active).
		if active != nil {
			ew.renderBanners(c, pal, active)
		}

		// 4. Main workspace (Diff / Markdown Focus / Split / Preview / Source).
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			if ew.diffOpen {
				ew.renderDiffView(c, pal, t, active)
			} else if active != nil {
				ew.renderTabContent(c, pal, t, active)
			}
		})

		// 5. Optional Find in Files drawer.
		if ew.searchOpen {
			ew.renderSearchDrawer(c, pal)
		}

		// 6. Compact 26px status bar.
		ew.renderStatusBar(c, pal, active)
	})

	// Floating popovers & subtle toast overlay.
	ew.renderActivePopover(c, pal, active)
	if ew.toastText != "" && time.Now().Before(ew.toastUntil) {
		fg, bg, br := pal.Text, pal.BgElevated, pal.BorderStrong
		if ew.toastIsError {
			fg, bg, br = pal.Danger, pal.DangerSoft, pal.Danger.Alpha(0.35)
		}
		ui.Overlay(c, func() {
			ui.Row(c).Absolute().Right(14).Bottom(34).Padding(6, 12).Radius(8).
				Background(bg).Border(1, br).Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.25)).
				Transition(pureui.PopoverTransition).Children(func() {
				ui.Text(c, ew.toastText).FontSize(11.5).TextColor(fg)
			})
		})
	}
}

func (ew *editorWindow) renderToolbarActions(c *ui.Context, pal pureui.Palette, active *editorTab) {
	ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
		if pureui.IconButton(c, pureui.IconFolderOpen, i18n.S("打开文件", "Open File"), i18n.S("打开文件 (Ctrl+O)", "Open File (Ctrl+O)"), false, false, pal).Clicked() {
			ew.openFileDialog()
		}
		if pureui.IconButton(c, pureui.IconSave, i18n.S("保存", "Save"), i18n.S("保存 (Ctrl+S)", "Save (Ctrl+S)"), false, false, pal).Clicked() {
			ew.saveActiveTab(false)
		}
		if pureui.IconButton(c, pureui.IconSearch, i18n.S("查找替换", "Find & Replace"), i18n.S("查找与替换 (Ctrl+F)", "Find & Replace (Ctrl+F)"), false, false, pal).Clicked() && active != nil {
			active.edState.Run(editor.Find)
		}
		if pureui.IconButton(c, pureui.IconSearchCode, i18n.S("全局查找", "Find in Files"), i18n.S("多文件/标签查找 (Ctrl+Shift+F)", "Find in Tabs / Folder (Ctrl+Shift+F)"), ew.searchOpen, false, pal).Clicked() {
			ew.searchOpen = !ew.searchOpen
			if ew.searchOpen {
				ew.searchFocusOnce = true
			}
		}
		if pureui.IconButton(c, pureui.IconGitCompare, i18n.S("文本对比", "Compare"), i18n.S("对比当前文件与磁盘/剪贴板/其他标签", "Compare against disk, clipboard, or another tab"), ew.diffOpen, false, pal).Clicked() {
			if ew.diffOpen {
				ew.diffOpen = false
			} else {
				ew.openDiff("disk")
			}
		}

		// Markdown 3-mode + Focus (Typora) switcher shown when editing Markdown.
		if active != nil && active.isMarkdown() {
			ui.Box(c).Width(1).Height(16).Background(pal.Border).Margin(0, 4)
			ui.Row(c).Gap(2).Padding(2, 2).Radius(7).Background(pal.ControlBg).Border(1, pal.Border).Children(func() {
				modes := []struct {
					m    MarkdownMode
					icon *ui.SVG
					tip  string
				}{
					{MDModeSource, pureui.IconCode, i18n.S("源码模式 (Ctrl+Shift+P)", "Source Mode (Ctrl+Shift+P)")},
					{MDModeSplit, pureui.IconColumns, i18n.S("分栏实时预览 (Ctrl+Shift+P)", "Split Live Preview (Ctrl+Shift+P)")},
					{MDModePreview, pureui.IconBookOpen, i18n.S("阅读预览 (Ctrl+Shift+P)", "Reading Preview (Ctrl+Shift+P)")},
					{MDModeFocus, pureui.IconFeather, i18n.S("专注写作 · 类 Typora (Ctrl+Shift+P)", "Focus Writing · Typora Style (Ctrl+Shift+P)")},
				}
				for _, item := range modes {
					btn := pureui.IconButton(c, item.icon, item.tip, item.tip, active.mdMode == item.m, false, pal).Size(24, 22).Radius(5)
					if btn.Clicked() {
						ew.setMarkdownMode(active, item.m)
					}
				}
			})
		}

		ui.Box(c).Width(1).Height(16).Background(pal.Border).Margin(0, 4)
		wrapOn := active != nil && active.edState.SoftWrap
		if pureui.IconButton(c, pureui.IconWrapText, i18n.S("自动换行", "Word Wrap"), i18n.S("切换自动换行 (Alt+Z)", "Toggle Word Wrap (Alt+Z)"), wrapOn, false, pal).Clicked() && active != nil {
			active.edState.SoftWrap = !active.edState.SoftWrap
		}
		if pureui.IconButton(c, pureui.IconWrench, i18n.S("文本工具", "Tools"), i18n.S("格式化、编码转换、行处理与日志追踪", "Format, encode, line ops & log tail"), ew.openPopover == popTools, false, pal).Clicked() {
			ew.togglePopover(popTools)
		}
		if pureui.IconButton(c, pureui.IconPin, i18n.S("置顶", "Always on Top"), i18n.S("窗口置顶", "Toggle Always on Top"), ew.alwaysOnTop, false, pal).Clicked() {
			ew.alwaysOnTop = !ew.alwaysOnTop
			if ew.win != nil {
				ew.win.SetAlwaysOnTop(ew.alwaysOnTop)
			}
		}
		if pureui.IconButton(c, pureui.IconSettings, i18n.S("设置", "Settings"), i18n.S("PureEdit 设置", "PureEdit Settings"), false, false, pal).Clicked() {
			ew.host.OpenSettings(PluginID)
		}
	})
}

func (ew *editorWindow) renderTabStrip(c *ui.Context, pal pureui.Palette) {
	ui.Row(c).FillWidth().Height(34).Shrink(0).Padding(0, 8, 0, 8).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(pal.Border).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
				for i, tab := range ew.tabs {
					idx := i
					tb := tab
					isActive := idx == ew.activeIdx
					bg := ui.Transparent
					fg := pal.TextSecondary
					if isActive {
						bg = pal.CardBg
						fg = pal.Text
					}
					chip := ui.Row(c.Key(tb.id)).Height(26).Padding(0, 6, 0, 10).Gap(6).Radius(6).
						Background(bg).AlignItems(ui.Center).Shrink(0).Transition(pureui.FastHoverTransition)
					if isActive {
						chip.Border(1, pal.Border)
					} else if chip.Hovered() {
						chip.Background(pal.CardHover)
					}
					if tb.path != "" {
						chip.Tooltip(tb.path)
					}
					chip.ContextMenu(func(m *ui.Menu) {
						if m.Item(i18n.S("关闭", "Close")).Chosen() {
							ew.closeTab(idx)
						}
						if m.Item(i18n.S("关闭其他标签", "Close Others")).Chosen() {
							ew.closeOtherTabs(idx)
						}
						if m.Item(i18n.S("关闭右侧标签", "Close to the Right")).Chosen() {
							ew.closeTabsRight(idx)
						}
						if tb.path != "" {
							m.Separator()
							if m.Item(i18n.S("复制文件路径", "Copy Path")).Chosen() {
								ew.writeClipboard(tb.path)
							}
							if m.Item(i18n.S("在资源管理器中显示", "Reveal in Explorer")).Chosen() {
								ew.revealInExplorer(tb.path)
							}
						}
						if len(ew.tabs) > 1 && idx != ew.activeIdx {
							m.Separator()
							if m.Item(i18n.S("与当前标签对比", "Compare with Active Tab")).Chosen() {
								ew.openDiff("tab:" + tb.id)
							}
						}
					})
					chip.Children(func() {
						if tb.isDirty() {
							ui.Box(c).Size(6, 6).Radius(3).Background(pal.Accent).Shrink(0)
						}
						titleBtn := ui.ButtonBase(c).Height(24).AlignItems(ui.Center).FocusRing(false).
							Label(tb.displayTitle()).OnClick(func() {
							if ew.activeIdx != idx {
								if prev := ew.activeTab(); prev != nil {
									ew.syncFocusDraftIfNeeded(prev)
								}
								ew.activeIdx = idx
								ew.invalidate()
							}
						})
						titleBtn.Children(func() {
							ui.Text(c, tb.displayTitle()).FontSize(11.5).FontWeight(mapBoolWeight(isActive)).
								SingleLine().TextColor(fg).MaxWidth(160)
						})
						closeBtn := ui.ButtonBase(c).Size(18, 18).Radius(4).Center().FocusRing(false).
							Label(i18n.S("关闭标签", "Close tab")).OnClick(func() { ew.closeTab(idx) })
						if closeBtn.Hovered() {
							closeBtn.Background(pal.CardHover)
						}
						closeBtn.Children(func() {
							ui.Icon(c, pureui.IconClose).Size(10, 10).TextColor(pal.TextMuted)
						})
					})
				}
			})
		})
		if pureui.IconButton(c, pureui.IconPlus, i18n.S("新建标签", "New Tab"), i18n.S("新建标签页 (Ctrl+N)", "New Tab (Ctrl+N)"), false, false, pal).Size(24, 24).Clicked() {
			ew.newUntitledTab("")
		}
	})
}

func mapBoolWeight(active bool) int {
	if active {
		return 600
	}
	return 400
}

func (ew *editorWindow) renderBanners(c *ui.Context, pal pureui.Palette, active *editorTab) {
	if active.diskStale && !active.diskIgnore {
		ui.Row(c).FillWidth().Padding(5, 12).Gap(8).AlignItems(ui.Center).
			Background(pal.AccentSoft).BorderWidth(0, 0, 1, 0).BorderColor(pal.Accent.Alpha(0.25)).Children(func() {
			ui.Icon(c, pureui.IconAlertCircle).Size(13, 13).TextColor(pal.Accent)
			ui.Text(c, i18n.S("文件已在外部修改", "File changed on disk")).FontSize(11.5).TextColor(pal.Text)
			ui.Spacer(c)
			if ui.Button(c, i18n.S("重载", "Reload")).Height(22).Padding(0, 10).Clicked() {
				ew.reloadTabFromDisk(active, active.tailLog)
			}
			if ui.Button(c, i18n.S("忽略", "Ignore")).Height(22).Padding(0, 10).Clicked() {
				active.diskIgnore = true
			}
		})
	}
	if active.largeFile {
		ui.Row(c).FillWidth().Padding(4, 12).Gap(8).AlignItems(ui.Center).
			Background(pal.CardBg).BorderWidth(0, 0, 1, 0).BorderColor(pal.Border).Children(func() {
			ui.Text(c, i18n.F("大文件模式（>%d MB）：已关闭软换行与语法高亮以保障流畅", "Large file mode (>%d MB): wrap & highlighting disabled", ew.cfg.LargeFileThresholdMB)).
				FontSize(11).TextColor(pal.TextMuted)
			ui.Spacer(c)
			if active.lang != nil && active.buf.Language() == nil {
				if ui.Button(c, i18n.S("启用高亮", "Enable Highlight")).Height(20).Padding(0, 8).Clicked() {
					active.buf.SetLanguage(active.lang)
				}
			}
		})
	}
	if active.mdMode == MDModeFocus && len(active.rtLossyTags) > 0 && !active.rtLossyDismiss {
		ui.Row(c).FillWidth().Padding(5, 12).Gap(8).AlignItems(ui.Center).
			Background(pal.CardBg).BorderWidth(0, 0, 1, 0).BorderColor(pal.Border).Children(func() {
			ui.Icon(c, pureui.IconInfo).Size(13, 13).TextColor(pal.Accent)
			ui.Text(c, i18n.S("含表格/代码语言等复杂结构，专注模式保存时将简化格式", "Contains tables or fenced languages; Focus mode normalizes on save")).
				FontSize(11).TextColor(pal.TextSecondary)
			ui.Spacer(c)
			if ui.Button(c, i18n.S("切回分栏", "Switch to Split")).Height(22).Padding(0, 10).Clicked() {
				if active.rtSnapshot != "" {
					active.buf.Reset(active.rtSnapshot)
				}
				active.mdMode = MDModeSplit
			}
			if ui.Button(c, i18n.S("知道了", "Dismiss")).Height(22).Padding(0, 10).Clicked() {
				active.rtLossyDismiss = true
			}
		})
	}
}

func (ew *editorWindow) renderStatusBar(c *ui.Context, pal pureui.Palette, active *editorTab) {
	ui.Row(c).FillWidth().Height(26).Shrink(0).Padding(0, 10, 0, 12).Gap(10).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(pal.Border).Children(func() {
		if active == nil {
			return
		}
		pos := active.edState.CursorPos()
		sel := active.edState.Selection()
		if ui.ButtonBase(c).Height(22).Padding(0, 4).Radius(4).Label(i18n.S("跳转到行", "Go to Line")).
			Tooltip(i18n.S("跳转到行 (Ctrl+G)", "Go to Line (Ctrl+G)")).
			OnClick(func() { active.edState.Run(editor.GoToLine) }).Children(func() {
			ui.Text(c, i18n.F("行 %d, 列 %d", "Ln %d, Col %d", pos.Line+1, pos.Col+1)).FontSize(11).TextColor(pal.TextSecondary).SingleLine()
		}) != (ui.Element{}) {
		}
		if sel.Anchor != sel.Head {
			selLen := max(sel.Anchor, sel.Head) - min(sel.Anchor, sel.Head)
			ui.Text(c, i18n.F("已选 %d", "Sel %d", selLen)).FontSize(11).TextColor(pal.TextMuted).SingleLine()
		}
		ui.Text(c, i18n.F("%d 行 · %d 字节", "%d ln · %d B", active.buf.LineCount(), active.buf.Len())).
			FontSize(11).TextColor(pal.TextMuted).SingleLine()
		if len(active.bookmarks) > 0 {
			ui.Row(c).Gap(3).AlignItems(ui.Center).Padding(1, 6).Radius(999).Background(pal.AccentSoft).Children(func() {
				ui.Icon(c, pureui.IconBookmark).Size(10, 10).TextColor(pal.Accent)
				ui.Text(c, strconv.Itoa(len(active.bookmarks))).FontSize(10).FontWeight(600).TextColor(pal.Accent)
			})
		}
		if active.tailLog {
			pureui.PillBadge(c, i18n.S("追踪中", "Tail"), pal.Accent, pal.AccentSoft)
		}
		if active.readOnly {
			pureui.PillBadge(c, i18n.S("只读", "RO"), pal.TextSecondary, pal.ControlBg)
		}
		ui.Spacer(c)

		indentLabel := i18n.F("空格: %d", "Spaces: %d", active.edState.TabSize)
		if active.edState.Indent == editor.IndentTabs {
			indentLabel = i18n.F("制表符: %d", "Tabs: %d", active.edState.TabSize)
		}
		statusPill(c, pal, indentLabel, i18n.S("切换空格/制表符缩进", "Toggle spaces / tabs"), func() {
			if active.edState.Indent == editor.IndentTabs {
				active.edState.Indent = editor.IndentSpaces
			} else {
				active.edState.Indent = editor.IndentTabs
			}
		})
		eolLabel := "LF"
		if active.crlf {
			eolLabel = "CRLF"
		}
		statusPill(c, pal, eolLabel, i18n.S("切换 CRLF / LF 换行符", "Toggle CRLF / LF line ending"), func() {
			active.crlf = !active.crlf
			if active.crlf {
				active.buf.SetLineEnding("\r\n")
			} else {
				active.buf.SetLineEnding("\n")
			}
			active.savedVer = 0
			ew.scheduleSessionSave()
		})
		statusPill(c, pal, active.enc.Label(), i18n.S("切换或重新解码文件编码", "Convert or reopen with encoding"), func() {
			ew.togglePopover(popEncoding)
		})
		langName := i18n.S("纯文本", "Plain Text")
		if active.lang != nil {
			langName = active.lang.Name
		}
		statusPill(c, pal, langName, i18n.S("切换语法高亮语言", "Select syntax language"), func() {
			ew.togglePopover(popLanguage)
		})
	})
}

func statusPill(c *ui.Context, pal pureui.Palette, label, tip string, onClick func()) {
	b := ui.ButtonBase(c).Height(20).Padding(0, 6).Radius(4).AlignItems(ui.Center).FocusRing(false).
		Label(label).Tooltip(tip).OnClick(onClick)
	if b.Hovered() {
		b.Background(pal.CardHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(pal.TextSecondary).SingleLine()
	})
}

func (ew *editorWindow) togglePopover(kind popoverKind) {
	if ew.openPopover == kind {
		ew.openPopover = popNone
	} else {
		ew.openPopover = kind
		if kind == popLanguage {
			ew.langFilter = ""
		}
	}
	ew.invalidate()
}

func eolString(crlf bool) string {
	if crlf {
		return "crlf"
	}
	return "lf"
}
