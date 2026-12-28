package purezip

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purezip/archive"
)

type zipTreePill struct{}

var zipRibbonTransition = ui.ElementTransition{
	Enter:    &ui.Motion{Y: 6},
	Exit:     &ui.Motion{Y: 6},
	Duration: 160 * time.Millisecond,
	Ease:     ui.EaseOut,
}

// zipView is a Bandizip-style archive manager window: toolbar, folder tree,
// sortable file table, breadcrumb path bar and status bar, plus a start page
// with recent archives when nothing is open.
type zipView struct {
	plugin *Plugin
	win *mygo.Window

	path          string
	password      string
	arc           *archive.Archive
	arcMu         sync.Mutex
	info          archive.Info
	entries       []archive.Entry
	index         map[string]int
	kids          map[string][]int
	sortedSubdirs map[string][]int
	subdirPaths   map[string][]string
	dirSize       map[string]int64
	lowerNames    []string

	cwd          string
	restoreCwd   string
	encoding     string
	query        string
	rows         []int
	rowsKey      string
	list         ui.ListState
	chosen       ui.Selection[string]
	current      int
	anchorRow    int
	sort         ui.SortOrder
	crumb        int
	treeOutline  ui.OutlineState[string]
	treeRow      int
	treeNeedSync bool
	backStack    []string
	fwdStack     []string
	split        float32

	searchHandle ui.Handle

	loading bool
	busy    bool
	errText string
	status  string

	pwPrompt    bool
	pwInput     string
	pwShow      bool
	pwErr       string
	pwRetry     func(pw string)
	renameOpen  bool
	renamePath  string
	renameInput string
	renameErr   string
	confirmDel  bool
	infoOpen    bool

	opsMu      sync.Mutex
	opsCtx     context.Context
	opsCancel  context.CancelFunc
	loadSeq    uint64
	tempMu     sync.Mutex
	tempDirs   []string
	dragActive atomic.Bool
	closed     bool
}

// zipDragNoPreviewOpts skips mygo's software-rasterized window snapshot on
// 4px click-jitter since Windows drag-out runs through native OLE DoDragDrop.
var zipDragNoPreviewOpts = transfer.DragOptions{
	Operations: transfer.Copy,
	Preview:    image.NewRGBA(image.Rect(0, 0, 1, 1)),
}

func newZipView(a *Plugin) *zipView {
	v := &zipView{
		plugin:    a,
		split:     230,
		sort:      ui.SortOrder{Column: "name"},
		anchorRow: -1,
		treeRow:   0,
	}
	v.resetOpsCtx()
	return v
}

func (v *zipView) resetOpsCtx() {
	v.opsMu.Lock()
	if v.opsCancel != nil {
		v.opsCancel()
	}
	v.opsCtx, v.opsCancel = context.WithCancel(context.Background())
	v.opsMu.Unlock()
}

func (v *zipView) currentOpsCtx() context.Context {
	v.opsMu.Lock()
	ctx := v.opsCtx
	if ctx == nil {
		ctx, v.opsCancel = context.WithCancel(context.Background())
		v.opsCtx = ctx
	}
	v.opsMu.Unlock()
	return ctx
}

func (v *zipView) cancelOps() {
	v.opsMu.Lock()
	if v.opsCancel != nil {
		v.opsCancel()
	}
	v.opsMu.Unlock()
}

func (v *zipView) addTempDir(dir string) {
	if dir == "" {
		return
	}
	v.tempMu.Lock()
	v.tempDirs = append(v.tempDirs, dir)
	v.tempMu.Unlock()
}

func zipViewContent(v *zipView) *ui.Content { return ui.View(v.view) }

// zipAsync runs work off the UI thread and delivers its result on it
// (synchronously when headless, for tests).
func zipAsync[T any](a *Plugin, work func() (T, error), done func(T, error)) {
	if a.headless() {
		r, err := work()
		done(r, err)
		return
	}
	go func() {
		r, err := work()
		mygo.RunOnMain(func() { done(r, err) })
	}()
}

func (v *zipView) invalidate() {
	if v.win != nil {
		v.win.Invalidate()
	}
}

type zipLoadResult struct {
	arc           *archive.Archive
	info          archive.Info
	entries       []archive.Entry
	index         map[string]int
	kids          map[string][]int
	sortedSubdirs map[string][]int
	subdirPaths   map[string][]string
	dirSize       map[string]int64
	lowerNames    []string
}

func buildZipIndex(entries []archive.Entry) *zipLoadResult {
	index := make(map[string]int, len(entries))
	kids := map[string][]int{}
	dirSize := map[string]int64{}
	lowerNames := make([]string, len(entries))
	for i, e := range entries {
		index[e.Path] = i
		lowerNames[i] = strings.ToLower(e.Name)
		parent := zipParent(e.Path)
		kids[parent] = append(kids[parent], i)
		if !e.IsDir {
			for p := parent; ; p = zipParent(p) {
				dirSize[p] += e.Size
				if p == "" {
					break
				}
			}
		}
	}
	sortedSubdirs := make(map[string][]int, len(kids))
	subdirPaths := make(map[string][]string, len(kids))
	for dir, children := range kids {
		if len(children) > 1 {
			sort.Slice(children, func(a, b int) bool {
				ea, eb := entries[children[a]], entries[children[b]]
				if ea.IsDir != eb.IsDir {
					return ea.IsDir
				}
				return zipNaturalLess(ea.Name, eb.Name)
			})
		}
		var subIdx []int
		var subPath []string
		for _, i := range children {
			if !entries[i].IsDir {
				break // sorted directories always precede files
			}
			subIdx = append(subIdx, i)
			subPath = append(subPath, entries[i].Path)
		}
		if len(subIdx) > 0 {
			sortedSubdirs[dir] = subIdx
			subdirPaths[dir] = subPath
		}
	}
	return &zipLoadResult{
		entries:       entries,
		index:         index,
		kids:          kids,
		sortedSubdirs: sortedSubdirs,
		subdirPaths:   subdirPaths,
		dirSize:       dirSize,
		lowerNames:    lowerNames,
	}
}

func (v *zipView) closeArchive() {
	v.cancelOps()
	v.arcMu.Lock()
	arc := v.arc
	v.arc = nil
	v.arcMu.Unlock()

	var dirs []string
	if v.closed {
		v.tempMu.Lock()
		dirs = v.tempDirs
		v.tempDirs = nil
		v.tempMu.Unlock()
	}
	if arc == nil && len(dirs) == 0 {
		return
	}
	cleanup := func() {
		if arc != nil {
			_ = arc.Close()
		}
		for _, d := range dirs {
			_ = os.RemoveAll(d)
		}
	}
	if v.plugin.headless() {
		cleanup()
		return
	}
	go cleanup()
}

// load opens path (asynchronously) and replaces the current archive.
func (v *zipView) load(path, pw string) {
	v.closeArchive()
	v.resetOpsCtx()
	v.loadSeq++
	seq := v.loadSeq
	if v.path != path {
		v.cwd, v.query = "", ""
		v.chosen.Clear()
		v.current, v.anchorRow = 0, -1
		v.backStack, v.fwdStack = nil, nil
		v.treeOutline = ui.OutlineState[string]{}
		v.treeRow = 0
		v.treeNeedSync = true
		v.encoding = v.plugin.Config().NameEncoding
	}
	if v.encoding == "" {
		v.encoding = v.plugin.Config().NameEncoding
	}
	v.path = path
	v.loading = true
	v.errText = ""
	v.entries = nil
	v.index = nil
	v.kids = nil
	v.sortedSubdirs = nil
	v.subdirPaths = nil
	v.dirSize = nil
	v.lowerNames = nil
	v.rowsKey = ""
	enc := v.encoding
	v.updateTitle()
	zipAsync(v.plugin, func() (*zipLoadResult, error) {
		arc, err := archive.Open(path, archive.OpenOptions{Password: pw, Encoding: enc})
		if err != nil {
			return nil, err
		}
		info := arc.Info()
		entries := arc.Entries()
		res := buildZipIndex(entries)
		res.arc = arc
		res.info = info
		return res, nil
	}, func(res *zipLoadResult, err error) {
		v.loaded(path, pw, seq, res, err)
	})
}

func (v *zipView) loaded(path, pw string, seq uint64, res *zipLoadResult, err error) {
	if v.closed || v.path != path || seq != v.loadSeq {
		if res != nil && res.arc != nil {
			if v.plugin.headless() {
				_ = res.arc.Close()
			} else {
				arc := res.arc
				go func() { _ = arc.Close() }()
			}
		}
		return
	}
	v.loading = false
	if errors.Is(err, archive.ErrPasswordRequired) || errors.Is(err, archive.ErrWrongPassword) {
		v.requestPassword(errors.Is(err, archive.ErrWrongPassword) || pw != "", func(next string) { v.load(path, next) })
		v.invalidate()
		return
	}
	if err != nil {
		v.errText = zipErrText(err)
		v.invalidate()
		return
	}
	v.arcMu.Lock()
	v.arc = res.arc
	v.arcMu.Unlock()
	v.password = pw
	v.info = res.info
	v.entries = res.entries
	v.index = res.index
	v.kids = res.kids
	v.sortedSubdirs = res.sortedSubdirs
	v.subdirPaths = res.subdirPaths
	v.dirSize = res.dirSize
	v.lowerNames = res.lowerNames
	if v.restoreCwd != "" {
		if _, ok := v.index[v.restoreCwd]; ok {
			v.cwd = v.restoreCwd
		}
		v.restoreCwd = ""
	}
	if _, ok := v.index[v.cwd]; !ok {
		v.cwd = ""
	}
	v.rowsKey = ""
	v.computeRows()
	if !v.validAnchorRow() {
		v.anchorRow = -1
	}
	v.treeOutline.Open.Add("")
	for p := zipParent(v.cwd); p != ""; p = zipParent(p) {
		v.treeOutline.Open.Add(p)
	}
	v.treeNeedSync = true
	v.rowsKey = ""
	v.plugin.rememberArchive(path)
	v.updateTitle()
	v.invalidate()
}

func (v *zipView) updateTitle() {
	if v.win == nil {
		return
	}
	if v.path == "" {
		v.win.SetTitle("PureZip")
	} else {
		v.win.SetTitle(filepath.Base(v.path) + " - PureZip")
	}
}

func (v *zipView) buildIndex() {
	res := buildZipIndex(v.entries)
	v.index = res.index
	v.kids = res.kids
	v.sortedSubdirs = res.sortedSubdirs
	v.subdirPaths = res.subdirPaths
	v.dirSize = res.dirSize
	v.lowerNames = res.lowerNames
}

func (v *zipView) editable() bool {
	return v.arc != nil && !v.busy && v.arc.Format().CanEdit()
}

