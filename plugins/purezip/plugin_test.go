package purezip

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/storage"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purezip/archive"
)

type mockHost struct {
	paths    core.Paths
	cfgMgr   *config.Manager
	storeMgr *storage.Manager
	bus      *purekit.Bus
	log      *core.Logger
	hostCfg  config.HostConfig
	clip     clipboard.Service
	closed   int
}

func newTestHost(t *testing.T) *mockHost {
	t.Helper()
	home := t.TempDir()
	paths := core.Paths{
		Home:     home,
		DB:       filepath.Join(home, "pureutils.db"),
		Settings: filepath.Join(home, "settings.json"),
		Images:   filepath.Join(home, "images"),
		Logs:     filepath.Join(home, "logs"),
	}
	cfgMgr, err := config.Open(paths.Settings)
	if err != nil {
		t.Fatal(err)
	}
	storeMgr, err := storage.NewManager(home)
	if err != nil {
		t.Fatal(err)
	}
	return &mockHost{
		paths:    paths,
		cfgMgr:   cfgMgr,
		storeMgr: storeMgr,
		bus:      purekit.NewBus(),
		hostCfg:  config.DefaultHostConfig(),
	}
}

func (h *mockHost) Config(id string) config.Section    { return h.cfgMgr.Section(id) }
func (h *mockHost) HostConfig() config.HostConfig      { return h.hostCfg.Clone() }
func (h *mockHost) SaveHostConfig(c config.HostConfig) error { h.hostCfg = c.Clone(); return nil }
func (h *mockHost) Storage(id string) storage.PluginStorage { return h.storeMgr.Plugin(id) }
func (h *mockHost) Clipboard() clipboard.Service       { return h.clip }
func (h *mockHost) Bus() *purekit.Bus                  { return h.bus }
func (h *mockHost) Log() *core.Logger                  { return h.log }
func (h *mockHost) Notify(string, string)              {}
func (h *mockHost) Headless() bool                     { return true }
func (h *mockHost) Paths() core.Paths                  { return h.paths }
func (h *mockHost) ModuleEnabled(id core.ModuleID) bool { return true }
func (h *mockHost) ReloadHotkeys()                     {}
func (h *mockHost) RebuildTray()                       {}
func (h *mockHost) OpenSettings(string)                {}
func (h *mockHost) ExecuteCommand(core.Command, ...string) {}
func (h *mockHost) HotkeyError(core.Command) string    { return "" }
func (h *mockHost) SetGlobalHookSuppressed(string, bool) {}
func (h *mockHost) IsGlobalHookSuppressed() bool       { return false }
func (h *mockHost) NotifyWindowClosed()                { h.closed++ }

func newTestPlugin(t *testing.T) (*Plugin, *mockHost) {
	t.Helper()
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = p.Stop() })
	return p, h
}

func seedTestArchive(t *testing.T, format archive.Format, pw string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "docs")
	_ = os.MkdirAll(filepath.Join(src, "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "notes.txt"), []byte("hello bandizip clone"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "nested", "设计.md"), []byte("# PureZip"), 0o644)

	arc := filepath.Join(dir, "sample"+format.Extension())
	if err := archive.Create(context.Background(), arc, []string{src}, archive.CreateOptions{
		Format:   format,
		Password: pw,
	}); err != nil {
		t.Fatal(err)
	}
	return arc
}

func TestZipViewStartBrowseAndModals(t *testing.T) {
	p, _ := newTestPlugin(t)
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	tt := ui.NewTester(v.view, 960, 620)
	for _, dark := range []bool{true, false} {
		tt.SetDark(dark)
		tt.Frame()
		if !tt.HasText("打开压缩文件") || !tt.HasText("最近打开") {
			t.Fatalf("start page missing expected UI (dark=%v): %v", dark, tt.Texts())
		}
	}

	arcPath := seedTestArchive(t, archive.FormatZip, "")
	v.load(arcPath, "")
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("docs") || !tt.HasText("ZIP") {
		t.Fatalf("loaded archive root missing docs/ZIP: %v", tt.Texts())
	}

	v.navigate("docs")
	tt.Frame()
	if !tt.HasText("notes.txt") || !tt.HasText("nested") {
		t.Fatalf("navigated into docs, missing children: %v", tt.Texts())
	}

	v.query = "设计"
	tt.Frame()
	if !tt.HasText("设计.md") || tt.HasText("notes.txt") {
		t.Fatalf("search filter mismatch: %v", tt.Texts())
	}
	v.query = ""

	if err := tt.Click("信息"); err != nil {
		t.Fatalf("click info: %v", err)
	}
	tt.Frame()
	if !tt.HasText("文件大小") || !tt.HasText("压缩后") {
		t.Fatalf("info modal missing stats: %v", tt.Texts())
	}
	_ = tt.Click("关闭")
	tt.Frame()

	v.startRename(archive.Entry{Path: "docs/notes.txt", Name: "notes.txt"})
	tt.Frame()
	v.renameInput = "notes2.txt"
	if !v.commitRename() {
		t.Fatalf("commitRename failed: %s", v.renameErr)
	}
	tt.Frame()
	if !tt.HasText("notes2.txt") {
		t.Fatalf("renamed file not reflected in reloaded archive: %v", tt.Texts())
	}
}

func TestZipViewEncryptedArchivePrompt(t *testing.T) {
	p, _ := newTestPlugin(t)
	srcDir := filepath.Join(t.TempDir(), "src")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "secret.txt"), []byte("top secret"), 0o644)
	enc7z := filepath.Join(t.TempDir(), "locked.7z")
	if err := archive.Create(context.Background(), enc7z, []string{srcDir}, archive.CreateOptions{
		Format:         archive.Format7z,
		Password:       "secret7z",
		EncryptHeaders: true,
	}); err != nil {
		t.Fatal(err)
	}

	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })
	tt := ui.NewTester(v.view, 900, 600)
	v.load(enc7z, "")
	tt.Frame()
	if !v.pwPrompt || !tt.HasText("需要密码") {
		t.Fatalf("expected password prompt for header-encrypted 7z: pwPrompt=%v texts=%v", v.pwPrompt, tt.Texts())
	}
	v.pwInput = "wrong"
	_ = tt.Click("确定")
	tt.Frame()
	if !v.pwPrompt || !tt.HasText("密码错误，请重新输入。") {
		t.Fatalf("expected wrong-password prompt: pwPrompt=%v texts=%v", v.pwPrompt, tt.Texts())
	}
	v.pwInput = "secret7z"
	_ = tt.Click("确定")
	tt.Frame()
	if v.pwPrompt || v.arc == nil || !tt.HasText("src") {
		t.Fatalf("password modal unlock failed: prompt=%v arc=%v texts=%v", v.pwPrompt, v.arc != nil, tt.Texts())
	}
}

