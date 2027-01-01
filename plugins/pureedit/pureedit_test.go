package pureedit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/richtext"
	"golang.org/x/text/encoding/simplifiedchinese"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/storage"
)

type stubHost struct {
	paths core.Paths
	cfg   *config.Manager
	bus   *purekit.Bus
}

func newStubHost(t *testing.T) *stubHost {
	t.Helper()
	home := t.TempDir()
	paths := core.Paths{
		Home:     home,
		Settings: filepath.Join(home, "settings.json"),
		Logs:     filepath.Join(home, "logs"),
	}
	return &stubHost{
		paths: paths,
		cfg:   config.Load(paths.Settings),
		bus:   purekit.NewBus(),
	}
}

func (h *stubHost) Paths() core.Paths                               { return h.paths }
func (h *stubHost) Config(id string) config.Section                 { return h.cfg.Section(id) }
func (h *stubHost) HostConfig() config.HostConfig                   { return h.cfg.Host() }
func (h *stubHost) SaveHostConfig(c config.HostConfig) error        { return h.cfg.SaveHost(c) }
func (h *stubHost) Storage(string) storage.PluginStorage            { return nil }
func (h *stubHost) Log() *core.Logger                               { return nil }
func (h *stubHost) Clipboard() clipboard.Service                    { return nil }
func (h *stubHost) Bus() *purekit.Bus                               { return h.bus }
func (h *stubHost) OpenSettings(string)                             {}
func (h *stubHost) ExecuteCommand(core.Command, ...string)          {}
func (h *stubHost) HotkeyError(core.Command) string                 { return "" }
func (h *stubHost) ReloadHotkeys()                                  {}
func (h *stubHost) RebuildTray()                                    {}
func (h *stubHost) Notify(string, string)                           {}
func (h *stubHost) NotifyRich(purekit.Notification)                 {}
func (h *stubHost) NotifyWindowClosed()                             {}
func (h *stubHost) SetGlobalHookSuppressed(string, bool)            {}
func (h *stubHost) IsGlobalHookSuppressed() bool                    { return false }
func (h *stubHost) ModuleEnabled(id core.ModuleID) bool             { return id == core.ModuleEdit }
func (h *stubHost) Headless() bool                                  { return true }
func (h *stubHost) InvalidateSettings()                             {}
func (h *stubHost) InvalidateTray()                                 {}
func (h *stubHost) IsElevated() bool                                { return false }

func TestEncodingRoundTripAndBinaryDetect(t *testing.T) {
	sample := "你好 PureEdit!\nLine 2\n"

	for _, tc := range []struct {
		enc  Encoding
		crlf bool
	}{
		{EncodingUTF8, false},
		{EncodingUTF8, true},
		{EncodingUTF8BOM, true},
		{EncodingUTF16LE, false},
		{EncodingUTF16BE, true},
		{EncodingGB18030, true},
	} {
		raw, err := EncodeWith(sample, tc.enc, tc.crlf)
		if err != nil {
			t.Fatalf("EncodeWith(%s): %v", tc.enc, err)
		}
		got, det, isBin, err := DetectAndDecode(raw)
		if err != nil {
			t.Fatalf("DetectAndDecode(%s): %v", tc.enc, err)
		}
		if isBin {
			t.Fatalf("DetectAndDecode(%s) wrongly flagged binary", tc.enc)
		}
		if det != tc.enc {
			t.Fatalf("DetectAndDecode(%s) got enc=%s", tc.enc, det)
		}
		want := sample
		if tc.crlf {
			want = strings.ReplaceAll(sample, "\n", "\r\n")
		}
		if got != want {
			t.Fatalf("round-trip %s mismatch: got %q want %q", tc.enc, got, want)
		}
	}

	// Explicitly verify raw GBK bytes without BOM decode as GB18030.
	gbkRaw, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("中文GBK测试"))
	if err != nil {
		t.Fatal(err)
	}
	got, enc, isBin, err := DetectAndDecode(gbkRaw)
	if err != nil || isBin || enc != EncodingGB18030 || got != "中文GBK测试" {
		t.Fatalf("GBK detect = (%q, %s, %v, %v)", got, enc, isBin, err)
	}

	// Binary detection.
	bin := []byte{0x7F, 'E', 'L', 'F', 0x00, 0x01, 0x02, 0x00}
	if _, _, isBin, _ := DetectAndDecode(bin); !isBin {
		t.Fatal("expected ELF bytes to be detected as binary")
	}
}