func (v *zipView) validDir(dir string) bool {
	if dir == "" {
		return true
	}
	i, ok := v.index[dir]
	return ok && v.entries[i].IsDir
}

func (v *zipView) navigate(dir string) {
	v.navigateWithHistory(dir, true)
}

func (v *zipView) navigateWithHistory(dir string, recordHistory bool) {
	if !v.validDir(dir) {
		return
	}
	if recordHistory && dir != v.cwd {
		v.backStack = append(v.backStack, v.cwd)
		v.fwdStack = nil
	}
	v.cwd = dir
	v.query = ""
	v.chosen.Clear()
	v.current = 0
	v.anchorRow = -1
	v.rowsKey = ""
	v.list.ScrollTo(0, ui.Start)
	v.treeOutline.Open.Add("")
	for p := zipParent(dir); p != ""; p = zipParent(p) {
		v.treeOutline.Open.Add(p)
	}
	v.treeNeedSync = true
	v.invalidate()
}

func (v *zipView) canGoBack() bool {
	return len(v.backStack) > 0
}

func (v *zipView) canGoForward() bool {
	return len(v.fwdStack) > 0
}

func (v *zipView) goBack() {
	for len(v.backStack) > 0 {
		prev := v.backStack[len(v.backStack)-1]
		v.backStack = v.backStack[:len(v.backStack)-1]
		if !v.validDir(prev) || prev == v.cwd {
			continue
		}
		v.fwdStack = append(v.fwdStack, v.cwd)
		v.navigateWithHistory(prev, false)
		return
	}
}

func (v *zipView) goForward() {
	for len(v.fwdStack) > 0 {
		next := v.fwdStack[len(v.fwdStack)-1]
		v.fwdStack = v.fwdStack[:len(v.fwdStack)-1]
		if !v.validDir(next) || next == v.cwd {
			continue
		}
		v.backStack = append(v.backStack, v.cwd)
		v.navigateWithHistory(next, false)
		return
	}
}

func (v *zipView) goUp() {
	if v.cwd != "" {
		v.navigate(zipParent(v.cwd))
	}
}

const zipParentRowKey = "<parent>"

func (v *zipView) hasParentRow() bool {
	return v.cwd != "" && strings.TrimSpace(v.query) == ""
}

func (v *zipView) isParentRow(row int) bool {
	return v.hasParentRow() && row == 0
}

func (v *zipView) tableRowCount() int {
	if v.hasParentRow() {
		return len(v.rows) + 1
	}
	return len(v.rows)
}

func (v *zipView) entryAtRow(row int) (archive.Entry, bool) {
	idx := row
	if v.hasParentRow() {
		if row == 0 {
			return archive.Entry{}, false
		}
		idx = row - 1
	}
	if idx < 0 || idx >= len(v.rows) {
		return archive.Entry{}, false
	}
	return v.entries[v.rows[idx]], true
}

func (v *zipView) openRow(row int) {
	if v.isParentRow(row) {
		v.goUp()
		return
	}
	if e, ok := v.entryAtRow(row); ok {
		v.openEntry(e)
	}
}

func (v *zipView) validAnchorRow() bool {
	return v.anchorRow >= 0 && v.anchorRow < v.tableRowCount() && !v.isParentRow(v.anchorRow)
}

func (v *zipView) selectRange(from, to int, clearFirst bool) {
	total := v.tableRowCount()
	if total <= 0 {
		return
	}
	lo, hi := min(from, to), max(from, to)
	if lo < 0 {
		lo = 0
	}
	if hi >= total {
		hi = total - 1
	}
	if clearFirst {
		v.chosen.Clear()
	}
	for r := lo; r <= hi; r++ {
		if ent, ok := v.entryAtRow(r); ok {
			v.chosen.Add(ent.Path)
		}
	}
}

func (v *zipView) clickTableRow(row int, mods ui.Modifiers) {
	v.current = row
	if v.isParentRow(row) {
		v.chosen.Clear()
		v.anchorRow = -1
		return
	}
	e, ok := v.entryAtRow(row)
	if !ok {
		return
	}
	switch {
	case mods&ui.Shift != 0:
		anchor := v.anchorRow
		if !v.validAnchorRow() {
			anchor = row
			v.anchorRow = row
		}
		v.selectRange(anchor, row, mods&ui.Cmd == 0)
	case mods&ui.Cmd != 0:
		if v.chosen.Has(e.Path) {
			v.chosen.Remove(e.Path)
		} else {
			v.chosen.Add(e.Path)
		}
		v.anchorRow = row
	default:
		v.chosen.Clear()
		v.chosen.Add(e.Path)
		v.anchorRow = row
	}
}

func (v *zipView) toggleCheckboxRow(row int, mods ui.Modifiers) {
	if v.isParentRow(row) {
		return
	}
	e, ok := v.entryAtRow(row)
	if !ok {
		return
	}
	v.current = row
	if mods&ui.Shift != 0 && v.validAnchorRow() {
		v.selectRange(v.anchorRow, row, false)
		return
	}
	if v.chosen.Has(e.Path) {
		v.chosen.Remove(e.Path)
	} else {
		v.chosen.Add(e.Path)
	}
	v.anchorRow = row
}

func (v *zipView) selectAllVisible() {
	if len(v.rows) == 0 {
		return
	}
	for _, idx := range v.rows {
		v.chosen.Add(v.entries[idx].Path)
	}
	if !v.validAnchorRow() {
		first := 0
		if v.hasParentRow() {
			first = 1
		}
		v.anchorRow = first
	}
}

func (v *zipView) clearSelection() {
	v.chosen.Clear()
	v.anchorRow = -1
}

func (v *zipView) subdirs(dir string) []int {
	return v.sortedSubdirs[dir]
}

// computeRows rebuilds the visible listing when the folder, search or sort changes.
func (v *zipView) computeRows() {
	key := fmt.Sprintf("%s|%s|%s|%v|%d", v.cwd, v.query, v.sort.Column, v.sort.Descending, len(v.entries))
	if key == v.rowsKey {
		return
	}
	v.rowsKey = key
	q := strings.ToLower(strings.TrimSpace(v.query))
	col, desc := v.sort.Column, v.sort.Descending
	if q == "" && (col == "" || col == "name") && !desc {
		// kids[cwd] is already sorted in default folder-first natural-name order off-thread.
		v.rows = v.kids[v.cwd]
		if total := v.tableRowCount(); v.current >= total || v.current < 0 {
			v.current = 0
		}
		return
	}
	var rows []int
	if q == "" {
		rows = append(rows, v.kids[v.cwd]...)
	} else {
		prefix := v.cwd
		if prefix != "" {
			prefix += "/"
		}
		for i, e := range v.entries {
			if !strings.HasPrefix(e.Path, prefix) {
				continue
			}
			lower := ""
			if i < len(v.lowerNames) {
				lower = v.lowerNames[i]
			} else {
				lower = strings.ToLower(e.Name)
			}
			if strings.Contains(lower, q) {
				rows = append(rows, i)
			}
		}
	}
	ents := v.entries
	sort.SliceStable(rows, func(a, b int) bool {
		ea, eb := ents[rows[a]], ents[rows[b]]
		if ea.IsDir != eb.IsDir {
			return ea.IsDir
		}
		less := false
		switch col {
		case "size":
			sa, sb := v.entrySize(ea), v.entrySize(eb)
			if sa == sb {
				less = zipNaturalLess(ea.Name, eb.Name)
			} else {
				less = sa < sb
			}
		case "packed":
			less = ea.Packed < eb.Packed
		case "type":
			ta, tb := zipTypeLabel(ea.Name, ea.IsDir), zipTypeLabel(eb.Name, eb.IsDir)
			if ta == tb {
				less = zipNaturalLess(ea.Name, eb.Name)
			} else {
				less = ta < tb
			}
		case "modified":
			less = ea.Modified.Before(eb.Modified)
		default:
			less = zipNaturalLess(ea.Name, eb.Name)
		}
		if desc {
			return !less
		}
		return less
	})
	v.rows = rows
	if total := v.tableRowCount(); v.current >= total || v.current < 0 {
		v.current = 0
	}
}

func (v *zipView) entrySize(e archive.Entry) int64 {
	if e.IsDir {
		return v.dirSize[e.Path]
	}
	return e.Size
}

func (v *zipView) entryVisibleInCurrentView(e archive.Entry, idx int) bool {
	q := strings.ToLower(strings.TrimSpace(v.query))
	if q == "" {
		return zipParent(e.Path) == v.cwd
	}
	prefix := v.cwd
	if prefix != "" {
		prefix += "/"
	}
	if !strings.HasPrefix(e.Path, prefix) {
		return false
	}
	lower := ""
	if idx < len(v.lowerNames) {
		lower = v.lowerNames[idx]
	} else {
		lower = strings.ToLower(e.Name)
	}
	return strings.Contains(lower, q)
}

func (v *zipView) selectedStats() (count int, total int64) {
	if v.chosen.Len() == 0 {
		return 0, 0
	}
	for p := range v.chosen.All() {
		idx, ok := v.index[p]
		if !ok {
			continue
		}
		e := v.entries[idx]
		if !v.entryVisibleInCurrentView(e, idx) {
			continue
		}
		count++
		total += v.entrySize(e)
	}
	return count, total
}

func (v *zipView) selectedEntries() []archive.Entry {
	if v.chosen.Len() == 0 {
		return nil
	}
	var out []archive.Entry
	for _, idx := range v.rows {
		if e := v.entries[idx]; v.chosen.Has(e.Path) {
			out = append(out, e)
		}
	}
	return out
}

// targetEntries returns the selection, or the row a context menu was opened on.
func (v *zipView) targetEntries(row int) []archive.Entry {
	if v.isParentRow(row) {
		return nil
	}
	if e, ok := v.entryAtRow(row); ok {
		if !v.chosen.Has(e.Path) {
			return []archive.Entry{e}
		}
	}
	return v.selectedEntries()
}

func entryPaths(es []archive.Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Path
	}
	return out
}

func (v *zipView) requestPassword(wrong bool, retry func(pw string)) {
	v.pwPrompt = true
	v.pwInput = ""
	v.pwErr = ""
	if wrong {
		v.pwErr = i18n.S("密码错误，请重新输入。", "Wrong password, please try again.")
	}
	v.pwRetry = retry
}

func (v *zipView) tempBaseDir() (string, error) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(v.path)))
	base := filepath.Join(os.TempDir(), "pureutils-zip", fmt.Sprintf("%08x", h.Sum32()))
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	return base, nil
}

type zipDragPlan struct {
	archivePath string
	password    string
	encoding    string
	format      archive.Format
	solid       bool
	isDirRoot   bool
	hasDir      bool
	rootFolder  string
	groups      []zipExtractGroup
	outRels     []string
	dirFlags    []bool
	itemCount   int
	totalSize   int64
}