func TestCompressAndExtractDialogsHeadless(t *testing.T) {
	p, _ := newTestPlugin(t)
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "payload.txt")
	_ = os.WriteFile(srcFile, []byte("compress and extract end to end"), 0o644)

	destZip := filepath.Join(t.TempDir(), "bundle.zip")
	d := newCompressDialog(p, []string{srcFile}, destZip)
	ct := ui.NewTester(d.view, 600, 640)
	ct.Frame()
	d.password = "abc"
	d.password2 = "xyz"
	if _, msg := d.validate(); msg == "" {
		t.Fatal("expected password mismatch error")
	}
	d.password2 = "abc"
	if !d.start() {
		t.Fatalf("compress start failed: %s", d.errText)
	}
	if _, err := os.Stat(destZip); err != nil {
		t.Fatalf("created zip missing: %v", err)
	}

	outDir := filepath.Join(t.TempDir(), "unpacked")
	ed := newExtractDialog(p, []string{destZip}, nil, "", "abc")
	ed.dest = outDir
	et := ui.NewTester(ed.view, 560, 470)
	et.Frame()
	if !ed.start() {
		t.Fatalf("extract start failed: %s", ed.errText)
	}
	got, err := os.ReadFile(filepath.Join(outDir, "payload.txt"))
	if err != nil || string(got) != "compress and extract end to end" {
		t.Fatalf("extracted payload mismatch: %q err=%v", got, err)
	}
}

func TestZipJobViewsAndSettingsTabPersistence(t *testing.T) {
	p, h := newTestPlugin(t)
	j := newZipJob(p, "压缩", "demo.7z")
	j.prog = archive.Progress{Current: "docs/a.txt", DoneBytes: 512, TotalBytes: 1024, DoneFiles: 1, TotalFiles: 2}
	jt := ui.NewTester(j.view, 480, 268)
	jt.Frame()
	if !jt.HasText("正在压缩…") || !jt.HasText("50%") {
		t.Fatalf("running job view missing progress: %v", jt.Texts())
	}
	j.TogglePause()
	jt.Frame()
	if !jt.HasText("已暂停压缩…") {
		t.Fatalf("paused job view missing indicator: %v", jt.Texts())
	}
	j.TogglePause()
	j.finish("已创建 demo.7z（1.00 KB）", nil)
	j.target = filepath.Join(t.TempDir(), "demo.7z")
	jt.Frame()
	if !jt.HasText("压缩完成") || !jt.HasText("已创建 demo.7z（1.00 KB）") {
		t.Fatalf("done job view missing summary: %v", jt.Texts())
	}

	tab := p.SettingsTab()
	if tab == nil || tab.ID != PluginID {
		t.Fatalf("unexpected SettingsTab: %+v", tab)
	}
	view := tab.NewView(h).(*settingsTabView)
	st := ui.NewTester(func(c *ui.Context) {
		pal := pureui.ApplyTheme(c)
		ui.Column(c).Fill().Background(pal.Bg).Padding(16).Gap(12).Children(func() {
			view.Render(c, pal)
		})
	}, 720, 900)
	st.Frame()
	if !st.HasText("默认压缩设置") || !st.HasText("资源管理器集成与文件关联") {
		t.Fatalf("PureZip settings tab missing cards: %v", st.Texts())
	}
	view.zipFormat = "7Z"
	_ = st.Click("最高")
	st.Frame()
	if !view.Dirty() {
		t.Fatal("expected Dirty=true after modifying zipFormat and level")
	}
	if err := view.Save(); err != nil {
		t.Fatalf("view.Save: %v", err)
	}
	if view.Dirty() {
		t.Fatal("expected Dirty=false after Save")
	}
	saved := config.LoadPureZip(h.Config(PluginID))
	if !strings.EqualFold(saved.DefaultFormat, "7z") || saved.Level != 9 {
		t.Fatalf("PureZip settings not persisted: %+v", saved)
	}
}