func TestExtraWindowsTokenizers(t *testing.T) {
	hasKind := func(toks []editor.Token, want editor.TokenKind) bool {
		for _, tk := range toks {
			if tk.Kind == want {
				return true
			}
		}
		return false
	}

	ps := LookupLanguageForFile("deploy.ps1")
	if ps == nil || ps.Name != "PowerShell" {
		t.Fatalf("expected PowerShell language, got %+v", ps)
	}
	toks, st := ps.Tokenizer.Tokenize(`<# block comment`, 0, nil)
	if st != 1 || !hasKind(toks, editor.TokenComment) {
		t.Fatalf("PowerShell block comment open failed: st=%d toks=%+v", st, toks)
	}
	toks, st = ps.Tokenizer.Tokenize(`end #> $name = Get-Item -eq "ok"`, st, nil)
	if st != 0 || !hasKind(toks, editor.TokenVariable) || !hasKind(toks, editor.TokenFunction) || !hasKind(toks, editor.TokenOperator) || !hasKind(toks, editor.TokenString) {
		t.Fatalf("PowerShell line failed: st=%d toks=%+v", st, toks)
	}

	bat := LookupLanguageForFile("run.cmd")
	if bat == nil || bat.Name != "Batch" {
		t.Fatalf("expected Batch language, got %+v", bat)
	}
	btoks, _ := bat.Tokenizer.Tokenize(`set "FOO=%BAR%"`, 0, nil)
	if !hasKind(btoks, editor.TokenKeyword) || !hasKind(btoks, editor.TokenString) {
		t.Fatalf("Batch line failed: %+v", btoks)
	}

	reg := LookupLanguageForFile("tweak.reg")
	if reg == nil || reg.Name != "Registry" {
		t.Fatalf("expected Registry language, got %+v", reg)
	}
	rtoks, _ := reg.Tokenizer.Tokenize(`[HKEY_CURRENT_USER\Software\Test]`, 0, nil)
	if !hasKind(rtoks, editor.TokenHeading) {
		t.Fatalf("Registry header failed: %+v", rtoks)
	}

	lg := LookupLanguageForFile("app.log")
	if lg == nil || lg.Name != "Log" {
		t.Fatalf("expected Log language, got %+v", lg)
	}
	ltoks, _ := lg.Tokenizer.Tokenize(`2027-01-01 12:00:00 ERROR failed code=500`, 0, nil)
	if !hasKind(ltoks, editor.TokenNumber) || !hasKind(ltoks, editor.TokenInvalid) {
		t.Fatalf("Log line failed: %+v", ltoks)
	}

	iss := LookupLanguageForFile("pureutils.iss")
	if iss == nil || iss.Name != "Inno Setup" {
		t.Fatalf("expected Inno Setup language, got %+v", iss)
	}
	itoks, _ := iss.Tokenizer.Tokenize(`#define AppVersion "1.0"`, 0, nil)
	if !hasKind(itoks, editor.TokenMeta) {
		t.Fatalf("Inno Setup directive failed: %+v", itoks)
	}
}