func sanitizedArchiveFolderName(archivePath string) string {
	folderName := strings.TrimSpace(archive.BaseName(archivePath))
	folderName = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, folderName)
	folderName = strings.TrimRight(folderName, ". ")
	if folderName == "" {
		folderName = "archive"
	}
	return folderName
}

func pruneDescendantEntries(es []archive.Entry) []archive.Entry {
	if len(es) == 0 {
		return nil
	}
	dirSet := make(map[string]bool)
	for _, e := range es {
		if e.IsDir {
			dirSet[strings.Trim(filepath.ToSlash(e.Path), "/")] = true
		}
	}
	seen := make(map[string]bool, len(es))
	out := make([]archive.Entry, 0, len(es))
	for _, e := range es {
		clean := strings.Trim(filepath.ToSlash(e.Path), "/")
		if clean == "" || seen[clean] {
			continue
		}
		hasAncestor := false
		for p := zipParent(clean); p != ""; p = zipParent(p) {
			if dirSet[p] {
				hasAncestor = true
				break
			}
		}
		if hasAncestor {
			continue
		}
		seen[clean] = true
		out = append(out, e)
	}
	return out
}

func commonParentDir(es []archive.Entry) string {
	if len(es) == 0 {
		return ""
	}
	firstParent := zipParent(es[0].Path)
	if firstParent == "" {
		return ""
	}
	prefix := strings.Split(firstParent, "/")
	for _, e := range es[1:] {
		p := zipParent(e.Path)
		if p == "" {
			return ""
		}
		parts := strings.Split(p, "/")
		limit := min(len(prefix), len(parts))
		match := 0
		for match < limit && prefix[match] == parts[match] {
			match++
		}
		prefix = prefix[:match]
		if len(prefix) == 0 {
			return ""
		}
	}
	return strings.Join(prefix, "/")
}

func buildExtractGroups(es []archive.Entry) (groups []zipExtractGroup, pruned []archive.Entry, outRels []string, dirFlags []bool) {
	pruned = pruneDescendantEntries(es)
	if len(pruned) == 0 {
		return nil, nil, nil, nil
	}
	nameCount := make(map[string]int, len(pruned))
	hasCollision := false
	for _, e := range pruned {
		k := strings.ToLower(e.Name)
		nameCount[k]++
		if nameCount[k] > 1 {
			hasCollision = true
		}
	}
	if hasCollision {
		base := commonParentDir(pruned)
		groups = []zipExtractGroup{{
			Paths:   entryPaths(pruned),
			BaseDir: base,
		}}
		outRels = make([]string, 0, len(pruned))
		dirFlags = make([]bool, 0, len(pruned))
		basePrefix := ""
		if base != "" {
			basePrefix = base + "/"
		}
		for _, e := range pruned {
			rel := strings.TrimPrefix(strings.Trim(filepath.ToSlash(e.Path), "/"), basePrefix)
			outRels = append(outRels, rel)
			dirFlags = append(dirFlags, e.IsDir)
		}
		return groups, pruned, outRels, dirFlags
	}
	order := make([]string, 0, 4)
	groupsMap := make(map[string][]archive.Entry)
	for _, e := range pruned {
		p := zipParent(e.Path)
		if _, ok := groupsMap[p]; !ok {
			order = append(order, p)
		}
		groupsMap[p] = append(groupsMap[p], e)
	}
	groups = make([]zipExtractGroup, 0, len(order))
	for _, parent := range order {
		groups = append(groups, zipExtractGroup{
			Paths:   entryPaths(groupsMap[parent]),
			BaseDir: parent,
		})
	}
	outRels = make([]string, 0, len(pruned))
	dirFlags = make([]bool, 0, len(pruned))
	for _, e := range pruned {
		outRels = append(outRels, e.Name)
		dirFlags = append(dirFlags, e.IsDir)
	}
	return groups, pruned, outRels, dirFlags
}

func zipDragPlanSubject(plan zipDragPlan) string {
	if plan.isDirRoot {
		return filepath.Base(plan.archivePath)
	}
	if len(plan.outRels) == 1 && plan.outRels[0] != "" {
		return plan.outRels[0]
	}
	if len(plan.outRels) > 1 {
		return i18n.F("%s（%d 个项目）", "%s (%d items)", filepath.Base(plan.archivePath), len(plan.outRels))
	}
	return filepath.Base(plan.archivePath)
}

func (v *zipView) buildEntriesDragPlan(es []archive.Entry) (zipDragPlan, bool) {
	if len(es) == 0 {
		return zipDragPlan{}, false
	}
	v.arcMu.Lock()
	arc := v.arc
	arcPath, pw, enc, info := v.path, v.password, v.encoding, v.info
	v.arcMu.Unlock()
	if arc == nil {
		return zipDragPlan{}, false
	}
	groups, pruned, outRels, dirFlags := buildExtractGroups(es)
	if len(pruned) == 0 {
		return zipDragPlan{}, false
	}
	var total int64
	hasDir := false
	for _, e := range pruned {
		total += v.entrySize(e)
		if e.IsDir {
			hasDir = true
		}
	}
	return zipDragPlan{
		archivePath: arcPath,
		password:    pw,
		encoding:    enc,
		format:      info.Format,
		solid:       info.Solid,
		hasDir:      hasDir,
		groups:      groups,
		outRels:     outRels,
		dirFlags:    dirFlags,
		itemCount:   len(pruned),
		totalSize:   total,
	}, true
}

func (v *zipView) buildRowDragPlan(row int) (zipDragPlan, bool) {
	if v.isParentRow(row) {
		return zipDragPlan{}, false
	}
	return v.buildEntriesDragPlan(v.targetEntries(row))
}

func (v *zipView) buildDirDragPlan(dir string) (zipDragPlan, bool) {
	v.arcMu.Lock()
	arc := v.arc
	arcPath, pw, enc, info := v.path, v.password, v.encoding, v.info
	v.arcMu.Unlock()
	if arc == nil {
		return zipDragPlan{}, false
	}
	if dir == "" {
		folder := sanitizedArchiveFolderName(arcPath)
		return zipDragPlan{
			archivePath: arcPath,
			password:    pw,
			encoding:    enc,
			format:      info.Format,
			solid:       info.Solid,
			isDirRoot:   true,
			hasDir:      true,
			rootFolder:  folder,
			groups:      []zipExtractGroup{{Paths: nil, BaseDir: ""}},
			outRels:     []string{folder},
			dirFlags:    []bool{true},
			itemCount:   info.Files + info.Dirs,
			totalSize:   info.TotalSize,
		}, true
	}
	if !v.validDir(dir) {
		return zipDragPlan{}, false
	}
	base := zipBase(dir)
	return zipDragPlan{
		archivePath: arcPath,
		password:    pw,
		encoding:    enc,
		format:      info.Format,
		solid:       info.Solid,
		hasDir:      true,
		groups:      []zipExtractGroup{{Paths: []string{dir}, BaseDir: zipParent(dir)}},
		outRels:     []string{base},
		dirFlags:    []bool{true},
		itemCount:   len(v.kids[dir]),
		totalSize:   v.dirSize[dir],
	}, true
}

func (v *zipView) extractPlanToTemp(ctx context.Context, plan zipDragPlan, progress archive.ProgressFunc, onConflict archive.ConflictFunc) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	arc, err := archive.Open(plan.archivePath, archive.OpenOptions{Password: plan.password, Encoding: plan.encoding})
	if err != nil {
		return nil, err
	}
	defer arc.Close()
	if plan.password != "" {
		arc.SetPassword(plan.password)
	}
	base, err := v.tempBaseDir()
	if err != nil {
		return nil, err
	}
	prefix := "x"
	if plan.isDirRoot || plan.hasDir {
		prefix = "d"
	}
	tmpDir, err := os.MkdirTemp(base, prefix)
	if err != nil {
		return nil, err
	}
	v.addTempDir(tmpDir)

	extractDest := tmpDir
	if plan.isDirRoot {
		extractDest = filepath.Join(tmpDir, plan.rootFolder)
		if err := os.MkdirAll(extractDest, 0o755); err != nil {
			return nil, err
		}
	}
	for _, grp := range plan.groups {
		if _, err := arc.Extract(ctx, archive.ExtractOptions{
			Dest:         extractDest,
			Paths:        grp.Paths,
			BaseDir:      grp.BaseDir,
			Overwrite:    archive.OverwriteAll,
			OnConflict:   onConflict,
			Progress:     progress,
			PreserveTime: true,
		}); err != nil {
			return nil, err
		}
	}
	if plan.isDirRoot {
		return []string{extractDest}, nil
	}
	out := make([]string, 0, len(plan.outRels))
	for i, rel := range plan.outRels {
		p := filepath.Join(tmpDir, filepath.FromSlash(rel))
		if i < len(plan.dirFlags) && plan.dirFlags[i] {
			_ = os.MkdirAll(p, 0o755)
		}
		out = append(out, p)
	}
	return out, nil
}

// extractTemp extracts entries into a fresh temp folder and returns their paths.
func (v *zipView) extractTemp(es []archive.Entry) ([]string, error) {
	return v.extractTempCtx(v.currentOpsCtx(), es)
}

func (v *zipView) extractTempCtx(ctx context.Context, es []archive.Entry) ([]string, error) {
	plan, ok := v.buildEntriesDragPlan(es)
	if !ok {
		return nil, errors.New(i18n.S("压缩文件未打开", "Archive is not open"))
	}
	return v.extractPlanToTemp(ctx, plan, nil, nil)
}

// extractDirTemp extracts an entire folder node (or archive root when dir=="")
// into a named folder inside a fresh temp directory for direct Explorer drag-out.
func (v *zipView) extractDirTemp(dir string) ([]string, error) {
	v.arcMu.Lock()
	hasArc := v.arc != nil
	v.arcMu.Unlock()
	if !hasArc {
		return nil, errors.New(i18n.S("压缩文件未打开", "Archive is not open"))
	}
	if dir != "" && !v.validDir(dir) {
		return nil, errors.New(i18n.F("文件夹不存在: %s", "Folder does not exist: %s", dir))
	}
	plan, ok := v.buildDirDragPlan(dir)
	if !ok {
		return nil, errors.New(i18n.S("压缩文件未打开", "Archive is not open"))
	}
	return v.extractPlanToTemp(v.currentOpsCtx(), plan, nil, nil)
}