func TestZipBrowseDoubleClickParentRowAndHistory(t *testing.T) {
	p, _ := newTestPlugin(t)
	arcPath := seedTestArchive(t, archive.FormatZip, "")
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	tt := ui.NewTester(v.view, 960, 620)
	v.load(arcPath, "")
	tt.Frame()

	if tt.HasText("上级文件夹") {
		t.Fatalf("archive root should not render '..' parent row: %v", tt.Texts())
	}

	rType, ok := tt.Find("文件夹")
	if !ok {
		t.Fatalf("missing folder type cell in table: %v", tt.Texts())
	}
	tt.ClickAt(rType.X+rType.W/2, rType.Y+rType.H/2)
	tt.ClickAt(rType.X+rType.W/2, rType.Y+rType.H/2)
	tt.Frame()
	if v.cwd != "docs" {
		t.Fatalf("double-clicking type cell cwd = %q, want %q", v.cwd, "docs")
	}
	if !tt.HasText("..") || !tt.HasText("上级文件夹") || !tt.HasText("nested") || !tt.HasText("notes.txt") {
		t.Fatalf("docs view missing '..' or children: %v", tt.Texts())
	}

	rNestedType, ok := tt.Find("文件夹")
	if !ok {
		t.Fatalf("missing nested folder row in docs: %v", tt.Texts())
	}
	col0Y := rNestedType.Y + rNestedType.H/2
	tt.ClickAt(290, col0Y)
	tt.ClickAt(290, col0Y)
	tt.Frame()
	if v.cwd != "docs/nested" {
		t.Fatalf("double-clicking col 0 on 'nested' cwd = %q, want %q", v.cwd, "docs/nested")
	}
	if !tt.HasText("设计.md") {
		t.Fatalf("docs/nested view missing 设计.md: %v", tt.Texts())
	}

	if err := tt.Click("后退"); err != nil {
		t.Fatalf("click back: %v", err)
	}
	tt.Frame()
	if v.cwd != "docs" {
		t.Fatalf("after back cwd = %q, want docs", v.cwd)
	}
	if err := tt.Click("前进"); err != nil {
		t.Fatalf("click forward: %v", err)
	}
	tt.Frame()
	if v.cwd != "docs/nested" {
		t.Fatalf("after forward cwd = %q, want docs/nested", v.cwd)
	}

	rParent, ok := tt.Find("..")
	if !ok {
		t.Fatalf("missing '..' parent row: %v", tt.Texts())
	}
	tt.ClickAt(rParent.X+rParent.W/2, rParent.Y+rParent.H/2)
	tt.ClickAt(rParent.X+rParent.W/2, rParent.Y+rParent.H/2)
	tt.Frame()
	if v.cwd != "docs" {
		t.Fatalf("after double-clicking '..' from docs/nested cwd = %q, want docs", v.cwd)
	}

	tt.Advance(time.Second)
	rParent, ok = tt.Find("..")
	if !ok {
		t.Fatalf("missing '..' parent row in docs: %v", tt.Texts())
	}
	tt.ClickAt(rParent.X+rParent.W/2, rParent.Y+rParent.H/2)
	tt.ClickAt(rParent.X+rParent.W/2, rParent.Y+rParent.H/2)
	tt.Frame()
	if v.cwd != "" || tt.HasText("上级文件夹") {
		t.Fatalf("expected root cwd without '..' row, got cwd=%q texts=%v", v.cwd, tt.Texts())
	}
}

func TestZipDragOutRootAndSubfolder(t *testing.T) {
	p, _ := newTestPlugin(t)
	arcPath := seedTestArchive(t, archive.FormatZip, "")
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })
	v.load(arcPath, "")

	rootPaths, err := v.extractDirTemp("")
	if err != nil {
		t.Fatalf("extractDirTemp root: %v", err)
	}
	if len(rootPaths) != 1 || filepath.Base(rootPaths[0]) != "sample" {
		t.Fatalf("root drag paths = %v, want folder named sample", rootPaths)
	}
	if data, err := os.ReadFile(filepath.Join(rootPaths[0], "docs", "notes.txt")); err != nil || string(data) != "hello bandizip clone" {
		t.Fatalf("root drag notes.txt = %q err=%v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(rootPaths[0], "docs", "nested", "设计.md")); err != nil || string(data) != "# PureZip" {
		t.Fatalf("root drag nested/设计.md = %q err=%v", data, err)
	}

	subPaths, err := v.extractDirTemp("docs/nested")
	if err != nil {
		t.Fatalf("extractDirTemp subfolder: %v", err)
	}
	if len(subPaths) != 1 || filepath.Base(subPaths[0]) != "nested" {
		t.Fatalf("subfolder drag paths = %v, want folder named nested", subPaths)
	}
	if data, err := os.ReadFile(filepath.Join(subPaths[0], "设计.md")); err != nil || string(data) != "# PureZip" {
		t.Fatalf("subfolder drag 设计.md = %q err=%v", data, err)
	}

	mixedPaths, err := v.extractTemp([]archive.Entry{
		{Path: "docs/notes.txt", Name: "notes.txt"},
		{Path: "docs/nested/设计.md", Name: "设计.md"},
	})
	if err != nil {
		t.Fatalf("extractTemp mixed parents: %v", err)
	}
	if len(mixedPaths) != 2 {
		t.Fatalf("mixedPaths len = %d, want 2 (%v)", len(mixedPaths), mixedPaths)
	}
	if data, err := os.ReadFile(mixedPaths[0]); err != nil || string(data) != "hello bandizip clone" {
		t.Fatalf("mixed[0] = %q err=%v", data, err)
	}
	if data, err := os.ReadFile(mixedPaths[1]); err != nil || string(data) != "# PureZip" {
		t.Fatalf("mixed[1] = %q err=%v", data, err)
	}
}

func TestZipImagePreviewUsesCapabilityBus(t *testing.T) {
	p, h := newTestPlugin(t)
	var busPath string
	if err := h.bus.Register(purekit.CapImagePreview, func(_ context.Context, raw any) (any, error) {
		req := raw.(purekit.ImagePreviewRequest)
		if req.Action == "open_path" {
			busPath = req.Path
		}
		return purekit.ImagePreviewResponse{}, nil
	}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	imgSrc := filepath.Join(dir, "photo.png")
	_ = os.WriteFile(imgSrc, []byte("fake-png-payload"), 0o644)
	arcPath := filepath.Join(dir, "pics.zip")
	if err := archive.Create(context.Background(), arcPath, []string{imgSrc}, archive.CreateOptions{Format: archive.FormatZip}); err != nil {
		t.Fatal(err)
	}

	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })
	v.load(arcPath, "")
	if len(v.entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(v.entries))
	}
	v.openEntry(v.entries[0])
	if busPath == "" || !strings.HasSuffix(strings.ToLower(busPath), "photo.png") {
		t.Fatalf("expected CapImagePreview called with photo.png path, got %q (status=%q)", busPath, v.status)
	}
	if _, err := os.Stat(busPath); err != nil {
		t.Fatalf("expected extracted file at %q: %v", busPath, err)
	}
}