func TestTextOps(t *testing.T) {
	pretty, err := FormatJSON(`{"b":1,"a":"<tag>"}`)
	if err != nil || !strings.Contains(pretty, "\n  \"a\": \"<tag>\"") {
		t.Fatalf("FormatJSON = (%q, %v)", pretty, err)
	}
	mini, err := MinifyJSON(pretty)
	if err != nil || mini != `{"a":"<tag>","b":1}` {
		t.Fatalf("MinifyJSON = (%q, %v)", mini, err)
	}
	if _, err := FormatJSON(`{bad`); err == nil {
		t.Fatal("expected FormatJSON error on invalid input")
	}

	xmlOut, err := FormatXML(`<root><item id="1">hello</item><empty></empty></root>`)
	if err != nil || !strings.Contains(xmlOut, "\n  <item id=\"1\">hello</item>") {
		t.Fatalf("FormatXML = (%q, %v)", xmlOut, err)
	}

	b64 := Base64Encode("PureEdit 中文")
	dec, err := Base64Decode(b64)
	if err != nil || dec != "PureEdit 中文" {
		t.Fatalf("Base64 round-trip failed: (%q, %v)", dec, err)
	}

	ue := URLEncode("a b&c=中文")
	ud, err := URLDecode(ue)
	if err != nil || ud != "a b&c=中文" {
		t.Fatalf("URL round-trip failed: (%q, %v)", ud, err)
	}

	esc := JSONEscapeString("line1\n\"line2\"")
	unesc, err := JSONUnescapeString(esc)
	if err != nil || unesc != "line1\n\"line2\"" {
		t.Fatalf("JSON string escape round-trip failed: (%q, %v)", unesc, err)
	}

	m, sh := HashSummary("pureedit")
	if len(m) != 32 || len(sh) != 64 {
		t.Fatalf("HashSummary lengths = (%d, %d)", len(m), len(sh))
	}

	if got := RemoveEmptyLines("a\n\n  \nb"); got != "a\nb" {
		t.Fatalf("RemoveEmptyLines = %q", got)
	}
	if got := SortLinesDesc("a\nc\nb"); got != "c\nb\na" {
		t.Fatalf("SortLinesDesc = %q", got)
	}
	if got := DeduplicateLinesPreserveOrder("b\na\nb\nc\na"); got != "b\na\nc" {
		t.Fatalf("DeduplicateLinesPreserveOrder = %q", got)
	}
}

func TestMarkdownLossyDetectAndFocusSync(t *testing.T) {
	simple := "# Title\n\nHello **world**\n\n- item 1\n"
	if tags := HasLossyMarkdownConstructs(simple); len(tags) != 0 {
		t.Fatalf("expected no lossy tags for simple md, got %v", tags)
	}

	complex := "# Title\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n```go\nfunc main() {}\n```\n\n[^1]: note\n"
	tags := HasLossyMarkdownConstructs(complex)
	for _, want := range []string{"table", "code_lang", "footnote"} {
		found := false
		for _, g := range tags {
			if g == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected lossy tag %q in %v", want, tags)
		}
	}

	// Verify Focus mode preserves untouched Markdown buffer when user doesn't edit.
	h := newStubHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	ew := p.ensureWindow()
	tb := ew.openTextTab("notes.md", complex, "Markdown")
	ew.enterFocusMode(tb)
	if tb.mdMode != MDModeFocus || len(tb.rtLossyTags) == 0 {
		t.Fatalf("expected focus mode with lossy tags, mode=%s tags=%v", tb.mdMode, tb.rtLossyTags)
	}
	ew.syncFocusDraftIfNeeded(tb)
	if tb.buf.String() != complex {
		t.Fatalf("untouched focus mode unexpectedly mutated buffer:\n%s", tb.buf.String())
	}

	// Verify Focus mode edits sync back to Markdown buffer.
	tb.rtDoc.SetText(richtext.ParseMarkdown("# Updated\n\nNew line"))
	ew.syncFocusDraftIfNeeded(tb)
	if !strings.Contains(tb.buf.String(), "# Updated") || !tb.isDirty() {
		t.Fatalf("expected edited focus mode to sync back and mark dirty, buf=%q dirty=%v", tb.buf.String(), tb.isDirty())
	}
}