func (v *zipView) openExtractedPath(p string) {
	switch {
	case archive.IsArchivePath(p):
		v.plugin.OpenZipManager(p)
	case zipCategory(p, false) == zipCatImage && v.plugin.Config().ImagePreview && v.plugin.host != nil && v.plugin.host.Bus().Has(purekit.CapImagePreview):
		if err := purekit.CallImagePreviewPath(context.Background(), v.plugin.host.Bus(), p); err != nil && !v.plugin.headless() {
			if err2 := mygo.Shell.OpenPath(p); err2 != nil {
				v.status = i18n.S("打开失败：", "Open failed: ") + err2.Error()
			}
		}
	default:
		if v.plugin.headless() {
			return
		}
		if err := mygo.Shell.OpenPath(p); err != nil {
			v.status = i18n.S("打开失败：", "Open failed: ") + err.Error()
		}
	}
}

// openEntry opens a folder in place, or extracts a file to temp and opens it
// (images in Image, nested archives in a new Zip window, others by shell).
func (v *zipView) openEntry(e archive.Entry) {
	if e.IsDir {
		v.navigate(e.Path)
		return
	}
	if !v.plugin.headless() && (e.Size > 4<<20 || v.info.Solid) {
		base, err := v.tempBaseDir()
		if err != nil {
			v.status = i18n.S("打开失败：", "Open failed: ") + err.Error()
			v.invalidate()
			return
		}
		dir, err := os.MkdirTemp(base, "o")
		if err != nil {
			v.status = i18n.S("打开失败：", "Open failed: ") + err.Error()
			v.invalidate()
			return
		}
		v.addTempDir(dir)
		outPath := filepath.Join(dir, e.Name)
		v.plugin.startExtract(zipExtractRequest{
			Archive:   v.path,
			Mode:      zipExtractCustom,
			Dest:      dir,
			Paths:     []string{e.Path},
			BaseDir:   zipParent(e.Path),
			Password:  v.password,
			Overwrite: archive.OverwriteAll,
			OnDone: func(err error) {
				if v.closed {
					return
				}
				if err != nil && !errors.Is(err, archive.ErrCanceled) {
					v.status = i18n.S("打开失败：", "Open failed: ") + zipErrText(err)
					v.invalidate()
					return
				}
				if err == nil {
					v.openExtractedPath(outPath)
					v.invalidate()
				}
			},
		})
		return
	}
	v.status = i18n.F("正在提取 %s…", "Extracting %s…", e.Name)
	pw := v.password
	ctx := v.currentOpsCtx()
	zipAsync(v.plugin, func() ([]string, error) { return v.extractTempCtx(ctx, []archive.Entry{e}) }, func(paths []string, err error) {
		if v.closed {
			return
		}
		v.status = ""
		if errors.Is(err, archive.ErrPasswordRequired) || errors.Is(err, archive.ErrWrongPassword) {
			v.requestPassword(pw != "" || errors.Is(err, archive.ErrWrongPassword), func(next string) {
				v.password = next
				v.openEntry(e)
			})
			v.invalidate()
			return
		}
		if err != nil && !errors.Is(err, archive.ErrCanceled) {
			v.status = i18n.S("打开失败：", "Open failed: ") + zipErrText(err)
			v.invalidate()
			return
		}
		v.invalidate()
		if len(paths) == 0 {
			return
		}
		v.openExtractedPath(paths[0])
	})
}

func (v *zipView) startDragDirectExtract(plan zipDragPlan, destDir string) {
	if v.closed || destDir == "" {
		return
	}
	targetDest := destDir
	if plan.isDirRoot {
		folder := plan.rootFolder
		if folder == "" {
			folder = sanitizedArchiveFolderName(plan.archivePath)
		}
		targetDest = filepath.Join(destDir, folder)
	}
	s := v.plugin.Config()
	v.plugin.startExtract(zipExtractRequest{
		Archive:    plan.archivePath,
		Subject:    zipDragPlanSubject(plan),
		Mode:       zipExtractCustom,
		Dest:       targetDest,
		Groups:     plan.groups,
		Password:   plan.password,
		Overwrite:  zipOverwriteMode(s.OverwriteMode),
		OpenFolder: false,
	})
}

func (v *zipView) startDragData(plan zipDragPlan) transfer.Data {
	if v.info.Encrypted && plan.password == "" {
		v.requestPassword(false, func(next string) { v.password = next })
		v.invalidate()
		return transfer.New()
	}
	if !v.plugin.headless() && hasNativeZipDrag {
		if !v.dragActive.CompareAndSwap(false, true) {
			return transfer.New()
		}
		// Start OLE DoDragDrop on the main thread immediately after mygo ends its gesture.
		go func() {
			mygo.RunOnMain(func() { v.runNativeDrag(plan) })
		}()
		return transfer.New()
	}
	paths, err := v.extractPlanToTemp(v.currentOpsCtx(), plan, nil, nil)
	if err != nil {
		if errors.Is(err, archive.ErrPasswordRequired) || errors.Is(err, archive.ErrWrongPassword) {
			v.requestPassword(v.password != "", func(next string) { v.password = next })
		} else {
			v.status = i18n.S("拖出失败：", "Drag out failed: ") + zipErrText(err)
		}
		v.invalidate()
		return transfer.New()
	}
	data, err := transfer.FileData(paths...)
	if err != nil {
		v.status = i18n.S("拖出失败：", "Drag out failed: ") + err.Error()
		v.invalidate()
		return transfer.New()
	}
	return data
}

// dragData initiates a non-blocking drag to Explorer or other applications.
func (v *zipView) dragData(row int) transfer.Data {
	if !v.isParentRow(row) {
		if e, ok := v.entryAtRow(row); ok && !v.chosen.Has(e.Path) {
			v.chosen.Clear()
			v.chosen.Add(e.Path)
			v.current = row
			v.anchorRow = row
			v.invalidate()
		}
	}
	plan, ok := v.buildRowDragPlan(row)
	if !ok {
		return transfer.New()
	}
	return v.startDragData(plan)
}

// dragDirData initiates a non-blocking drag of an archive folder node (or root).
func (v *zipView) dragDirData(dir string) transfer.Data {
	plan, ok := v.buildDirDragPlan(dir)
	if !ok {
		return transfer.New()
	}
	return v.startDragData(plan)
}

func (v *zipView) openDialog() {
	v.plugin.pickFiles(v.win, i18n.S("打开压缩文件", "Open Archive"), false, false, archiveFilters(), func(paths []string) {
		v.load(paths[0], "")
	})
}

func (v *zipView) extractDialog(row int) {
	if v.arc == nil {
		return
	}
	es := v.targetEntries(row)
	var paths []string
	var groups []zipExtractGroup
	base := ""
	if len(es) > 0 && (row >= 0 || len(v.selectedEntries()) > 0) {
		var pruned []archive.Entry
		groups, pruned, _, _ = buildExtractGroups(es)
		paths = entryPaths(pruned)
		if len(groups) == 1 {
			base = groups[0].BaseDir
		} else {
			base = v.cwd
		}
	}
	v.plugin.ShowExtractDialogGroups([]string{v.path}, paths, base, groups, v.password)
}

func (v *zipView) quickExtract(mode zipExtractMode) {
	if v.arc == nil {
		return
	}
	s := v.plugin.Config()
	v.plugin.startExtract(zipExtractRequest{Archive: v.path, Mode: mode, Password: v.password,
		Overwrite: zipOverwriteMode(s.OverwriteMode), OpenFolder: s.OpenFolderAfterExtract})
}

// runEdit closes the archive, rewrites it through a job and reloads it.
func (v *zipView) runEdit(op string, work func(j *zipJob, opt archive.CreateOptions) error) {
	if !v.editable() {
		v.status = i18n.S("该格式不支持修改", "This format does not support editing")
		v.invalidate()
		return
	}
	path, pw, cwd := v.path, v.password, v.cwd
	v.closeArchive()
	v.busy = true
	v.status = zipJobActiveTitle(op)
	v.plugin.startArchiveEdit(op, path, work, pw, func(err error) {
		v.busy = false
		v.status = ""
		if err != nil && !errors.Is(err, archive.ErrCanceled) {
			v.status = zipJobFailedTitle(op) + i18n.S("：", ": ") + zipErrText(err)
		}
		v.restoreCwd = cwd
		v.load(path, pw)
	})
	v.invalidate()
}

func (v *zipView) addSources(sources []string) {
	if len(sources) == 0 {
		return
	}
	into := v.cwd
	path := v.path
	v.runEdit("add", func(j *zipJob, opt archive.CreateOptions) error {
		return archive.AddFiles(j.ctx, path, sources, into, opt)
	})
}

func (v *zipView) deleteSelected() {
	es := v.selectedEntries()
	if len(es) == 0 {
		return
	}
	paths := entryPaths(es)
	path := v.path
	v.chosen.Clear()
	v.runEdit("delete", func(j *zipJob, opt archive.CreateOptions) error {
		return archive.DeleteEntries(j.ctx, path, paths, opt)
	})
}

func (v *zipView) startRename(e archive.Entry) {
	if !v.editable() {
		return
	}
	v.renameOpen = true
	v.renamePath = e.Path
	v.renameInput = e.Name
	v.renameErr = ""
	v.invalidate()
}

