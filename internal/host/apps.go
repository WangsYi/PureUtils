package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/pinyin"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
)

const (
	appScanTTL          = 10 * time.Minute
	appIconMaxCache     = 160
	appFrecencyMaxItems = 200
)

// AppEntry describes a discoverable desktop or Microsoft Store / UWP application.
type AppEntry struct {
	ID       string
	Name     string
	Path     string // filesystem path (.lnk/.exe/.url/.appref-ms); empty for UWP
	AUMID    string // shell:AppsFolder AppUserModelID for UWP apps
	Source   string // "startmenu" | "apppaths" | "desktop" | "uwp"
	Subtitle string
	IsUWP    bool

	lowerName   string
	compactName string
	pinyinFull  string
	pinyinInit  string
	asciiInit   string
}

type appFrecency struct {
	Count    int   `json:"count"`
	LastUnix int64 `json:"lastUnix"`
}

type appIndex struct {
	mu           sync.RWMutex
	entries      []AppEntry
	frecency     map[string]appFrecency
	lastScan     time.Time
	scanning     bool
	stopped      bool
	storePath    string
	headless     bool
	clip         clipboard.Service
	log          *core.Logger
	icons        *appIconCache
	scanFn       func() []AppEntry
	launchFn     func(AppEntry, bool) error
	onInvalidate func()

	saveMu    sync.Mutex
	saveTimer *time.Timer
}

func newAppIndex(homeDir string, headless bool, clip clipboard.Service, log *core.Logger, onInvalidate func()) *appIndex {
	idx := &appIndex{
		frecency:     map[string]appFrecency{},
		headless:     headless,
		clip:         clip,
		log:          log,
		onInvalidate: onInvalidate,
		scanFn:       scanInstalledApps,
		launchFn:     launchAppEntry,
	}
	if homeDir != "" {
		idx.storePath = filepath.Join(homeDir, "launcher_apps.json")
		idx.loadFrecency()
	}
	if !headless {
		idx.icons = newAppIconCache(appIconMaxCache, onInvalidate)
	}
	return idx
}

func (idx *appIndex) Start() {
	if idx == nil || idx.headless {
		return
	}
	idx.RefreshAsync(true)
}

func (idx *appIndex) Stop() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	idx.stopped = true
	idx.mu.Unlock()

	idx.saveMu.Lock()
	if idx.saveTimer != nil {
		idx.saveTimer.Stop()
		idx.saveTimer = nil
		go idx.flushFrecency()
	}
	idx.saveMu.Unlock()

	if idx.icons != nil {
		idx.icons.Stop()
	}
}

func (idx *appIndex) EnsureFresh() {
	if idx == nil || idx.headless {
		return
	}
	idx.RefreshAsync(false)
}

func (idx *appIndex) RefreshAsync(force bool) {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	if idx.stopped || idx.scanning || idx.scanFn == nil {
		idx.mu.Unlock()
		return
	}
	if !force && !idx.lastScan.IsZero() && time.Since(idx.lastScan) < appScanTTL {
		idx.mu.Unlock()
		return
	}
	idx.scanning = true
	scanFn := idx.scanFn
	idx.mu.Unlock()

	go func() {
		raw := scanFn()
		entries := prepareAppEntries(raw)
		idx.mu.Lock()
		stopped := idx.stopped
		if !stopped {
			idx.entries = entries
			idx.lastScan = time.Now()
		}
		idx.scanning = false
		inv := idx.onInvalidate
		idx.mu.Unlock()

		if !stopped && inv != nil {
			inv()
		}
	}()
}

// SetAppsForTest replaces indexed entries directly for deterministic unit tests.
func (idx *appIndex) SetAppsForTest(raw []AppEntry) {
	if idx == nil {
		return
	}
	entries := prepareAppEntries(raw)
	idx.mu.Lock()
	idx.entries = entries
	idx.lastScan = time.Now()
	idx.mu.Unlock()
}

func (idx *appIndex) loadFrecency() {
	if idx.storePath == "" {
		return
	}
	data, err := os.ReadFile(idx.storePath)
	if err != nil {
		return
	}
	var m map[string]appFrecency
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return
	}
	idx.frecency = m
}