func TestSessionRestoreAndClosedTabReopen(t *testing.T) {
	h := newStubHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	filePath := filepath.Join(dir, "hello.go")
	if err := os.WriteFile(filePath, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ew := p.ensureWindow()
	t1 := ew.openFile(filePath)
	t1.toggleBookmark(1)
	t2 := ew.openTextTab("scratch.txt", "unsaved draft content", "")
	t2.savedVer = 0 // mark dirty
	ew.flushSessionNow()

	// Write an orphan draft to verify cleanup.
	orphan := filepath.Join(ew.session.draftsDir(), "orphan.txt")
	_ = os.WriteFile(orphan, []byte("old"), 0o600)
	ew.flushSessionNow()
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("expected orphan draft removed, err=%v", err)
	}

	// Simulate restart.
	ew2 := newEditorWindow(p, h, p.Config(), ew.session)
	if len(ew2.tabs) != 2 {
		t.Fatalf("expected 2 restored tabs, got %d", len(ew2.tabs))
	}
	if ew2.tabs[0].path != filePath || len(ew2.tabs[0].bookmarks) != 1 || ew2.tabs[0].bookmarks[0] != 1 {
		t.Fatalf("file tab restore mismatch: path=%q bookmarks=%v", ew2.tabs[0].path, ew2.tabs[0].bookmarks)
	}
	if ew2.tabs[1].buf.String() != "unsaved draft content" {
		t.Fatalf("draft tab restore mismatch: %q", ew2.tabs[1].buf.String())
	}

	// Test Ctrl+Shift+T closed tab stack.
	ew2.closeTab(1)
	if len(ew2.tabs) != 1 {
		t.Fatalf("expected 1 tab after close, got %d", len(ew2.tabs))
	}
	ew2.reopenClosedTab()
	if len(ew2.tabs) != 2 || ew2.tabs[1].buf.String() != "unsaved draft content" {
		t.Fatalf("expected reopened closed tab, got count=%d", len(ew2.tabs))
	}
}

func TestSearchTabsAndFolder(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, ".git", "ignored.txt"), []byte("Needle secret"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "doc.md"), []byte("first line\nhello Needle world\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "code.go"), []byte("package x\n// needle here\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0x00, 'n', 'e', 'e', 'd', 'l', 'e'}, 0o644)

	matches, err := SearchFolder(context.Background(), SearchOptions{
		Query:         "needle",
		Folder:        dir,
		GlobFilter:    "*.md;*.go",
		Scope:         "folder",
		CaseSensitive: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 folder matches, got %+v", matches)
	}

	tabMatches, err := SearchTabs(context.Background(), []TabSearchInput{
		{ID: "t1", Title: "a.txt", Text: "alpha\nbeta gamma\nbetax"},
	}, SearchOptions{
		Query:     "beta",
		WholeWord: true,
		Scope:     "tabs",
	})
	if err != nil || len(tabMatches) != 1 || tabMatches[0].Line != 1 {
		t.Fatalf("SearchTabs whole word = (%+v, %v)", tabMatches, err)
	}
}

func TestPluginBusAndLargeFileThreshold(t *testing.T) {
	h := newStubHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	if !h.Bus().Has(purekit.CapTextEdit) {
		t.Fatal("expected CapTextEdit registered")
	}
	exts, err := purekit.CallTextEditSupportedExts(context.Background(), h.Bus())
	if err != nil || len(exts) < 20 {
		t.Fatalf("CallTextEditSupportedExts = (%d exts, %v)", len(exts), err)
	}

	// Verify large-file mode auto-disables syntax highlight & soft wrap.
	cfg := p.Config()
	cfg.LargeFileThresholdMB = 1
	if err := p.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(t.TempDir(), "big.log")
	payload := strings.Repeat("2027-01-01 INFO hello world line\n", 40000) // ~1.3 MB
	if err := os.WriteFile(bigFile, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	p.OpenPaths([]string{bigFile})
	tb := p.ensureWindow().activeTab()
	if !tb.largeFile || tb.buf.Language() != nil || tb.edState.SoftWrap {
		t.Fatalf("expected large-file safe mode: large=%v lang=%v wrap=%v", tb.largeFile, tb.buf.Language(), tb.edState.SoftWrap)
	}
}