func (v *zipView) commitRename() bool {
	name := strings.TrimSpace(v.renameInput)
	if name == "" || strings.ContainsAny(name, `/\`) {
		v.renameErr = i18n.S("名称不能为空且不能包含 / 或 \\", "Name cannot be empty or contain / or \\")
		return false
	}
	if name == zipBase(v.renamePath) {
		v.renameOpen = false
		return true
	}
	oldPath := v.renamePath
	path := v.path
	v.renameOpen = false
	v.runEdit("rename", func(j *zipJob, opt archive.CreateOptions) error {
		return archive.RenameEntry(j.ctx, path, oldPath, name, opt)
	})
	return true
}

// dropFiles handles files dragged in from Explorer.
func (v *zipView) dropFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	if v.arc != nil && v.editable() {
		v.addSources(paths)
		return
	}
	if len(paths) == 1 && archive.IsArchivePath(paths[0]) {
		if v.path == "" {
			v.load(paths[0], "")
		} else {
			v.plugin.OpenZipManager(paths[0])
		}
		return
	}
	v.plugin.ShowCompressDialog(paths, "")
}

func (v *zipView) view(c *ui.Context) {
	if v.closed {
		return
	}
	pal := pureui.ApplyTheme(c)
	root := ui.Column(c).Fill().Background(pal.Bg)
	over := root.FileDragOver()
	root.Children(func() {
		title := "PureZip"
		badge := ""
		if v.path != "" {
			title = filepath.Base(v.path) + " — PureZip"
			if v.arc != nil {
				badge = v.info.Format.Label()
			}
		}
		pureui.WindowTitleBar(c, pal, iconArchive, ui.Hex("#FBBF24"), ui.Hex("#EA580C"), title, badge, 38, nil)
		v.toolbar(c, pal)
		ui.Box(c).Height(1).FillWidth().Background(pal.Border)
		switch {
		case v.path == "":
			v.startPage(c, pal, over)
		case v.loading:
			ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
				ui.Spinner(c)
				ui.Text(c, i18n.F("正在读取 %s…", "Loading %s…", filepath.Base(v.path))).FontSize(12).TextColor(pal.TextMuted)
			})
		case v.errText != "" && v.arc == nil:
			ui.Column(c).Grow(1).Children(func() {
				pureui.EmptyState(c, pureui.IconAlertCircle, i18n.S("无法打开压缩文件", "Unable to open archive"), v.errText+"\n"+v.path, pal, func() {
					ui.Row(c).Gap(8).Children(func() {
						ui.Button(c, i18n.S("重试", "Retry")).OnClick(func() { v.load(v.path, v.password) })
						ui.PrimaryButton(c, i18n.S("打开其他文件", "Open Another File")).OnClick(v.openDialog)
					})
				})
			})
		case v.arc == nil:
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, v.status).FontSize(12).TextColor(pal.TextMuted)
			})
		default:
			v.pathBar(c, pal)
			ui.Box(c).Height(1).FillWidth().Background(pal.Border)
			ui.Split(c, &v.split, func() { v.treePane(c, pal) }, func() { v.tablePane(c, pal, over) }).Grow(1)
		}
		ui.Box(c).Height(1).FillWidth().Background(pal.Border)
		v.statusBar(c, pal)
	})
	if dropped := root.DroppedFiles(); len(dropped) > 0 {
		v.dropFiles(dropped)
	}

	v.modals(c, pal)

	if c.Shortcut(ui.Cmd, ui.KeyO) {
		v.openDialog()
	}
	if c.Shortcut(ui.Cmd, ui.KeyN) {
		v.plugin.ShowCompressDialog(nil, "")
	}
	if c.Shortcut(ui.Cmd, ui.KeyE) {
		v.extractDialog(-1)
	}
	if c.Shortcut(ui.Cmd, ui.KeyF) && v.arc != nil {
		v.searchHandle.Focus(c)
	}
	if c.Shortcut(0, ui.KeyF5) && v.path != "" && !v.busy {
		v.restoreCwd = v.cwd
		v.load(v.path, v.password)
	}
	if v.arc != nil && !v.pwPrompt && !v.renameOpen && !v.infoOpen && !v.confirmDel {
		if !v.searchHandle.Focused(c) {
			if c.Shortcut(ui.Cmd, ui.KeyA) {
				v.selectAllVisible()
				v.list.Focus(c)
			}
			if c.Shortcut(0, ui.KeyEscape) && v.chosen.Len() > 0 {
				v.clearSelection()
			}
		}
		if c.Shortcut(ui.Alt, ui.KeyLeft) {
			v.goBack()
		}
		if c.Shortcut(ui.Alt, ui.KeyRight) {
			v.goForward()
		}
		if c.Shortcut(ui.Alt, ui.KeyUp) {
			v.goUp()
		}
	}
}

func (v *zipView) toolButton(c *ui.Context, pal pureui.Palette, icon *ui.SVG, label, tip string, disabled bool, onClick func()) ui.Element {
	b := ui.ButtonBase(c).Height(34).Padding(0, 10).Radius(8).Gap(5).Center().Label(label).Disabled(disabled).Tooltip(tip).Transition(pureui.HoverTransition)
	fg := pal.Text
	iconFg := pal.Accent
	switch {
	case disabled:
		fg = pal.TextMuted.Alpha(0.5)
		iconFg = fg
	case b.Pressed():
		b.Background(winUIActiveFill(pal))
	case b.Hovered():
		b.Background(pal.CardHover)
	default:
		b.Background(pal.ControlBg).Border(1, winUICardBorder(pal))
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(16, 16).TextColor(iconFg)
		ui.Text(c, label).FontSize(12).FontWeight(500).SingleLine().TextColor(fg)
	})
	if onClick != nil {
		b.OnClick(onClick)
	}
	return b
}

func (v *zipView) toolIconButton(c *ui.Context, pal pureui.Palette, icon *ui.SVG, label, tip string, disabled bool, onClick func()) ui.Element {
	b := pureui.IconButton(c, icon, label, tip, false, false, pal).Size(34, 34).Radius(8).Disabled(disabled)
	if onClick != nil {
		b.OnClick(onClick)
	}
	return b
}

func (v *zipView) toolbar(c *ui.Context, pal pureui.Palette) {
	hasArc := v.arc != nil && !v.busy
	ui.Row(c).Padding(6, 10).Gap(4).AlignItems(ui.Center).Background(pal.SidebarBg).Children(func() {
		v.toolIconButton(c, pal, iconFolderOpen, i18n.S("打开", "Open"), i18n.S("打开压缩文件 (Ctrl+O)", "Open Archive (Ctrl+O)"), false, v.openDialog)
		v.toolIconButton(c, pal, iconCompress, i18n.S("新建", "New"), i18n.S("新建压缩文件 (Ctrl+N)", "New Archive (Ctrl+N)"), false, func() { v.plugin.ShowCompressDialog(nil, "") })
		ui.Box(c).Width(1).Height(22).Margin(0, 4).Background(pal.Border)
		v.toolButton(c, pal, iconExtract, i18n.S("解压", "Extract"), i18n.S("解压到… (Ctrl+E)", "Extract To… (Ctrl+E)"), !hasArc, func() { v.extractDialog(-1) })
		qb := ui.ButtonBase(c).Size(18, 34).Radius(6).Label(i18n.S("解压选项", "Extract Options")).Disabled(!hasArc).Tooltip(i18n.S("快速解压", "Quick Extract")).Center().Transition(pureui.HoverTransition)
		if qb.Hovered() && hasArc {
			qb.Background(pal.CardHover)
		}
		qb.Children(func() { ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(pal.TextMuted) })
		qb.Menu(func(m *ui.Menu) {
			if m.Item(i18n.S("解压到当前文件夹", "Extract Here")).Chosen() {
				v.quickExtract(zipExtractHere)
			}
			if m.Item(i18n.S("智能解压（自动判断是否新建文件夹）", "Smart Extract")).Chosen() {
				v.quickExtract(zipExtractSmart)
			}
			if v.path != "" && m.Item(i18n.F(`解压到 "%s\"`, `Extract to "%s\"`, archive.BaseName(v.path))).Chosen() {
				v.quickExtract(zipExtractFolder)
			}
			m.Separator()
			if m.Item(i18n.S("解压到…", "Extract To…")).Chosen() {
				v.extractDialog(-1)
			}
		})
		add := v.toolIconButton(c, pal, iconFilePlus, i18n.S("添加", "Add"), i18n.S("添加文件或文件夹到压缩包", "Add files or folders to archive"), !v.editable(), nil)
		add.Menu(func(m *ui.Menu) {
			if m.Item(i18n.S("添加文件…", "Add Files…")).Chosen() {
				v.plugin.pickFiles(v.win, i18n.S("添加文件到压缩包", "Add Files to Archive"), false, true, nil, v.addSources)
			}
			if m.Item(i18n.S("添加文件夹…", "Add Folder…")).Chosen() {
				v.plugin.pickFiles(v.win, i18n.S("添加文件夹到压缩包", "Add Folder to Archive"), true, true, nil, v.addSources)
			}
		})
		selCount, _ := v.selectedStats()
		v.toolIconButton(c, pal, pureui.IconTrash, i18n.S("删除", "Delete"), i18n.S("删除选中项 (Del)", "Delete selected items (Del)"), !v.editable() || selCount == 0, func() { v.confirmDel = true })
		v.toolIconButton(c, pal, iconShieldCheck, i18n.S("测试", "Test"), i18n.S("测试压缩文件完整性", "Test archive integrity"), !hasArc, func() { v.plugin.startTestArchive(v.path, v.password) })
		v.toolIconButton(c, pal, iconInfo, i18n.S("信息", "Info"), i18n.S("压缩文件信息", "Archive properties"), !hasArc, func() { v.infoOpen = true })
		ui.Box(c).Width(1).Height(22).Margin(0, 4).Background(pal.Border)
		v.toolIconButton(c, pal, pureui.IconSettings, i18n.S("PureZip 设置", "PureZip Settings"), i18n.S("打开 PureZip 设置", "Open PureZip Settings"), false, func() {
			if v.plugin.host != nil {
				v.plugin.host.OpenSettings(PluginID)
			}
		})
		ui.Box(c).Grow(1)
		if v.arc != nil {
			ui.SearchField(c, &v.query).Bind(&v.searchHandle).Width(190).Placeholder(i18n.S("在压缩包中搜索", "Search archive")).Label(i18n.S("搜索压缩包", "Search archive")).
				Background(pal.ControlBg).Border(1, winUICardBorder(pal)).FocusRing(false)
		}
	})
}

func (v *zipView) pathBar(c *ui.Context, pal pureui.Palette) {
	ui.Row(c).Padding(6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
			if pureui.IconButton(c, iconArrowLeft, i18n.S("后退", "Back"), i18n.S("后退 (Alt+←)", "Back (Alt+←)"), false, false, pal).Disabled(!v.canGoBack()).Clicked() {
				v.goBack()
			}
			if pureui.IconButton(c, iconArrowRight, i18n.S("前进", "Forward"), i18n.S("前进 (Alt+→)", "Forward (Alt+→)"), false, false, pal).Disabled(!v.canGoForward()).Clicked() {
				v.goForward()
			}
			if pureui.IconButton(c, iconArrowUp, i18n.S("上一级", "Up"), i18n.S("返回上一级 (Backspace / Alt+↑)", "Up one level (Backspace / Alt+↑)"), false, false, pal).Disabled(v.cwd == "").Clicked() {
				v.goUp()
			}
		})
		items := []string{filepath.Base(v.path)}
		if v.cwd != "" {
			items = append(items, strings.Split(v.cwd, "/")...)
		}
		v.crumb = len(items) - 1
		ui.Row(c).Grow(1).MinWidth(0).Padding(5, 10).Radius(8).Background(pal.ControlBg).Border(1, winUICardBorder(pal)).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, iconArchive).Size(14, 14).TextColor(ui.Hex("#F97316"))
			if ui.Breadcrumbs(c, items, &v.crumb).Label(i18n.S("压缩包路径", "Archive path")).Grow(1).Changed() {
				v.navigate(strings.Join(items[1:v.crumb+1], "/"))
			}
		})
		if v.info.Format == archive.FormatZip {
			curEnc := v.encoding
			if curEnc == "" {
				curEnc = "auto"
			}
			encText := i18n.S("编码", "Encoding")
			if v.info.Encoding != "" {
				encText = v.info.Encoding
			}
			eb := ui.ButtonBase(c).Padding(4, 10).Radius(8).Label(i18n.S("文件名编码", "Filename Encoding")).Tooltip(i18n.S("切换 ZIP 文件名编码（解决中文/日文乱码）", "Switch ZIP filename encoding (fix garbled names)")).
				Background(pal.ControlBg).Border(1, winUICardBorder(pal)).Transition(pureui.HoverTransition)
			if eb.Hovered() {
				eb.Background(pal.CardHover)
			}
			eb.Children(func() {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, encText).FontSize(11).FontWeight(500).SingleLine().TextColor(pal.TextSecondary)
					ui.Icon(c, iconChevronDown).Size(11, 11).TextColor(pal.TextMuted)
				})
			})
			eb.Menu(func(m *ui.Menu) {
				encLabels := zipEncodingLabels()
				for i, opt := range zipEncodingOptions {
					if m.Item(encLabels[i]).Checked(strings.EqualFold(curEnc, opt)).Chosen() {
						v.encoding = opt
						v.restoreCwd = v.cwd
						v.load(v.path, v.password)
					}
				}
			})
		}
		if v.info.Encrypted || v.password != "" {
			ui.Box(c).Size(24, 24).Radius(6).Background(pal.WarningSoft).Center().Shrink(0).
				Tooltip(i18n.S("已加密", "Encrypted")).
				Children(func() {
					ui.Icon(c, pureui.IconLock).Size(13, 13).TextColor(pal.Warning)
				})
		}
	})
}