func TestZipMatchersForArchiveAndRegularFiles(t *testing.T) {
	p, _ := newTestPlugin(t)
	ms := p.Matchers()
	if len(ms) == 0 {
		t.Fatal("expected zip matcher")
	}

	arcPath := seedTestArchive(t, archive.FormatZip, "")
	res := ms[0].Match(purekit.MatchContext{
		SelectedFiles: []string{arcPath},
	})
	if len(res) < 3 {
		t.Fatalf("expected open + smart extract + compress matches for archive, got %+v", res)
	}

	txtPath := filepath.Join(t.TempDir(), "readme.txt")
	_ = os.WriteFile(txtPath, []byte("hello"), 0o644)
	res2 := ms[0].Match(purekit.MatchContext{
		SelectedFiles: []string{txtPath},
	})
	if len(res2) != 1 || res2[0].FeatureID != "purezip.compress" {
		t.Fatalf("expected only compress match for regular file, got %+v", res2)
	}
}

func TestPureZipVibrantAndTitleBarRender(t *testing.T) {
	p, _ := newTestPlugin(t)
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	tt := ui.NewTester(v.view, 960, 620)
	tt.SetVibrancy(true)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Right: 138})
	for _, dark := range []bool{true, false} {
		tt.SetDark(dark)
		tt.Frame()
		if !tt.HasText("PureZip") || !tt.HasText("最近打开") {
			t.Fatalf("vibrant start dark=%v missing expected texts: %v", dark, tt.Texts())
		}
		if r, ok := tt.Find("PureZip"); !ok || r.X+r.W > 960-138 {
			t.Fatalf("vibrant start dark=%v titlebar overlapped caption buttons: ok=%v rect=%+v", dark, ok, r)
		}
	}

	arcPath := seedTestArchive(t, archive.FormatZip, "")
	v.load(arcPath, "")
	for _, dark := range []bool{true, false} {
		tt.SetDark(dark)
		tt.Frame()
		wantTitle := filepath.Base(arcPath) + " — PureZip"
		if !tt.HasText(wantTitle) || !tt.HasText("docs") {
			t.Fatalf("vibrant archive dark=%v missing title/entry: %v", dark, tt.Texts())
		}
		if r, ok := tt.Find(wantTitle); !ok || r.X+r.W > 960-138 {
			t.Fatalf("vibrant archive dark=%v titlebar overlapped caption buttons: ok=%v rect=%+v", dark, ok, r)
		}
	}
}

func TestZipLargeDragPlanNoSizeCap(t *testing.T) {
	p, _ := newTestPlugin(t)
	arcPath := seedTestArchive(t, archive.Format7z, "")
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })
	v.load(arcPath, "")

	// Simulate a 3.5 GiB archive/folder layout and verify drag plans have no 1 GiB cap.
	bigEntries := []archive.Entry{
		{Path: "bigdir", Name: "bigdir", IsDir: true},
		{Path: "bigdir/huge.bin", Name: "huge.bin", Size: 2 << 30},
		{Path: "bigdir/extra.pak", Name: "extra.pak", Size: 3 << 29},
	}
	res := buildZipIndex(bigEntries)
	v.entries = res.entries
	v.index = res.index
	v.kids = res.kids
	v.sortedSubdirs = res.sortedSubdirs
	v.subdirPaths = res.subdirPaths
	v.dirSize = res.dirSize
	v.lowerNames = res.lowerNames
	v.info.Files = 2
	v.info.Dirs = 1
	v.info.TotalSize = (2 << 30) + (3 << 29)
	v.rowsKey = ""
	v.computeRows()

	dirPlan, ok := v.buildDirDragPlan("")
	if !ok {
		t.Fatal("buildDirDragPlan('') rejected large >3 GiB archive")
	}
	if dirPlan.totalSize != v.info.TotalSize || !dirPlan.isDirRoot || len(dirPlan.groups) != 1 {
		t.Fatalf("unexpected root drag plan: %+v", dirPlan)
	}

	subPlan, ok := v.buildDirDragPlan("bigdir")
	if !ok || subPlan.totalSize != v.info.TotalSize {
		t.Fatalf("buildDirDragPlan('bigdir') failed or size mismatch: ok=%v plan=%+v", ok, subPlan)
	}

	rowPlan, ok := v.buildRowDragPlan(0)
	if !ok || rowPlan.totalSize != v.info.TotalSize {
		t.Fatalf("buildRowDragPlan(0) failed or size mismatch: ok=%v plan=%+v", ok, rowPlan)
	}

	// DragData in headless mode still prompts instead of silent failure when encrypted without pw.
	v.info.Encrypted = true
	v.password = ""
	_ = v.dragDirData("")
	if !v.pwPrompt {
		t.Fatal("expected password prompt when dragging encrypted archive with empty password")
	}
}

func TestZipNaturalLessAnd25kSortPerformance(t *testing.T) {
	items := []string{"file10.txt", "file2.txt", "File01.txt", "a", "a1", "设计2.md", "设计10.md", "003b", "03a"}
	sorted := append([]string(nil), items...)
	sort.Slice(sorted, func(i, j int) bool { return zipNaturalLess(sorted[i], sorted[j]) })
	wantPrefix := []string{"03a", "003b", "a", "a1"}
	for i, w := range wantPrefix {
		if sorted[i] != w {
			t.Fatalf("natural sort[%d] = %q, want %q (all=%v)", i, sorted[i], w, sorted)
		}
	}
	for i := range items {
		for j := range items {
			if zipNaturalLess(items[i], items[j]) && zipNaturalLess(items[j], items[i]) {
				t.Fatalf("antisymmetry violated for %q vs %q", items[i], items[j])
			}
		}
	}

	entries := make([]archive.Entry, 0, 25500)
	for d := 0; d < 500; d++ {
		dir := fmt.Sprintf("dir_%03d", 500-d)
		entries = append(entries, archive.Entry{Path: dir, Name: dir, IsDir: true})
		for f := 0; f < 50; f++ {
			name := fmt.Sprintf("item_%02d.dat", 50-f)
			entries = append(entries, archive.Entry{Path: dir + "/" + name, Name: name, Size: int64(f * 1024)})
		}
	}

	p, _ := newTestPlugin(t)
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	start := time.Now()
	idx := buildZipIndex(entries)
	v.entries = idx.entries
	v.index = idx.index
	v.kids = idx.kids
	v.sortedSubdirs = idx.sortedSubdirs
	v.subdirPaths = idx.subdirPaths
	v.dirSize = idx.dirSize
	v.lowerNames = idx.lowerNames
	v.query = "item_25"
	v.computeRows()
	elapsed := time.Since(start)

	if len(v.rows) != 500 {
		t.Fatalf("search matches = %d, want 500", len(v.rows))
	}
	if len(v.subdirs("")) != 500 {
		t.Fatalf("subdirs('') = %d, want 500", len(v.subdirs("")))
	}
	if elapsed > 2*time.Second {
		t.Fatalf("25k index+search+sort took too long: %v", elapsed)
	}
}