func (idx *appIndex) recordLaunch(id string) {
	if idx == nil || id == "" {
		return
	}
	idx.mu.Lock()
	if idx.frecency == nil {
		idx.frecency = map[string]appFrecency{}
	}
	cur := idx.frecency[id]
	cur.Count++
	cur.LastUnix = time.Now().Unix()
	idx.frecency[id] = cur
	if len(idx.frecency) > appFrecencyMaxItems {
		pruneAppFrecency(idx.frecency, appFrecencyMaxItems)
	}
	idx.mu.Unlock()

	if idx.storePath == "" {
		return
	}
	if idx.headless {
		idx.flushFrecency()
		return
	}
	idx.saveMu.Lock()
	if idx.saveTimer != nil {
		idx.saveTimer.Stop()
	}
	idx.saveTimer = time.AfterFunc(400*time.Millisecond, func() {
		idx.flushFrecency()
	})
	idx.saveMu.Unlock()
}

func pruneAppFrecency(m map[string]appFrecency, keep int) {
	type kv struct {
		k string
		v appFrecency
	}
	items := make([]kv, 0, len(m))
	for k, v := range m {
		items = append(items, kv{k: k, v: v})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].v.LastUnix != items[j].v.LastUnix {
			return items[i].v.LastUnix > items[j].v.LastUnix
		}
		return items[i].v.Count > items[j].v.Count
	})
	for i := keep; i < len(items); i++ {
		delete(m, items[i].k)
	}
}

func (idx *appIndex) flushFrecency() {
	if idx.storePath == "" {
		return
	}
	idx.mu.RLock()
	snapshot := make(map[string]appFrecency, len(idx.frecency))
	for k, v := range idx.frecency {
		snapshot[k] = v
	}
	idx.mu.RUnlock()

	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(idx.storePath), 0o755)
	tmp := idx.storePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, idx.storePath)
}

func (idx *appIndex) Launch(e AppEntry, elevated bool) error {
	if idx == nil || idx.launchFn == nil {
		return nil
	}
	err := idx.launchFn(e, elevated)
	if err == nil {
		idx.recordLaunch(e.ID)
	} else if idx.log != nil {
		idx.log.Warnf("启动应用 %s 失败: %v", e.Name, err)
	}
	return err
}