func (v *zipView) treeDirLabel(dir string) string {
	if dir == "" {
		return filepath.Base(v.path)
	}
	if idx, ok := v.index[dir]; ok {
		return v.entries[idx].Name
	}
	return zipBase(dir)
}

func (v *zipView) treePane(c *ui.Context, pal pureui.Palette) {
	treeBg := pal.SidebarBg
	if pal.Vibrant {
		treeBg = ui.Transparent
	}
	searching := strings.TrimSpace(v.query) != ""
	if searching {
		v.treeRow = -1
	} else if v.treeRow < 0 {
		v.treeNeedSync = true
	}
	v.treeOutline.List.Selected = &v.treeRow
	v.treeOutline.List.Label = func(i int) string {
		if i < 0 || i >= v.treeOutline.Rows() {
			return ""
		}
		return v.treeDirLabel(v.treeOutline.Item(i))
	}
	ui.Column(c).Fill().Background(treeBg).Children(func() {
		out := ui.Outline(c, &v.treeOutline, []string{""}, func(dir string) []string {
			return v.subdirPaths[dir]
		}, func(dir string) {
			activeDir := !searching && dir == v.cwd
			rowEl := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).MinWidth(0)
			rowEl.Children(func() {
				if activeDir {
					ui.Box(c.Key("zip-tree-pill")).Size(3, 14).Radius(1.5).Background(pal.Accent).Shrink(0).
						Transition(ui.ElementTransition{Match: zipTreePill{}, Animation: &pureui.NavPillSpring})
					ui.Text(c, v.treeDirLabel(dir)).FontWeight(600).SingleLine().Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, v.treeDirLabel(dir)).SingleLine().Shrink(1).MinWidth(0)
				}
			})
			rowEl.DragDataFrom(func() transfer.Data { return v.dragDirData(dir) }, zipDragNoPreviewOpts)
			rowEl.ContextMenu(func(m *ui.Menu) { v.treeMenu(m, dir) })
			if rowEl.DoubleClicked() {
				if len(v.subdirPaths[dir]) > 0 {
					if v.treeOutline.Open.Has(dir) {
						v.treeOutline.Open.Remove(dir)
					} else {
						v.treeOutline.Open.Add(dir)
					}
				}
				v.navigate(dir)
				v.treeOutline.List.Focus(c)
			} else if rowEl.Clicked() {
				v.navigate(dir)
				v.treeOutline.List.Focus(c)
			}
		}).Grow(1).Padding(6).Label(i18n.S("文件夹树", "Folder Tree"))

		if out.Submitted() && v.treeRow >= 0 && v.treeRow < v.treeOutline.Rows() {
			dir := v.treeOutline.Item(v.treeRow)
			if len(v.subdirPaths[dir]) > 0 {
				if v.treeOutline.Open.Has(dir) {
					v.treeOutline.Open.Remove(dir)
				} else {
					v.treeOutline.Open.Add(dir)
				}
			}
			if v.cwd != dir || searching {
				v.navigate(dir)
			}
		} else if out.Changed() && v.treeRow >= 0 && v.treeRow < v.treeOutline.Rows() {
			dir := v.treeOutline.Item(v.treeRow)
			if v.cwd != dir || searching {
				v.navigate(dir)
			}
		}

		if v.treeNeedSync && !searching {
			v.treeNeedSync = false
			for i := 0; i < v.treeOutline.Rows(); i++ {
				if v.treeOutline.Item(i) == v.cwd {
					if v.treeRow != i {
						v.treeRow = i
						v.treeOutline.List.ScrollIntoView(i)
						v.invalidate()
					}
					break
				}
			}
		}
	})
}

func (v *zipView) treeMenu(m *ui.Menu, dir string) {
	if v.arc == nil {
		return
	}
	if m.Item(i18n.S("打开", "Open")).Chosen() {
		v.navigate(dir)
	}
	if m.Item(i18n.S("解压到…", "Extract To…")).Chosen() {
		if dir == "" {
			v.plugin.ShowExtractDialog([]string{v.path}, nil, "", v.password)
		} else {
			v.plugin.ShowExtractDialog([]string{v.path}, []string{dir}, zipParent(dir), v.password)
		}
	}
	if m.Item(i18n.S("解压到同名文件夹", "Extract to Subfolder")).Chosen() {
		if dir == "" {
			v.quickExtract(zipExtractFolder)
		} else {
			s := v.plugin.Config()
			v.plugin.startExtract(zipExtractRequest{
				Archive: v.path, Mode: zipExtractCustom, Dest: filepath.Dir(v.path),
				Paths: []string{dir}, BaseDir: zipParent(dir), Password: v.password,
				Overwrite: zipOverwriteMode(s.OverwriteMode), OpenFolder: s.OpenFolderAfterExtract,
			})
		}
	}
}

func zipColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: "", ID: "select", Width: 38, Fixed: true, Align: ui.Center},
		{Title: i18n.S("名称", "Name"), ID: "name", Sortable: true, MinWidth: 180},
		{Title: i18n.S("大小", "Size"), ID: "size", Width: 92, Align: ui.End, Sortable: true},
		{Title: i18n.S("压缩后", "Packed"), ID: "packed", Width: 92, Align: ui.End, Sortable: true},
		{Title: i18n.S("类型", "Type"), ID: "type", Width: 128, Sortable: true},
		{Title: i18n.S("修改时间", "Modified"), ID: "modified", Width: 136, Sortable: true},
		{Title: "CRC32", ID: "crc", Width: 84},
	}
}