func TestZipJobMicaAndBilingualLayout(t *testing.T) {
	prevLang := i18n.Current()
	t.Cleanup(func() { i18n.Set(prevLang) })

	p, _ := newTestPlugin(t)
	for _, lang := range []i18n.Lang{i18n.LangZH, i18n.LangEN} {
		i18n.Set(lang)
		j := newZipJob(p, "extract", "app-64.7z")
		j.report(archive.Progress{
			Current:    "resources/app.asar",
			DoneBytes:  150 << 20,
			TotalBytes: 300 << 20,
			DoneFiles:  120,
			TotalFiles: 250,
		})

		tt := ui.NewTester(j.view, 480, 292)
		tt.SetTitleBar(ui.TitleBar{Height: 36, Right: 138})
		for _, vibrant := range []bool{true, false} {
			tt.SetVibrancy(vibrant)
			for _, dark := range []bool{true, false} {
				tt.SetDark(dark)
				tt.Advance(500 * time.Millisecond)
				tt.Frame()

				texts := tt.Texts()
				if len(texts) == 0 {
					t.Fatalf("empty zipJob texts lang=%v vibrant=%v dark=%v", lang, vibrant, dark)
				}
				if lang == i18n.LangEN {
					for _, txt := range texts {
						for _, r := range txt {
							if unicode.Is(unicode.Han, r) {
								t.Fatalf("unexpected Han char in EN zipJob UI (%q): vibrant=%v dark=%v", txt, vibrant, dark)
							}
						}
					}
					if !tt.HasText("50%") || !tt.HasText("Cancel") {
						t.Fatalf("EN zipJob missing expected controls: %v", texts)
					}
				} else if !tt.HasText("50%") || !tt.HasText("取消") {
					t.Fatalf("ZH zipJob missing expected controls: %v", texts)
				}
			}
		}
	}
}

func TestZipOutlineTreeNavigationAndLargeFolderClickSpeed(t *testing.T) {
	p, _ := newTestPlugin(t)
	arcPath := seedTestArchive(t, archive.FormatZip, "")
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	// 1. Verify tree clicks in virtualized ui.Outline navigate folders cleanly.
	tt := ui.NewTester(v.view, 960, 620)
	v.load(arcPath, "")
	tt.Frame()
	if err := tt.Click("docs"); err != nil {
		t.Fatalf("click 'docs' in outline tree: %v", err)
	}
	tt.Frame()
	if v.cwd != "docs" || !tt.HasText("notes.txt") {
		t.Fatalf("expected cwd='docs' and notes.txt after outline click, got cwd=%q texts=%v", v.cwd, tt.Texts())
	}

	// Clicking outline item while search is active clears search and navigates to that folder.
	v.query = "notes"
	tt.Frame()
	if err := tt.Click(filepath.Base(arcPath)); err != nil {
		t.Fatalf("click archive root in outline while searching: %v", err)
	}
	tt.Frame()
	if v.cwd != "" || v.query != "" {
		t.Fatalf("expected root cwd and cleared query after clicking root, got cwd=%q query=%q", v.cwd, v.query)
	}

	// 2. Benchmark 20k-entry / 1,200-folder tree + 5,000-file folder switching speed.
	entries := make([]archive.Entry, 0, 20000)
	entries = append(entries, archive.Entry{Path: "bigroot", Name: "bigroot", IsDir: true})
	for d := 0; d < 1000; d++ {
		dir := fmt.Sprintf("bigroot/sub_%04d", d)
		entries = append(entries, archive.Entry{Path: dir, Name: fmt.Sprintf("sub_%04d", d), IsDir: true})
		for f := 0; f < 10; f++ {
			name := fmt.Sprintf("f_%02d.bin", f)
			entries = append(entries, archive.Entry{Path: dir + "/" + name, Name: name, Size: 1024})
		}
	}
	entries = append(entries, archive.Entry{Path: "flat", Name: "flat", IsDir: true})
	for f := 0; f < 5000; f++ {
		name := fmt.Sprintf("asset_%04d.dat", f)
		entries = append(entries, archive.Entry{Path: "flat/" + name, Name: name, Size: 2048})
	}

	res := buildZipIndex(entries)
	v.entries = res.entries
	v.index = res.index
	v.kids = res.kids
	v.sortedSubdirs = res.sortedSubdirs
	v.subdirPaths = res.subdirPaths
	v.dirSize = res.dirSize
	v.lowerNames = res.lowerNames
	v.cwd = ""
	v.query = ""
	v.rowsKey = ""
	v.treeOutline = ui.OutlineState[string]{}
	v.treeOutline.Open.Add("")
	v.treeOutline.Open.Add("bigroot") // 1,000 expanded sibling folders in the outline tree
	v.treeRow = 0
	v.treeNeedSync = true

	bigTT := ui.NewTester(v.view, 1000, 660)
	bigTT.Frame()

	start := time.Now()
	targets := []string{"flat", "bigroot", "bigroot/sub_0000", "bigroot/sub_0500", "bigroot/sub_0999", ""}
	for round := 0; round < 3; round++ {
		for _, dir := range targets {
			v.navigate(dir)
			bigTT.Frame()
		}
	}
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("18 folder clicks across 1,000-expanded-node tree + 5,000-file folder took too long: %v", elapsed)
	}
	v.navigate("flat")
	bigTT.Frame()
	if len(v.rows) != 5000 {
		t.Fatalf("expected 5000 rows in 'flat', got %d", len(v.rows))
	}
	v.chosen.Add("flat/asset_0042.dat")
	cnt, total := v.selectedStats()
	if cnt != 1 || total != 2048 {
		t.Fatalf("selectedStats() = (%d, %d), want (1, 2048)", cnt, total)
	}
}