func (idx *appIndex) IconBitmap(e AppEntry) *ui.Bitmap {
	if idx == nil || idx.icons == nil {
		return nil
	}
	parsePath := e.Path
	if e.IsUWP && e.AUMID != "" {
		parsePath = `shell:AppsFolder\` + e.AUMID
	}
	if parsePath == "" {
		return nil
	}
	return idx.icons.Request(e.ID, parsePath)
}

func (idx *appIndex) Search(rawQuery string, limit int) []LauncherItem {
	if idx == nil {
		return nil
	}
	rawTrimLeft := strings.TrimLeftFunc(rawQuery, unicode.IsSpace)
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		return nil
	}
	lowerRaw := strings.ToLower(rawTrimLeft)
	boosted := false
	searchQ := q
	if lowerRaw == "app" || strings.HasPrefix(lowerRaw, "app ") {
		if len(rawTrimLeft) > 3 {
			searchQ = strings.TrimSpace(rawTrimLeft[3:])
		} else {
			searchQ = ""
		}
		boosted = true
	} else if strings.HasPrefix(lowerRaw, "a ") {
		searchQ = strings.TrimSpace(rawTrimLeft[2:])
		boosted = true
	}
	if searchQ == "" && !boosted {
		return nil
	}
	if limit <= 0 {
		limit = 8
	}

	nowUnix := time.Now().Unix()
	idx.mu.RLock()
	entries := idx.entries
	frec := idx.frecency
	if len(entries) == 0 {
		idx.mu.RUnlock()
		return nil
	}

	type scored struct {
		entry AppEntry
		score int
	}
	hits := make([]scored, 0, 12)
	base := 0
	if boosted {
		base = 1700
	}
	for i := range entries {
		e := entries[i]
		s := 0
		if searchQ == "" {
			// Bare "app " / "a " prefix lists top frequent / installed apps.
			s = 100
		} else {
			s = scoreAppEntry(searchQ, e)
			if s == 0 {
				continue
			}
		}
		if f, ok := frec[e.ID]; ok {
			s += frecencyBonus(f, nowUnix)
		}
		hits = append(hits, scored{entry: e, score: base + s})
	}
	idx.mu.RUnlock()

	if len(hits) == 0 {
		return nil
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].entry.lowerName != hits[j].entry.lowerName {
			return hits[i].entry.lowerName < hits[j].entry.lowerName
		}
		return hits[i].entry.ID < hits[j].entry.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}

	out := make([]LauncherItem, 0, len(hits))
	for _, h := range hits {
		e := h.entry
		entryCopy := e
		badge := i18n.S("应用", "App")
		iconSVG := pureui.IconExternalLink
		subtitle := e.Subtitle
		if subtitle == "" {
			if e.IsUWP {
				subtitle = i18n.S("Microsoft Store 应用", "Microsoft Store App")
			} else if e.Path != "" {
				subtitle = filepath.Dir(e.Path)
			}
		}
		out = append(out, LauncherItem{
			ID:         "app:" + e.ID,
			PluginID:   "apps",
			Title:      e.Name,
			Subtitle:   subtitle,
			Badge:      badge,
			Icon:       iconSVG,
			IconBitmap: idx.IconBitmap(e),
			Score:      h.score,
			IsMatch:    true,
			Actions:    idx.buildAppActions(entryCopy),
			Run: func(_ context.Context) error {
				return idx.Launch(entryCopy, false)
			},
		})
	}
	return out
}

func (idx *appIndex) buildAppActions(e AppEntry) []purekit.MatchAction {
	actions := make([]purekit.MatchAction, 0, 5)
	actions = append(actions, purekit.MatchAction{
		ID:       "open",
		Label:    i18n.S("打开", "Open"),
		Shortcut: "Enter",
		Icon:     pureui.IconExternalLink,
		Execute: func(_ context.Context) error {
			return idx.Launch(e, false)
		},
	})
	if !e.IsUWP && e.Path != "" {
		actions = append(actions, purekit.MatchAction{
			ID:    "admin",
			Label: i18n.S("以管理员身份运行", "Run as Administrator"),
			Icon:  pureui.IconShield,
			Execute: func(_ context.Context) error {
				return idx.Launch(e, true)
			},
		})
		actions = append(actions, purekit.MatchAction{
			ID:       "reveal",
			Label:    i18n.S("在资源管理器中定位", "Reveal in Explorer"),
			Shortcut: "Ctrl+Enter",
			Icon:     pureui.IconFolder,
			Execute: func(_ context.Context) error {
				if idx.headless {
					return nil
				}
				return platform.RevealInFolder(e.Path)
			},
		})
		actions = append(actions, purekit.MatchAction{Separator: true})
		actions = append(actions, purekit.MatchAction{
			ID:       "copy-path",
			Label:    i18n.S("复制完整路径", "Copy Full Path"),
			Shortcut: "Ctrl+Shift+C",
			Icon:     pureui.IconCopy,
			Execute: func(_ context.Context) error {
				if idx.clip == nil {
					return nil
				}
				return idx.clip.WriteText(e.Path, "host")
			},
		})
	} else if e.AUMID != "" {
		actions = append(actions, purekit.MatchAction{Separator: true})
		actions = append(actions, purekit.MatchAction{
			ID:       "copy-path",
			Label:    i18n.S("复制应用 ID", "Copy App ID"),
			Shortcut: "Ctrl+Shift+C",
			Icon:     pureui.IconCopy,
			Execute: func(_ context.Context) error {
				if idx.clip == nil {
					return nil
				}
				return idx.clip.WriteText(e.AUMID, "host")
			},
		})
	}
	return actions
}

func frecencyBonus(f appFrecency, nowUnix int64) int {
	bonus := f.Count * 12
	if bonus > 120 {
		bonus = 120
	}
	age := nowUnix - f.LastUnix
	switch {
	case age >= 0 && age <= 86400:
		bonus += 60
	case age >= 0 && age <= 7*86400:
		bonus += 30
	case age >= 0 && age <= 30*86400:
		bonus += 10
	}
	return bonus
}

func cleanAppDisplayName(raw string) string {
	name := strings.TrimSpace(raw)
	lower := strings.ToLower(name)
	for _, ext := range []string{".lnk", ".url", ".exe", ".appref-ms"} {
		if strings.HasSuffix(lower, ext) {
			name = strings.TrimSpace(name[:len(name)-len(ext)])
			break
		}
	}
	return name
}

var appNoiseKeywords = []string{
	"uninstall", "uninst", "卸载",
	"readme", "release notes", "changelog",
	"license", "documentation", "manual",
	"帮助文档", "说明文档", "访问官网", "官方网站", "更新日志",
}

func shouldSkipAppName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return true
	}
	for _, noise := range appNoiseKeywords {
		if strings.Contains(lower, noise) {
			return true
		}
	}
	if strings.HasPrefix(lower, "visit ") || strings.HasPrefix(lower, "remove ") {
		return true
	}
	return false
}

func appSourcePriority(src string) int {
	switch src {
	case "startmenu":
		return 4
	case "apppaths":
		return 3
	case "desktop":
		return 2
	case "uwp":
		return 1
	default:
		return 0
	}
}

func buildASCIIInitials(s string) string {
	var b strings.Builder
	newWord := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if newWord && r < 128 {
				b.WriteRune(unicode.ToLower(r))
			}
			newWord = false
			continue
		}
		newWord = true
	}
	return b.String()
}

func compactLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) || r == '-' || r == '_' || r == '.' {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func prepareAppEntries(raw []AppEntry) []AppEntry {
	byName := make(map[string]int, len(raw))
	byPath := make(map[string]int, len(raw))
	out := make([]AppEntry, 0, len(raw))

	for _, e := range raw {
		e.Name = cleanAppDisplayName(e.Name)
		if shouldSkipAppName(e.Name) {
			continue
		}
		if e.ID == "" {
			if e.IsUWP && e.AUMID != "" {
				e.ID = "uwp:" + strings.ToLower(e.AUMID)
			} else if e.Path != "" {
				e.ID = strings.ToLower(filepath.Clean(e.Path))
			} else {
				continue
			}
		}
		e.lowerName = strings.ToLower(e.Name)
		e.compactName = compactLower(e.Name)
		if full, init, hasHan := pinyin.Convert(e.Name); hasHan {
			e.pinyinFull = full
			e.pinyinInit = init
		}
		e.asciiInit = buildASCIIInitials(e.Name)

		if e.Path != "" {
			pk := strings.ToLower(filepath.Clean(e.Path))
			if prev, ok := byPath[pk]; ok {
				if appSourcePriority(e.Source) > appSourcePriority(out[prev].Source) {
					out[prev] = e
				}
				continue
			}
		}
		if prev, ok := byName[e.lowerName]; ok {
			if appSourcePriority(e.Source) > appSourcePriority(out[prev].Source) {
				if out[prev].Path != "" {
					delete(byPath, strings.ToLower(filepath.Clean(out[prev].Path)))
				}
				out[prev] = e
				if e.Path != "" {
					byPath[strings.ToLower(filepath.Clean(e.Path))] = prev
				}
			}
			continue
		}
		idx := len(out)
		out = append(out, e)
		byName[e.lowerName] = idx
		if e.Path != "" {
			byPath[strings.ToLower(filepath.Clean(e.Path))] = idx
		}
	}
	return out
}

func scoreAppEntry(query string, e AppEntry) int {
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return 0
	}
	fullQ := strings.ToLower(strings.TrimSpace(query))
	compactQ := compactLower(fullQ)

	if e.lowerName == fullQ || (compactQ != "" && e.compactName == compactQ) {
		return 1000
	}
	if e.pinyinFull != "" && (e.pinyinFull == compactQ || e.pinyinInit == compactQ) {
		return 940
	}
	if e.asciiInit != "" && len(compactQ) >= 2 && e.asciiInit == compactQ {
		return 900
	}

	total := 0
	minScore := 1 << 30
	for _, tok := range tokens {
		best := 0
		switch {
		case e.lowerName == tok:
			best = 900
		case strings.HasPrefix(e.lowerName, tok):
			best = 760
		case strings.HasPrefix(e.compactName, tok):
			best = 720
		case e.pinyinInit != "" && strings.HasPrefix(e.pinyinInit, tok):
			best = 700
		case e.pinyinFull != "" && strings.HasPrefix(e.pinyinFull, tok):
			best = 660
		case e.asciiInit != "" && len(tok) >= 2 && strings.HasPrefix(e.asciiInit, tok):
			best = 640
		case strings.Contains(e.lowerName, tok):
			best = 480
		case strings.Contains(e.compactName, tok):
			best = 440
		case e.pinyinFull != "" && strings.Contains(e.pinyinFull, tok):
			best = 420
		case e.pinyinInit != "" && strings.Contains(e.pinyinInit, tok):
			best = 400
		case e.asciiInit != "" && len(tok) >= 2 && strings.Contains(e.asciiInit, tok):
			best = 380
		case len([]rune(tok)) >= 2 && isRuneSubsequence(tok, e.lowerName):
			best = 290
		case e.pinyinInit != "" && len(tok) >= 2 && isRuneSubsequence(tok, e.pinyinInit):
			best = 270
		}
		if best == 0 {
			return 0
		}
		total += best
		if best < minScore {
			minScore = best
		}
	}
	if len(tokens) == 1 {
		return total
	}
	return (minScore + total/len(tokens)) / 2
}