func (v *zipView) tablePane(c *ui.Context, pal pureui.Palette, over bool) {
	v.computeRows()
	searching := strings.TrimSpace(v.query) != ""
	v.list.Key = func(i int) any {
		if v.isParentRow(i) {
			return zipParentRowKey
		}
		if e, ok := v.entryAtRow(i); ok {
			return e.Path
		}
		return i
	}
	v.list.Label = func(i int) string {
		if v.isParentRow(i) {
			return ".."
		}
		if e, ok := v.entryAtRow(i); ok {
			return e.Name
		}
		return ""
	}
	v.list.Selection = &v.chosen
	v.list.Selected = &v.current
	v.list.Sort = &v.sort
	v.list.CellMenu = func(m *ui.Menu, row, _ int) {
		if v.isParentRow(row) {
			return
		}
		v.rowMenu(m, row)
	}
	box := ui.Column(c).Fill().Transition(pureui.HoverTransition)
	if pal.Vibrant {
		box.Background(pal.CardBg)
	}
	if over && v.editable() {
		box.Border(2, pal.Accent)
	}
	box.Children(func() {
		prevAnchor := v.anchorRow
		pendingOpenRow := -1
		totalRows := v.tableRowCount()
		tbl := ui.Table(c, &v.list, zipColumns(), totalRows, func(row, col int) {
			if v.isParentRow(row) {
				switch col {
				case 1:
					ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Icon(c, iconArrowUp).Size(15, 15).TextColor(pal.Accent).Shrink(0)
						ui.Text(c, "..").FontWeight(600).SingleLine()
					})
				case 4:
					ui.Text(c, i18n.S("上级文件夹", "Parent Folder")).SingleLine().TextColor(pal.TextMuted)
				}
				return
			}
			e, ok := v.entryAtRow(row)
			if !ok {
				return
			}
			selected := v.chosen.Has(e.Path)
			if col == 0 {
				checked := selected
				cb := ui.CheckboxBase(c, &checked).Size(16, 16).Center().
					Label(i18n.F("选择 %s", "Select %s", e.Name)).FocusRing(false)
				cb.Children(func() {
					cbBox := ui.Box(c).Size(15, 15).Radius(4).Shrink(0)
					if checked {
						cbBox.Background(ui.Hex("#FFFFFF").Alpha(0.95))
					} else {
						borderC := pal.BorderStrong
						if cb.Hovered() {
							borderC = pal.Accent
						}
						cbBox.Background(pal.ControlBg).Border(1, borderC)
					}
					cbBox.DrawOver(func(p *ui.Painter, r ui.Rect) {
						if checked {
							var path ui.Path
							path.MoveTo(r.X+r.W*0.22, r.Y+r.H*0.52).
								LineTo(r.X+r.W*0.42, r.Y+r.H*0.72).
								LineTo(r.X+r.W*0.78, r.Y+r.H*0.30)
							p.StrokePath(&path, 1.8, pal.Accent)
						}
					})
				})
				if cb.Changed() {
					v.toggleCheckboxRow(row, cb.ClickModifiers())
					v.list.Focus(c)
				}
				return
			}
			cell := ui.Row(c).FillWidth().MinHeight(20).AlignItems(ui.Center).MinWidth(0)
			switch col {
			case 1:
				cell.Gap(8)
			case 2, 3:
				cell.Justify(ui.End)
			}
			primaryFg := pal.Text
			secondaryFg := pal.TextSecondary
			mutedFg := pal.TextMuted
			if selected {
				primaryFg = ui.Hex("#FFFFFF")
				secondaryFg = ui.Hex("#FFFFFF").Alpha(0.86)
				mutedFg = ui.Hex("#FFFFFF").Alpha(0.80)
			}
			cell.Children(func() {
				switch col {
				case 1:
					v.entryIcon(c, e, pal, selected)
					ui.Text(c, e.Name).SingleLine().Shrink(1).MinWidth(0).TextColor(primaryFg)
					if e.Encrypted {
						lockFg := pal.Warning
						if selected {
							lockFg = ui.Hex("#FFFFFF")
						}
						ui.Icon(c, iconLock).Size(11, 11).TextColor(lockFg).Shrink(0)
					}
					if searching {
						ui.Text(c, "/"+zipParent(e.Path)).FontSize(11).SingleLine().TextColor(mutedFg).Shrink(1).MinWidth(0)
					}
				case 2:
					if e.IsDir {
						ui.Text(c, zipSize(v.dirSize[e.Path])).SingleLine().TextColor(mutedFg)
					} else {
						ui.Text(c, zipSize(e.Size)).SingleLine().TextColor(primaryFg)
					}
				case 3:
					if !e.IsDir {
						ui.Text(c, zipSize(e.Packed)).SingleLine().TextColor(secondaryFg)
					}
				case 4:
					ui.Text(c, zipTypeLabel(e.Name, e.IsDir)).SingleLine().TextColor(secondaryFg)
				case 5:
					ui.Text(c, zipTime(e.Modified)).SingleLine().TextColor(secondaryFg)
				case 6:
					if e.HasCRC && !e.IsDir {
						ui.Text(c, fmt.Sprintf("%08X", e.CRC32)).SingleLine().FontSize(11.5).TextColor(mutedFg)
					}
				}
			})
			cell.DragDataFrom(func() transfer.Data { return v.dragData(row) }, zipDragNoPreviewOpts)
			if cell.DoubleClicked() {
				pendingOpenRow = row
			} else if cell.Clicked() {
				v.clickTableRow(row, cell.ClickModifiers())
				v.list.Focus(c)
			}
		}).Grow(1).Label(i18n.S("压缩包内容", "Archive Contents"))
		v.chosen.Remove(zipParentRowKey)
		if pendingOpenRow >= 0 {
			v.clickTableRow(pendingOpenRow, 0)
			v.openRow(pendingOpenRow)
		} else if tbl.Changed() {
			if c.Modifiers()&ui.Shift != 0 && prevAnchor >= 0 && !v.isParentRow(prevAnchor) && prevAnchor < totalRows && v.current >= 0 && v.current < totalRows {
				v.selectRange(prevAnchor, v.current, c.Modifiers()&ui.Cmd == 0)
				v.anchorRow = prevAnchor
			} else if v.current >= 0 && v.current < totalRows && !v.isParentRow(v.current) {
				v.anchorRow = v.current
			}
		}
		if tbl.Submitted() && v.current >= 0 && v.current < totalRows {
			v.openRow(v.current)
		}
		if tbl.Shortcut(0, ui.KeyBackspace) && v.cwd != "" {
			v.goUp()
		}
		if tbl.Shortcut(0, ui.KeyF2) && v.editable() {
			if es := v.selectedEntries(); len(es) == 1 {
				v.startRename(es[0])
			} else if len(es) == 0 {
				if e, ok := v.entryAtRow(v.current); ok {
					v.startRename(e)
				}
			}
		}
		if tbl.Shortcut(0, ui.KeyDelete) && v.editable() && v.chosen.Len() > 0 {
			if n, _ := v.selectedStats(); n > 0 {
				v.confirmDel = true
			}
		}
		if selCount, selBytes := v.selectedStats(); selCount > 0 {
			allSel := len(v.rows) > 0 && selCount == len(v.rows)
			ui.Column(c.Key("zip-sel-ribbon")).FillWidth().Transition(zipRibbonTransition).Children(func() {
				ui.Box(c).Height(1).FillWidth().Background(pal.Border)
				ui.Row(c).FillWidth().Padding(5, 10).Gap(8).AlignItems(ui.Center).Background(pal.AccentSoft).Children(func() {
					togLabel := i18n.S("全选", "Select All")
					if allSel {
						togLabel = i18n.S("取消全选", "Deselect All")
					}
					tog := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label(togLabel).Shrink(0).Transition(pureui.HoverTransition)
					if tog.Hovered() {
						tog.Background(pal.CardHover)
					}
					tog.Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							cbBox := ui.Box(c).Size(15, 15).Radius(4).Shrink(0).Background(pal.Accent)
							cbBox.DrawOver(func(p *ui.Painter, r ui.Rect) {
								var path ui.Path
								if allSel {
									path.MoveTo(r.X+r.W*0.22, r.Y+r.H*0.52).
										LineTo(r.X+r.W*0.42, r.Y+r.H*0.72).
										LineTo(r.X+r.W*0.78, r.Y+r.H*0.30)
								} else {
									path.MoveTo(r.X+r.W*0.24, r.Y+r.H*0.50).
										LineTo(r.X+r.W*0.76, r.Y+r.H*0.50)
								}
								p.StrokePath(&path, 1.8, ui.Hex("#FFFFFF"))
							})
							ui.Text(c, togLabel).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text)
						})
					})
					tog.OnClick(func() {
						if allSel {
							v.clearSelection()
						} else {
							v.selectAllVisible()
						}
						v.list.Focus(c)
					})
					ui.Text(c, i18n.F("已选 %d 项 · %s", "%d selected · %s", selCount, zipSize(selBytes))).
						FontSize(11.5).SingleLine().Grow(1).MinWidth(0).TextColor(pal.Text).
						Tooltip(i18n.S("拖拽任意选中项即可解压", "Drag any selected item to extract")).
						ContentTransition(ui.ContentTransition{Numeric: true})
					ui.Button(c, i18n.S("解压选中", "Extract Selected")).Shrink(0).OnClick(func() {
						v.extractDialog(-1)
					})
					ui.Button(c, i18n.S("取消选择", "Clear")).Shrink(0).OnClick(func() {
						v.clearSelection()
						v.list.Focus(c)
					})
				})
			})
		}
		if len(v.rows) == 0 && (searching || !v.hasParentRow()) {
			ui.Column(c).Absolute().Top(40).Left(0).Right(0).AlignItems(ui.Center).Children(func() {
				msg := i18n.S("此文件夹为空", "This folder is empty")
				if searching {
					msg = i18n.F("没有匹配“%s”的文件", `No files match "%s"`, v.query)
				}
				ui.Text(c, msg).FontSize(12).TextColor(pal.TextMuted)
			})
		}
	})
}

func (v *zipView) entryIcon(c *ui.Context, e archive.Entry, pal pureui.Palette, selected bool) {
	if bm := v.plugin.zipShellIcon(e.Name, e.IsDir); bm != nil {
		ui.Image(c, bm).Size(16, 16).Shrink(0)
		return
	}
	icon, fg := zipKindIcon(zipCategory(e.Name, e.IsDir), pal)
	if selected {
		fg = ui.Hex("#FFFFFF")
	}
	ui.Icon(c, icon).Size(16, 16).TextColor(fg).Shrink(0)
}

func (v *zipView) rowMenu(m *ui.Menu, row int) {
	es := v.targetEntries(row)
	if len(es) == 0 {
		return
	}
	if len(es) == 1 && m.Item(i18n.S("打开", "Open")).Chosen() {
		v.openEntry(es[0])
	}
	if m.Item(i18n.S("解压到…", "Extract To…")).Chosen() {
		v.extractDialog(row)
	}
	if m.Item(i18n.S("解压到压缩文件所在位置", "Extract Here")).Chosen() {
		s := v.plugin.Config()
		groups, pruned, _, _ := buildExtractGroups(es)
		v.plugin.startExtract(zipExtractRequest{Archive: v.path, Mode: zipExtractCustom, Dest: filepath.Dir(v.path),
			Paths: entryPaths(pruned), Groups: groups, Password: v.password,
			Overwrite: zipOverwriteMode(s.OverwriteMode), OpenFolder: s.OpenFolderAfterExtract})
	}
	m.Separator()
	if m.Item(i18n.S("全选", "Select All")).Disabled(len(v.rows) == 0).Chosen() {
		v.selectAllVisible()
	}
	if m.Item(i18n.S("重命名", "Rename")).Disabled(!v.editable() || len(es) != 1).Chosen() {
		v.startRename(es[0])
	}
	if m.Item(i18n.S("删除", "Delete")).Disabled(!v.editable()).Chosen() {
		v.chosen.Clear()
		for _, e := range es {
			v.chosen.Add(e.Path)
		}
		v.confirmDel = true
	}
	if m.Item(i18n.S("复制文件名", "Copy Name")).Chosen() {
		names := make([]string, len(es))
		for i, e := range es {
			names[i] = e.Name
		}
		v.plugin.copyText(strings.Join(names, "\r\n"))
	}
}

func winUICardBorder(pal pureui.Palette) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			return ui.RGBA(0, 0, 0, 0.22)
		}
		return ui.RGBA(0, 0, 0, 0.36)
	}
	return ui.RGBA(0, 0, 0, 0.06)
}

func winUIActiveFill(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return ui.RGBA(255, 255, 255, 0.06)
	}
	if pal.Vibrant {
		return ui.RGBA(0, 0, 0, 0.045)
	}
	return ui.RGBA(0, 0, 0, 0.055)
}

func (v *zipView) statusBar(c *ui.Context, pal pureui.Palette) {
	ui.Row(c).Padding(5, 12).Gap(10).AlignItems(ui.Center).Background(pal.SidebarBg).Children(func() {
		left := ""
		switch {
		case v.status != "":
			left = v.status
		case v.arc != nil:
			n := len(v.rows)
			left = i18n.F("%d 个项目", "%d items", n)
		case v.path == "":
			left = i18n.S("拖放压缩文件以打开，拖放其他文件以压缩", "Drop an archive to open, or other files to compress")
		}
		ui.Text(c, left).FontSize(11).SingleLine().Grow(1).MinWidth(0).TextColor(pal.TextMuted)
		if v.arc != nil {
			info := v.info
			txt := i18n.F("文件 %d · 文件夹 %d · 原始 %s", "%d files · %d folders · %s", info.Files, info.Dirs, zipSize(info.TotalSize))
			if info.TotalPacked >= 0 {
				txt += i18n.F(" · 压缩后 %s（%s）", " · Packed %s (%s)", zipSize(info.TotalPacked), zipRatio(info.TotalPacked, info.TotalSize))
			}
			ui.Text(c, txt).FontSize(11).SingleLine().TextColor(pal.TextMuted).Shrink(0)
		}
	})
}