func TestCapArchiveOpenBusContract(t *testing.T) {
	h := newTestHost(t)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	if !h.Bus().Has(purekit.CapArchiveOpen) {
		t.Fatalf("expected %s registered on bus", purekit.CapArchiveOpen)
	}
	exts, err := purekit.CallArchiveSupportedExts(context.Background(), h.Bus())
	if err != nil || len(exts) == 0 {
		t.Fatalf("CallArchiveSupportedExts = (%v, %v)", exts, err)
	}
	if err := purekit.CallArchiveOpenPath(context.Background(), h.Bus(), `D:\demo\bundle.zip`); err != nil {
		t.Fatalf("CallArchiveOpenPath: %v", err)
	}
}

func seedMultiSelectArchive(t *testing.T) string {
	t.Helper()
	stage := t.TempDir()
	_ = os.MkdirAll(filepath.Join(stage, "alpha"), 0o755)
	_ = os.MkdirAll(filepath.Join(stage, "beta"), 0o755)
	_ = os.MkdirAll(filepath.Join(stage, "docs", "sub"), 0o755)

	files := map[string]string{
		"alpha/README.md":  "alpha readme payload",
		"alpha/a1.txt":     "a1 content",
		"beta/README.md":   "beta readme payload",
		"beta/b1.txt":      "b1 content",
		"docs/notes.txt":   "doc notes payload",
		"docs/notes2.txt":  "doc notes 2",
		"docs/notes3.txt":  "doc notes 3",
		"docs/sub/spec.md": "sub spec",
		"top1.txt":         "top one",
		"top2.txt":         "top two",
		"top3.txt":         "top three",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(stage, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	arc := filepath.Join(t.TempDir(), "multi.zip")
	entries, err := os.ReadDir(stage)
	if err != nil {
		t.Fatal(err)
	}
	srcs := make([]string, 0, len(entries))
	for _, ent := range entries {
		srcs = append(srcs, filepath.Join(stage, ent.Name()))
	}
	if err := archive.Create(context.Background(), arc, srcs, archive.CreateOptions{Format: archive.FormatZip}); err != nil {
		t.Fatal(err)
	}
	return arc
}

func assertChosenSet(t *testing.T, v *zipView, want ...string) {
	t.Helper()
	got := make([]string, 0, v.chosen.Len())
	for k := range v.chosen.All() {
		got = append(got, k)
	}
	sort.Strings(got)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if strings.Join(got, "|") != strings.Join(wantSorted, "|") {
		t.Fatalf("chosen = %v, want %v", got, wantSorted)
	}
}

func rowIndexForPath(v *zipView, path string) int {
	total := v.tableRowCount()
	for r := 0; r < total; r++ {
		if e, ok := v.entryAtRow(r); ok && e.Path == path {
			return r
		}
	}
	return -1
}

func tableCellCenter(t *testing.T, tt *ui.Tester, name string) (float32, float32) {
	t.Helper()
	r, ok := tt.Find("选择 " + name)
	if !ok {
		t.Fatalf("missing table row checkbox for %q in %v", name, tt.Texts())
	}
	return r.X + 60, r.Y + r.H/2
}

func TestZipMultiSelectCheckboxCtrlShiftAndKeyboard(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	t.Cleanup(func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	})
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)

	p, _ := newTestPlugin(t)
	arcPath := seedMultiSelectArchive(t)
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	tt := ui.NewTester(v.view, 1000, 660)
	v.load(arcPath, "")
	tt.Frame()

	// 1. Mouse checkbox multi-select at root without modifiers.
	if err := tt.Click("选择 top1.txt"); err != nil {
		t.Fatalf("click checkbox top1.txt: %v", err)
	}
	if err := tt.Click("选择 top3.txt"); err != nil {
		t.Fatalf("click checkbox top3.txt: %v", err)
	}
	tt.Frame()
	assertChosenSet(t, v, "top1.txt", "top3.txt")
	if !tt.HasText("已选 2 项") || !tt.HasText("全选") || !tt.HasText("解压选中") || !tt.HasText("取消选择") {
		t.Fatalf("selection bar missing expected controls: %v", tt.Texts())
	}

	// Toggle one checkbox back off.
	if err := tt.Click("选择 top1.txt"); err != nil {
		t.Fatalf("uncheck top1.txt: %v", err)
	}
	assertChosenSet(t, v, "top3.txt")

	// Clear selection via selection bar button.
	if err := tt.Click("取消选择"); err != nil {
		t.Fatalf("click clear button: %v", err)
	}
	assertChosenSet(t, v)

	// 2. Double-click 'docs' table row from unselected state (verifying no row jump) and enter docs.
	dx, dy := tableCellCenter(t, tt, "docs")
	tt.ClickAt(dx, dy)
	tt.ClickAt(dx, dy)
	tt.Frame()
	if v.cwd != "docs" {
		t.Fatalf("double-clicking docs from unselected state cwd = %q, want docs", v.cwd)
	}

	if err := tt.Click("选择 sub"); err != nil {
		t.Fatalf("click checkbox sub: %v", err)
	}
	if err := tt.ClickWith(ui.Shift, "选择 notes2.txt"); err != nil {
		t.Fatalf("shift-click checkbox notes2.txt: %v", err)
	}
	assertChosenSet(t, v, "docs/sub", "docs/notes.txt", "docs/notes2.txt")

	// Ctrl+A selects all visible entries in docs and excludes parent '..' row.
	tt.Key(ui.Cmd, ui.KeyA)
	assertChosenSet(t, v, "docs/sub", "docs/notes.txt", "docs/notes2.txt", "docs/notes3.txt")
	if v.chosen.Has(zipParentRowKey) {
		t.Fatal("Ctrl+A unexpectedly selected zipParentRowKey")
	}
	if !tt.HasText("取消全选") {
		t.Fatalf("expected '取消全选' when all entries selected: %v", tt.Texts())
	}

	// Click '取消全选' clears selection, then click one checkbox and '全选'.
	if err := tt.Click("取消全选"); err != nil {
		t.Fatalf("click deselect all: %v", err)
	}
	assertChosenSet(t, v)
	if err := tt.Click("选择 notes.txt"); err != nil {
		t.Fatalf("click checkbox notes.txt: %v", err)
	}
	if err := tt.Click("全选"); err != nil {
		t.Fatalf("click select all: %v", err)
	}
	assertChosenSet(t, v, "docs/sub", "docs/notes.txt", "docs/notes2.txt", "docs/notes3.txt")

	// Escape clears selection when focus is not in search box.
	tt.Key(0, ui.KeyEscape)
	assertChosenSet(t, v)

	// 3. Return to root and test Ctrl+Click, Shift+Click, Ctrl+Shift+Click, and Shift+Arrow sync.
	v.navigate("")
	tt.Frame()

	xTop1, yTop1 := tableCellCenter(t, tt, "top1.txt")
	xTop3, yTop3 := tableCellCenter(t, tt, "top3.txt")
	xAlpha, yAlpha := tableCellCenter(t, tt, "alpha")
	xBeta, yBeta := tableCellCenter(t, tt, "beta")

	tt.ClickAt(xTop1, yTop1)
	tt.ClickAtWith(ui.Cmd, xBeta, yBeta)
	assertChosenSet(t, v, "beta", "top1.txt")

	// Shift+Click extends from anchor (alpha) to beta, replacing others.
	tt.ClickAt(xAlpha, yAlpha)
	tt.ClickAtWith(ui.Shift, xBeta, yBeta)
	assertChosenSet(t, v, "alpha", "beta")

	// Ctrl+Click top1.txt sets new anchor while keeping {alpha, beta}, then Ctrl+Shift+Click top3.txt adds range.
	tt.ClickAtWith(ui.Cmd, xTop1, yTop1)
	tt.ClickAtWith(ui.Cmd|ui.Shift, xTop3, yTop3)
	assertChosenSet(t, v, "alpha", "beta", "top1.txt", "top2.txt", "top3.txt")

	// Clicking a cell then pressing Shift+Down preserves clicked cell as range start.
	tt.ClickAt(xTop1, yTop1)
	tt.Key(ui.Shift, ui.KeyDown)
	assertChosenSet(t, v, "top1.txt", "top2.txt")
}

func TestZipMultiSelectDragOutExtraction(t *testing.T) {
	p, _ := newTestPlugin(t)
	arcPath := seedMultiSelectArchive(t)
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	tt := ui.NewTester(v.view, 1000, 660)
	v.load(arcPath, "")
	tt.Frame()

	// 1. Multi-select a folder + 2 files via checkboxes and drag out from one of the selected rows.
	if err := tt.Click("选择 docs"); err != nil {
		t.Fatalf("select docs: %v", err)
	}
	if err := tt.Click("选择 top1.txt"); err != nil {
		t.Fatalf("select top1.txt: %v", err)
	}
	if err := tt.Click("选择 top2.txt"); err != nil {
		t.Fatalf("select top2.txt: %v", err)
	}
	tt.Frame()

	rowTop2 := rowIndexForPath(v, "top2.txt")
	if rowTop2 < 0 {
		t.Fatal("top2.txt row not found")
	}
	data := v.dragData(rowTop2)
	files, err := data.Files()
	if err != nil {
		t.Fatalf("dragData Files(): %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("dragData returned %d files (%v), want 3", len(files), files)
	}
	if filepath.Base(files[0]) != "docs" || filepath.Base(files[1]) != "top1.txt" || filepath.Base(files[2]) != "top2.txt" {
		t.Fatalf("unexpected drag order/names: %v", files)
	}
	if got, err := os.ReadFile(filepath.Join(files[0], "sub", "spec.md")); err != nil || string(got) != "sub spec" {
		t.Fatalf("extracted docs/sub/spec.md mismatch: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(files[1]); err != nil || string(got) != "top one" {
		t.Fatalf("extracted top1.txt mismatch: %q err=%v", got, err)
	}
	if got, err := os.ReadFile(files[2]); err != nil || string(got) != "top two" {
		t.Fatalf("extracted top2.txt mismatch: %q err=%v", got, err)
	}
	// Multi-selection must remain intact after dragging a selected item.
	assertChosenSet(t, v, "docs", "top1.txt", "top2.txt")

	// 2. Real pointer drag gesture on a selected row preserves selection and triggers drag extraction.
	rTop1, ok := tt.Find("top1.txt")
	if !ok {
		t.Fatal("missing top1.txt in view")
	}
	beforeTemps := len(v.tempDirs)
	tt.Press(rTop1.X+rTop1.W/2, rTop1.Y+rTop1.H/2)
	tt.Move(rTop1.X+rTop1.W/2+24, rTop1.Y+rTop1.H/2)
	if len(v.tempDirs) != beforeTemps+1 {
		t.Fatalf("pointer drag did not trigger extractPlanToTemp: tempDirs=%d want %d", len(v.tempDirs), beforeTemps+1)
	}
	draggedDir := v.tempDirs[beforeTemps]
	if _, err := os.Stat(filepath.Join(draggedDir, "docs", "notes.txt")); err != nil {
		t.Fatalf("pointer drag missing docs/notes.txt in %s: %v", draggedDir, err)
	}
	if _, err := os.Stat(filepath.Join(draggedDir, "top1.txt")); err != nil {
		t.Fatalf("pointer drag missing top1.txt in %s: %v", draggedDir, err)
	}
	if _, err := os.Stat(filepath.Join(draggedDir, "top2.txt")); err != nil {
		t.Fatalf("pointer drag missing top2.txt in %s: %v", draggedDir, err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Release(rTop1.X+rTop1.W/2+24, rTop1.Y+rTop1.H/2)
	assertChosenSet(t, v, "docs", "top1.txt", "top2.txt")

	// 3. Dragging an unselected row drags only that row and switches selection to it.
	rowTop3 := rowIndexForPath(v, "top3.txt")
	singleData := v.dragData(rowTop3)
	singleFiles, err := singleData.Files()
	if err != nil || len(singleFiles) != 1 || filepath.Base(singleFiles[0]) != "top3.txt" {
		t.Fatalf("dragging unselected row returned (%v, %v), want [top3.txt]", singleFiles, err)
	}
	assertChosenSet(t, v, "top3.txt")

	// 4. Ancestor + descendant deduplication.
	planDedup, ok := v.buildEntriesDragPlan([]archive.Entry{
		v.entries[v.index["docs"]],
		v.entries[v.index["docs/notes.txt"]],
		v.entries[v.index["top1.txt"]],
	})
	if !ok {
		t.Fatal("buildEntriesDragPlan failed")
	}
	if len(planDedup.outRels) != 2 || planDedup.outRels[0] != "docs" || planDedup.outRels[1] != "top1.txt" {
		t.Fatalf("ancestor/descendant dedup outRels = %v, want [docs top1.txt]", planDedup.outRels)
	}
	dedupPaths, err := v.extractPlanToTemp(context.Background(), planDedup, nil, nil)
	if err != nil || len(dedupPaths) != 2 {
		t.Fatalf("extractPlanToTemp dedup = (%v, %v)", dedupPaths, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dedupPaths[0]), "notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected descendant docs/notes.txt NOT extracted flat at root, err=%v", err)
	}

	// 5. Cross-folder search multi-select with colliding basenames (alpha/README.md + beta/README.md).
	v.query = "README"
	v.clearSelection()
	v.computeRows()
	v.selectAllVisible()
	tt.Frame()
	searchFiles, err := v.dragData(0).Files()
	if err != nil || len(searchFiles) != 2 {
		t.Fatalf("search multi-drag files = (%v, %v), want 2", searchFiles, err)
	}
	gotA, errA := os.ReadFile(searchFiles[0])
	gotB, errB := os.ReadFile(searchFiles[1])
	if errA != nil || errB != nil {
		t.Fatalf("reading colliding drag files: errA=%v errB=%v", errA, errB)
	}
	contents := string(gotA) + "|" + string(gotB)
	if !strings.Contains(contents, "alpha readme payload") || !strings.Contains(contents, "beta readme payload") {
		t.Fatalf("colliding search files overwrote each other: %q", contents)
	}

	// Direct Explorer extract + Extract Dialog multi-group also preserve colliding paths.
	searchPlan, ok := v.buildRowDragPlan(0)
	if !ok {
		t.Fatal("buildRowDragPlan failed for search selection")
	}
	directDest := filepath.Join(t.TempDir(), "direct")
	v.startDragDirectExtract(searchPlan, directDest)
	if dA, err := os.ReadFile(filepath.Join(directDest, "alpha", "README.md")); err != nil || string(dA) != "alpha readme payload" {
		t.Fatalf("direct extract alpha/README.md = (%q, %v)", dA, err)
	}
	if dB, err := os.ReadFile(filepath.Join(directDest, "beta", "README.md")); err != nil || string(dB) != "beta readme payload" {
		t.Fatalf("direct extract beta/README.md = (%q, %v)", dB, err)
	}

	v.extractDialog(-1)
	if p.lastExtract == nil || p.lastExtract.selectedCount() != 2 {
		t.Fatalf("expected extract dialog with 2 selected colliding items, got %+v", p.lastExtract)
	}
	dlgDest := filepath.Join(t.TempDir(), "dlg")
	p.lastExtract.dest = dlgDest
	if !p.lastExtract.start() {
		t.Fatalf("extract dialog start failed: %s", p.lastExtract.errText)
	}
	if dA, err := os.ReadFile(filepath.Join(dlgDest, "alpha", "README.md")); err != nil || string(dA) != "alpha readme payload" {
		t.Fatalf("dialog extract alpha/README.md = (%q, %v)", dA, err)
	}
	if dB, err := os.ReadFile(filepath.Join(dlgDest, "beta", "README.md")); err != nil || string(dB) != "beta readme payload" {
		t.Fatalf("dialog extract beta/README.md = (%q, %v)", dB, err)
	}
}

func TestZipMultiSelectMicaAndBilingualLayout(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	t.Cleanup(func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	})

	p, _ := newTestPlugin(t)
	arcPath := seedMultiSelectArchive(t)
	v := newZipView(p)
	t.Cleanup(func() { v.closed = true; v.closeArchive() })

	v.load(arcPath, "")
	v.chosen.Add("docs")
	v.chosen.Add("top1.txt")
	v.chosen.Add("top2.txt")

	tt := ui.NewTester(v.view, 1000, 660)
	tt.SetTitleBar(ui.TitleBar{Height: 38, Right: 138})

	for _, lang := range []i18n.Lang{i18n.LangZH, i18n.LangEN} {
		i18n.Set(lang)
		if lang == i18n.LangEN {
			i18n.SetPreference(i18n.PrefEN)
		} else {
			i18n.SetPreference(i18n.PrefZH)
		}
		for _, sz := range [][2]int{{1000, 660}, {720, 460}} {
			tt.SetSize(sz[0], sz[1])
			for _, vibrant := range []bool{true, false} {
				tt.SetVibrancy(vibrant)
				for _, dark := range []bool{true, false} {
					tt.SetDark(dark)
					tt.Advance(500 * time.Millisecond)
					tt.Frame()

					forbidHan := lang == i18n.LangEN
					checkLayoutBounds(t, tt, float32(sz[0]), "", forbidHan)
					if lang == i18n.LangEN {
						if !tt.HasText("3 selected") || !tt.HasText("Extract Selected") {
							t.Fatalf("EN selection bar missing at %dx%d vibrant=%v dark=%v: %v", sz[0], sz[1], vibrant, dark, tt.Texts())
						}
					} else if !tt.HasText("已选 3 项") || !tt.HasText("解压选中") {
						t.Fatalf("ZH selection bar missing at %dx%d vibrant=%v dark=%v: %v", sz[0], sz[1], vibrant, dark, tt.Texts())
					}
				}
			}
		}
	}
}