func (v *zipView) startPage(c *ui.Context, pal pureui.Palette, over bool) {
	ui.Column(c).Grow(1).Padding(28, 36).Gap(18).Children(func() {
		zone := ui.Column(c).Height(220).Radius(16).Center().Gap(12).Background(pal.CardBg).
			Border(1, winUICardBorder(pal)).Transition(pureui.HoverTransition)
		if over {
			zone.Background(pal.AccentSoft).Border(2, pal.Accent)
		}
		zone.Children(func() {
			ui.Box(c).Size(60, 60).Radius(16).Gradient(ui.Hex("#FBBF24"), ui.Hex("#EA580C"), 160).Center().
				Shadow(0, 6, 18, 0, ui.RGBA(234, 88, 12, 0.30)).Children(func() {
				ui.Icon(c, iconArchive).Size(28, 28).TextColor(ui.Hex("#FFFFFF"))
			})
			ui.Text(c, i18n.S("拖放压缩文件打开，或拖放文件压缩", "Drop archives to open, or files to compress")).FontSize(14).FontWeight(600).TextColor(pal.Text)
			ui.Text(c, "ZIP · 7Z · RAR · TAR · GZ · BZ2 · XZ · ZST").FontSize(11.5).TextColor(pal.TextMuted)
			ui.Row(c).Gap(10).Margin(6, 0, 0, 0).Children(func() {
				ui.PrimaryButton(c, i18n.S("打开压缩文件", "Open Archive")).OnClick(v.openDialog)
				ui.Button(c, i18n.S("新建压缩文件", "New Archive")).OnClick(func() { v.plugin.ShowCompressDialog(nil, "") })
			})
		})
		recent := v.plugin.Config().RecentArchives
		ui.Column(c).Gap(6).Grow(1).Children(func() {
			ui.Text(c, i18n.S("最近打开", "Recent Archives")).FontSize(13).FontWeight(600).TextColor(pal.Text)
			if len(recent) == 0 {
				ui.Text(c, i18n.S("暂无记录", "No recent archives")).FontSize(11.5).TextColor(pal.TextMuted)
				return
			}
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Gap(2).Children(func() {
					for _, p := range recent {
						p := p
						r := ui.ButtonBase(c.Key(p)).Padding(7, 10).Radius(8).Label(p).Transition(pureui.HoverTransition)
						if r.Hovered() {
							r.Background(pal.CardHover)
						}
						r.Children(func() {
							ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, iconArchive).Size(15, 15).TextColor(ui.Hex("#F97316"))
								ui.Text(c, filepath.Base(p)).FontSize(12.5).FontWeight(500).SingleLine().TextColor(pal.Text).Shrink(0)
								ui.Text(c, filepath.Dir(p)).FontSize(11).SingleLine().TextColor(pal.TextMuted).Shrink(1).MinWidth(0)
							})
						})
						r.OnClick(func() { v.load(p, "") })
					}
				})
			})
		})
	})
}

func (v *zipView) modals(c *ui.Context, pal pureui.Palette) {
	ui.Modal(c, &v.pwPrompt, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(34, 34).Radius(9).Background(pal.WarningSoft).Center().Children(func() {
					ui.Icon(c, iconLock).Size(17, 17).TextColor(pal.Warning)
				})
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, i18n.S("需要密码", "Password Required")).FontSize(14).FontWeight(650).TextColor(pal.Text)
					ui.Text(c, filepath.Base(v.path)).FontSize(11).SingleLine().TextColor(pal.TextMuted)
				})
			})
			submit := func() {
				if v.pwInput == "" {
					v.pwErr = i18n.S("请输入密码。", "Please enter a password.")
					return
				}
				pw, retry := v.pwInput, v.pwRetry
				v.pwPrompt = false
				v.pwRetry = nil
				if retry != nil {
					retry(pw)
				}
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				in := ui.TextInput(c, &v.pwInput).Grow(1).Placeholder(i18n.S("输入密码", "Enter password")).Label(i18n.S("压缩包密码", "Archive password")).AutoFocus()
				if !v.pwShow {
					in.Password()
				}
				if in.Submitted() {
					submit()
				}
				icon := pureui.IconEye
				if v.pwShow {
					icon = iconEyeOff
				}
				if pureui.IconButton(c, icon, i18n.S("显示密码", "Show Password"), i18n.S("显示/隐藏密码", "Show / hide password"), v.pwShow, false, pal).Clicked() {
					v.pwShow = !v.pwShow
				}
			})
			if v.pwErr != "" {
				ui.Text(c, v.pwErr).FontSize(11.5).TextColor(pal.Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, i18n.S("取消", "Cancel")).OnClick(func() { v.pwPrompt = false; v.pwRetry = nil })
				ui.PrimaryButton(c, i18n.S("确定", "OK")).OnClick(submit)
			})
		})
	})

	if v.confirmDel {
		n, _ := v.selectedStats()
		if res := ui.AlertDialog(c, &v.confirmDel, i18n.F("从压缩包中删除 %d 个项目？", "Delete %d items from archive?", n),
			i18n.S("删除后会重写压缩文件，此操作无法撤销。", "Deleting items rewrites the archive and cannot be undone."), i18n.S("取消", "Cancel"), i18n.S("删除", "Delete")); res == 1 {
			v.deleteSelected()
		}
	}

	ui.Modal(c, &v.renameOpen, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Text(c, i18n.S("重命名", "Rename")).FontSize(14).FontWeight(650).TextColor(pal.Text)
			ui.Text(c, v.renamePath).FontSize(11).SingleLine().TextColor(pal.TextMuted)
			in := ui.TextInput(c, &v.renameInput).Placeholder(i18n.S("新名称", "New name")).Label(i18n.S("新名称", "New name")).AutoFocus()
			if in.Submitted() {
				v.commitRename()
			}
			if v.renameErr != "" {
				ui.Text(c, v.renameErr).FontSize(11.5).TextColor(pal.Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, i18n.S("取消", "Cancel")).OnClick(func() { v.renameOpen = false })
				ui.PrimaryButton(c, i18n.S("确定", "OK")).OnClick(func() { v.commitRename() })
			})
		})
	})

	ui.Modal(c, &v.infoOpen, func() {
		info := v.info
		ui.Column(c).Width(420).Gap(10).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if bm := v.plugin.zipIconBitmap(); bm != nil {
					ui.Image(c, bm).Size(36, 36)
				}
				ui.Column(c).Gap(2).MinWidth(0).Grow(1).Children(func() {
					ui.Text(c, filepath.Base(v.path)).FontSize(14).FontWeight(650).SingleLine().TextColor(pal.Text)
					ui.Text(c, filepath.Dir(v.path)).FontSize(11).SingleLine().TextColor(pal.TextMuted)
				})
			})
			ui.Column(c).Gap(6).Padding(10, 12).Radius(10).Background(pal.CardBg).Children(func() {
				row := func(k, val string) {
					ui.Row(c).Gap(12).Children(func() {
						ui.Text(c, k).FontSize(12).Width(110).TextColor(pal.TextMuted)
						ui.Text(c, val).FontSize(12).Grow(1).TextColor(pal.Text).Selectable()
					})
				}
				yes := func(b bool) string {
					if b {
						return i18n.S("是", "Yes")
					}
					return i18n.S("否", "No")
				}
				row(i18n.S("格式", "Format"), info.Format.Label())
				row(i18n.S("文件大小", "File Size"), zipSize(info.FileSize))
				row(i18n.S("内容", "Contents"), i18n.F("%d 个文件，%d 个文件夹", "%d files, %d folders", info.Files, info.Dirs))
				row(i18n.S("原始大小", "Uncompressed"), zipSize(info.TotalSize))
				if info.TotalPacked >= 0 {
					row(i18n.S("压缩后", "Compressed"), i18n.F("%s（压缩率 %s）", "%s (ratio %s)", zipSize(info.TotalPacked), zipRatio(info.TotalPacked, info.TotalSize)))
				}
				row(i18n.S("加密", "Encrypted"), yes(info.Encrypted))
				if info.HeaderEncrypted {
					row(i18n.S("文件名加密", "Encrypted Names"), i18n.S("是", "Yes"))
				}
				row(i18n.S("固实压缩", "Solid"), yes(info.Solid))
				if info.MultiVolume {
					row(i18n.S("分卷", "Multi-Volume"), i18n.S("是", "Yes"))
				}
				if info.Encoding != "" {
					row(i18n.S("文件名编码", "Name Encoding"), info.Encoding)
				}
				if info.Comment != "" {
					row(i18n.S("注释", "Comment"), info.Comment)
				}
			})
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if !v.plugin.headless() && v.path != "" {
					pureui.IconButton(c, pureui.IconFolder, i18n.S("在资源管理器中显示", "Reveal in Explorer"), i18n.S("在资源管理器中显示", "Reveal in Explorer"), false, false, pal).Size(30, 30).OnClick(func() { mygo.Shell.ShowItemInFolder(v.path) })
				}
				ui.PrimaryButton(c, i18n.S("关闭", "Close")).OnClick(func() { v.infoOpen = false })
			})
		})
	})
}

func zipLowerRune(s string, pos int) (rune, int) {
	b := s[pos]
	if b < utf8.RuneSelf {
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		return rune(b), pos + 1
	}
	r, w := utf8.DecodeRuneInString(s[pos:])
	return unicode.ToLower(r), pos + w
}

func zipIsDigit(r rune) bool {
	if r >= '0' && r <= '9' {
		return true
	}
	return r >= utf8.RuneSelf && unicode.IsDigit(r)
}

func zipScanDigits(s string, start int) (sigStart, end, sigCount int) {
	pos := start
	sigStart = -1
	for pos < len(s) {
		b := s[pos]
		if b < utf8.RuneSelf {
			if b < '0' || b > '9' {
				break
			}
			if b != '0' {
				if sigStart < 0 {
					sigStart = pos
				}
				sigCount++
			} else if sigStart >= 0 {
				sigCount++
			}
			pos++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[pos:])
		if !unicode.IsDigit(r) {
			break
		}
		if sigStart < 0 {
			sigStart = pos
		}
		sigCount++
		pos += w
	}
	if sigStart < 0 {
		sigStart = pos
	}
	return sigStart, pos, sigCount
}

// zipNaturalLess compares names case-insensitively with numeric runs by value.
func zipNaturalLess(a, b string) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		ca, ni := zipLowerRune(a, i)
		cb, nj := zipLowerRune(b, j)
		if zipIsDigit(ca) && zipIsDigit(cb) {
			sa, ea, cntA := zipScanDigits(a, i)
			sb, eb, cntB := zipScanDigits(b, j)
			if cntA != cntB {
				return cntA < cntB
			}
			pa, pb := sa, sb
			for pa < ea && pb < eb {
				ra, na := zipLowerRune(a, pa)
				rb, nb := zipLowerRune(b, pb)
				if ra != rb {
					return ra < rb
				}
				pa, pb = na, nb
			}
			i, j = ea, eb
			continue
		}
		if ca != cb {
			return ca < cb
		}
		i, j = ni, nj
	}
	return i == len(a) && j < len(b)
}
