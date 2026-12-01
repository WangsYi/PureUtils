package engine

import (
	"cmp"
	"container/heap"
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"pureutils/plugins/purefind/pinyin"
	"pureutils/plugins/purefind/usn"
)

const (
	defaultSearchLimit = 50000
	fileAttrDirectory  = 0x10
	fileAttrHidden     = 0x02
	fileAttrSystem     = 0x04
)

// VolumeIndex holds a single NTFS volume or user-mode root inside flat pointer-free slices.
type VolumeIndex struct {
	RootPath  string // e.g. "C:\\" or "C:\\Users\\demo\\Desktop"
	Letter    byte
	Label     string
	Serial    uint32
	JournalID uint64
	NextUsn   int64
	RootFRN   uint64
	IsNTFS    bool

	Nodes       []Node
	NameArena   []byte
	LowerArena  []byte
	PinyinArena []byte
	FRNToIdx    map[uint64]uint32
	PendingPFRN []uint64 // temporary parent FRNs populated only during bulk ingest

	FileCount    int
	DirCount     int
	DeletedCount int
}

// NewVolumeIndex initializes a VolumeIndex rooted at RootPath.
func NewVolumeIndex(vol usn.VolumeInfo, rootPath string, isNTFS bool) *VolumeIndex {
	if rootPath == "" && vol.Letter != 0 {
		rootPath = string(vol.Letter) + `:\`
	}
	rootFRN := vol.RootFRN
	if rootFRN == 0 && isNTFS {
		rootFRN = 0x0005000000000005
	}
	vi := &VolumeIndex{
		RootPath:  rootPath,
		Letter:    vol.Letter,
		Label:     vol.Label,
		Serial:    vol.Serial,
		JournalID: vol.JournalID,
		NextUsn:   vol.NextUsn,
		RootFRN:   rootFRN,
		IsNTFS:    isNTFS,
		FRNToIdx:  make(map[uint64]uint32, 1024),
	}
	// Node 0 is always the sentinel volume root.
	vi.Nodes = append(vi.Nodes, Node{
		FileID:    rootFRN,
		ParentIdx: nodeParentRoot,
		Flags:     flagIsDir | flagIsRoot | encodeCategoryFlags(CatFolder),
	})
	if rootFRN != 0 {
		vi.FRNToIdx[rootFRN] = 0
	}
	return vi
}

func (vi *VolumeIndex) allocStrings(name string, enablePinyin bool) (nOff uint32, nLen uint16, lOff uint32, lLen uint16, pOff uint32, pLen uint16, hasPy bool) {
	if len(name) > 65535 {
		name = name[:65535]
	}
	lower := strings.ToLower(name)
	if len(lower) > 65535 {
		lower = lower[:65535]
	}

	nOff = uint32(len(vi.NameArena))
	nLen = uint16(len(name))
	vi.NameArena = append(vi.NameArena, name...)

	lOff = uint32(len(vi.LowerArena))
	lLen = uint16(len(lower))
	vi.LowerArena = append(vi.LowerArena, lower...)

	if enablePinyin {
		if full, init, ok := pinyin.Convert(name); ok {
			combined := full + "\x00" + init
			if len(combined) > 65535 {
				combined = combined[:65535]
			}
			pOff = uint32(len(vi.PinyinArena))
			pLen = uint16(len(combined))
			vi.PinyinArena = append(vi.PinyinArena, combined...)
			hasPy = true
		}
	}
	return
}

func makeFlags(name string, attrs uint32, hasPy bool) (flags uint16, isDir bool) {
	isDir = attrs&fileAttrDirectory != 0
	if isDir {
		flags |= flagIsDir
	}
	if attrs&(fileAttrHidden|fileAttrSystem) != 0 || strings.HasPrefix(name, ".") {
		flags |= flagHidden
	}
	if hasPy {
		flags |= flagHasPinyin
	}
	flags |= encodeCategoryFlags(ClassifyName(name, isDir))
	return flags, isDir
}

// AddBulkRecords appends raw MFT records prior to FinishBulkLoad parent resolution.
func (vi *VolumeIndex) AddBulkRecords(recs []usn.Record, enablePinyin bool) {
	if vi.PendingPFRN == nil {
		vi.PendingPFRN = make([]uint64, len(vi.Nodes))
	}
	for _, r := range recs {
		if r.Name == "" || r.FRN == vi.RootFRN || r.Name == "." || r.Name == ".." {
			continue
		}
		if r.FRN != 0 && r.FRN == r.ParentFRN {
			continue
		}
		if _, exists := vi.FRNToIdx[r.FRN]; exists {
			continue
		}
		nOff, nLen, lOff, lLen, pOff, pLen, hasPy := vi.allocStrings(r.Name, enablePinyin)
		flags, isDir := makeFlags(r.Name, r.Attrs, hasPy)
		idx := uint32(len(vi.Nodes))
		vi.Nodes = append(vi.Nodes, Node{
			FileID:    r.FRN,
			ParentIdx: nodeParentUnresolved,
			NameOff:   nOff,
			LowerOff:  lOff,
			PinyinOff: pOff,
			NameLen:   nLen,
			LowerLen:  lLen,
			PinyinLen: pLen,
			Flags:     flags,
		})
		vi.PendingPFRN = append(vi.PendingPFRN, r.ParentFRN)
		vi.FRNToIdx[r.FRN] = idx
		if isDir {
			vi.DirCount++
		} else {
			vi.FileCount++
		}
	}
}

// FinishBulkLoad resolves all ParentIdx links in O(N), prunes unreachable orphan subtrees
// and excluded directory names, and releases temporary ParentFRN staging memory.
func (vi *VolumeIndex) FinishBulkLoad(excludeNames map[string]struct{}) {
	n := len(vi.Nodes)
	if n <= 1 {
		vi.PendingPFRN = nil
		return
	}
	const fallbackRoot48 uint64 = 0x0000000000000005

	for i := 1; i < n; i++ {
		if len(vi.PendingPFRN) <= i {
			break
		}
		pfrn := vi.PendingPFRN[i]
		if pfrn == vi.RootFRN || (vi.IsNTFS && (pfrn&0x0000FFFFFFFFFFFF) == fallbackRoot48) {
			vi.Nodes[i].ParentIdx = 0
			continue
		}
		if pIdx, ok := vi.FRNToIdx[pfrn]; ok && pIdx != uint32(i) {
			vi.Nodes[i].ParentIdx = pIdx
		} else {
			vi.Nodes[i].ParentIdx = nodeParentUnresolved
		}
	}
	vi.PendingPFRN = nil

	// Check reachability to root (Node 0) and excluded subtree ancestors.
	// state: 0=unknown, 1=visiting, 2=valid, 3=pruned
	state := make([]uint8, n)
	state[0] = 2
	chain := make([]uint32, 0, 32)

	isExcludedNode := func(idx uint32) bool {
		if len(excludeNames) == 0 || !vi.Nodes[idx].IsDir() {
			return false
		}
		ln := vi.nodeLower(idx)
		_, bad := excludeNames[ln]
		return bad
	}

	for i := 1; i < n; i++ {
		if state[i] != 0 {
			continue
		}
		chain = chain[:0]
		cur := uint32(i)
		verdict := uint8(3)
		for len(chain) < 96 {
			if int(cur) >= n {
				verdict = 3
				break
			}
			if state[cur] == 2 {
				verdict = 2
				break
			}
			if state[cur] == 3 || state[cur] == 1 || vi.Nodes[cur].ParentIdx == nodeParentUnresolved {
				verdict = 3
				break
			}
			if isExcludedNode(cur) {
				verdict = 3
				break
			}
			state[cur] = 1
			chain = append(chain, cur)
			if vi.Nodes[cur].ParentIdx == nodeParentRoot {
				verdict = 2
				break
			}
			cur = vi.Nodes[cur].ParentIdx
		}
		for _, c := range chain {
			state[c] = verdict
		}
	}

	deleted := 0
	files, dirs := 0, 0
	for i := 1; i < n; i++ {
		if state[i] != 2 || vi.Nodes[i].IsDeleted() {
			vi.Nodes[i].Flags |= flagDeleted
			delete(vi.FRNToIdx, vi.Nodes[i].FileID)
			deleted++
			continue
		}
		if vi.Nodes[i].IsDir() {
			dirs++
		} else {
			files++
		}
	}
	vi.FileCount = files
	vi.DirCount = dirs
	vi.DeletedCount = deleted
	if deleted > 1024 && deleted*6 > n {
		vi.Compact()
	}
}

// ApplyUSNEvents incrementally updates VolumeIndex from USN events and advances NextUsn.
func (vi *VolumeIndex) ApplyUSNEvents(evs []usn.USNEvent, enablePinyin bool, excludeNames map[string]struct{}) {
	for _, ev := range evs {
		if ev.Usn > vi.NextUsn {
			vi.NextUsn = ev.Usn
		}
		if ev.FRN == 0 || ev.FRN == vi.RootFRN || ev.Name == "." || ev.Name == ".." {
			continue
		}

		// File/directory deletion overrides create/rename.
		if ev.Reason&usn.ReasonFileDelete != 0 {
			vi.markDeletedFRN(ev.FRN)
			continue
		}

		if ev.Reason&(usn.ReasonFileCreate|usn.ReasonRenameNewName|usn.ReasonBasicInfoChange) == 0 {
			continue
		}

		lower := strings.ToLower(ev.Name)
		if (ev.Attrs&fileAttrDirectory != 0) && excludeNames != nil {
			if _, excluded := excludeNames[lower]; excluded {
				vi.markDeletedFRN(ev.FRN)
				continue
			}
		}

		pIdx, hasParent := vi.resolveParentFRN(ev.ParentFRN)
		if !hasParent {
			continue
		}

		if idx, exists := vi.FRNToIdx[ev.FRN]; exists && int(idx) < len(vi.Nodes) && !vi.Nodes[idx].IsDeleted() {
			cur := &vi.Nodes[idx]
			wasDir := cur.IsDir()
			if vi.nodeName(idx) != ev.Name {
				nOff, nLen, lOff, lLen, pOff, pLen, hasPy := vi.allocStrings(ev.Name, enablePinyin)
				cur.NameOff = nOff
				cur.NameLen = nLen
				cur.LowerOff = lOff
				cur.LowerLen = lLen
				cur.PinyinOff = pOff
				cur.PinyinLen = pLen
				flags, isDir := makeFlags(ev.Name, ev.Attrs, hasPy)
				cur.Flags = flags
				if wasDir != isDir {
					if isDir {
						vi.DirCount++
						if vi.FileCount > 0 {
							vi.FileCount--
						}
					} else {
						vi.FileCount++
						if vi.DirCount > 0 {
							vi.DirCount--
						}
					}
				}
			} else {
				_, isDir := makeFlags(ev.Name, ev.Attrs, cur.HasPinyin())
				flags, _ := makeFlags(ev.Name, ev.Attrs, cur.HasPinyin())
				cur.Flags = flags
				if wasDir != isDir {
					if isDir {
						vi.DirCount++
						if vi.FileCount > 0 {
							vi.FileCount--
						}
					} else {
						vi.FileCount++
						if vi.DirCount > 0 {
							vi.DirCount--
						}
					}
				}
			}
			if pIdx != idx {
				cur.ParentIdx = pIdx
			}
			continue
		}

		// New node creation (or recreated FRN).
		nOff, nLen, lOff, lLen, pOff, pLen, hasPy := vi.allocStrings(ev.Name, enablePinyin)
		flags, isDir := makeFlags(ev.Name, ev.Attrs, hasPy)
		idx := uint32(len(vi.Nodes))
		vi.Nodes = append(vi.Nodes, Node{
			FileID:    ev.FRN,
			ParentIdx: pIdx,
			NameOff:   nOff,
			LowerOff:  lOff,
			PinyinOff: pOff,
			NameLen:   nLen,
			LowerLen:  lLen,
			PinyinLen: pLen,
			Flags:     flags,
		})
		vi.FRNToIdx[ev.FRN] = idx
		if isDir {
			vi.DirCount++
		} else {
			vi.FileCount++
		}
	}

	if vi.DeletedCount > 1024 && vi.DeletedCount*6 > len(vi.Nodes) {
		vi.Compact()
	}
}

func (vi *VolumeIndex) resolveParentFRN(pfrn uint64) (uint32, bool) {
	if pfrn == vi.RootFRN || (vi.IsNTFS && (pfrn&0x0000FFFFFFFFFFFF) == 5) {
		return 0, true
	}
	idx, ok := vi.FRNToIdx[pfrn]
	if !ok || int(idx) >= len(vi.Nodes) || vi.Nodes[idx].IsDeleted() {
		return 0, false
	}
	return idx, true
}

func (vi *VolumeIndex) markDeletedFRN(frn uint64) {
	idx, ok := vi.FRNToIdx[frn]
	if !ok || int(idx) >= len(vi.Nodes) {
		return
	}
	delete(vi.FRNToIdx, frn)
	n := &vi.Nodes[idx]
	if n.IsDeleted() || n.IsRoot() {
		return
	}
	if n.IsDir() {
		if vi.DirCount > 0 {
			vi.DirCount--
		}
	} else if vi.FileCount > 0 {
		vi.FileCount--
	}
	n.Flags |= flagDeleted
	vi.DeletedCount++
}

// Compact reclaims deleted tombstones and dead arena strings in place.
func (vi *VolumeIndex) Compact() {
	if len(vi.Nodes) <= 1 {
		return
	}
	oldToNew := make([]uint32, len(vi.Nodes))
	for i := range oldToNew {
		oldToNew[i] = nodeParentUnresolved
	}
	oldToNew[0] = 0

	newNodes := make([]Node, 0, len(vi.Nodes)-vi.DeletedCount+1)
	newNodes = append(newNodes, vi.Nodes[0])

	newName := make([]byte, 0, len(vi.NameArena))
	newLower := make([]byte, 0, len(vi.LowerArena))
	newPinyin := make([]byte, 0, len(vi.PinyinArena))
	newMap := make(map[uint64]uint32, len(vi.FRNToIdx))
	if vi.RootFRN != 0 {
		newMap[vi.RootFRN] = 0
	}

	files, dirs := 0, 0
	for i := 1; i < len(vi.Nodes); i++ {
		nd := vi.Nodes[i]
		if nd.IsDeleted() {
			continue
		}
		newIdx := uint32(len(newNodes))
		oldToNew[i] = newIdx

		nStr := sliceBytes(vi.NameArena, nd.NameOff, nd.NameLen)
		lStr := sliceBytes(vi.LowerArena, nd.LowerOff, nd.LowerLen)
		pStr := sliceBytes(vi.PinyinArena, nd.PinyinOff, nd.PinyinLen)

		nd.NameOff = uint32(len(newName))
		newName = append(newName, nStr...)
		nd.LowerOff = uint32(len(newLower))
		newLower = append(newLower, lStr...)
		nd.PinyinOff = uint32(len(newPinyin))
		newPinyin = append(newPinyin, pStr...)

		newNodes = append(newNodes, nd)
		newMap[nd.FileID] = newIdx
		if nd.IsDir() {
			dirs++
		} else {
			files++
		}
	}

	for i := 1; i < len(newNodes); i++ {
		oldP := newNodes[i].ParentIdx
		if oldP < uint32(len(oldToNew)) && oldToNew[oldP] != nodeParentUnresolved {
			newNodes[i].ParentIdx = oldToNew[oldP]
		} else {
			newNodes[i].ParentIdx = 0
		}
	}

	vi.Nodes = newNodes
	vi.NameArena = newName
	vi.LowerArena = newLower
	vi.PinyinArena = newPinyin
	vi.FRNToIdx = newMap
	vi.FileCount = files
	vi.DirCount = dirs
	vi.DeletedCount = 0
}

func sliceBytes(buf []byte, off uint32, length uint16) []byte {
	end := uint64(off) + uint64(length)
	if end > uint64(len(buf)) {
		return nil
	}
	return buf[off:end]
}

func bytesToStringView(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(&b[0], len(b))
}

func (vi *VolumeIndex) nodeName(idx uint32) string {
	if int(idx) >= len(vi.Nodes) {
		return ""
	}
	nd := vi.Nodes[idx]
	return string(sliceBytes(vi.NameArena, nd.NameOff, nd.NameLen))
}

func (vi *VolumeIndex) nodeLower(idx uint32) string {
	if int(idx) >= len(vi.Nodes) {
		return ""
	}
	nd := vi.Nodes[idx]
	return string(sliceBytes(vi.LowerArena, nd.LowerOff, nd.LowerLen))
}

// BuildPath reconstructs the full Windows path for node idx on demand.
func (vi *VolumeIndex) BuildPath(idx uint32) string {
	if idx == 0 || int(idx) >= len(vi.Nodes) {
		return vi.RootPath
	}
	var parts [64]string
	nParts := 0
	cur := idx
	for cur != 0 && int(cur) < len(vi.Nodes) && nParts < len(parts) {
		nd := vi.Nodes[cur]
		if nd.IsRoot() || nd.ParentIdx == nodeParentRoot || nd.ParentIdx == nodeParentUnresolved {
			break
		}
		parts[nParts] = string(sliceBytes(vi.NameArena, nd.NameOff, nd.NameLen))
		nParts++
		cur = nd.ParentIdx
	}
	totalLen := len(vi.RootPath)
	needSep := totalLen > 0 && vi.RootPath[totalLen-1] != '\\' && vi.RootPath[totalLen-1] != '/'
	for i := nParts - 1; i >= 0; i-- {
		totalLen += len(parts[i])
		if i > 0 || needSep {
			totalLen++
		}
	}
	var sb strings.Builder
	sb.Grow(totalLen)
	sb.WriteString(vi.RootPath)
	if needSep && nParts > 0 {
		sb.WriteByte('\\')
	}
	for i := nParts - 1; i >= 0; i-- {
		sb.WriteString(parts[i])
		if i > 0 {
			sb.WriteByte('\\')
		}
	}
	return sb.String()
}

func (vi *VolumeIndex) buildLowerPath(idx uint32, scratch *[64][]byte) string {
	nParts := 0
	cur := idx
	for cur != 0 && int(cur) < len(vi.Nodes) && nParts < len(scratch) {
		nd := vi.Nodes[cur]
		if nd.IsRoot() || nd.ParentIdx == nodeParentRoot || nd.ParentIdx == nodeParentUnresolved {
			break
		}
		scratch[nParts] = sliceBytes(vi.LowerArena, nd.LowerOff, nd.LowerLen)
		nParts++
		cur = nd.ParentIdx
	}
	rootLower := strings.ToLower(vi.RootPath)
	needSep := len(rootLower) > 0 && rootLower[len(rootLower)-1] != '\\' && rootLower[len(rootLower)-1] != '/'
	totalLen := len(rootLower)
	for i := nParts - 1; i >= 0; i-- {
		totalLen += len(scratch[i])
		if i > 0 || needSep {
			totalLen++
		}
	}
	var sb strings.Builder
	sb.Grow(totalLen)
	sb.WriteString(rootLower)
	if needSep && nParts > 0 {
		sb.WriteByte('\\')
	}
	for i := nParts - 1; i >= 0; i-- {
		sb.Write(scratch[i])
		if i > 0 {
			sb.WriteByte('\\')
		}
	}
	return sb.String()
}

func (vi *VolumeIndex) ApproxMemBytes() int64 {
	return int64(cap(vi.Nodes))*int64(unsafe.Sizeof(Node{})) +
		int64(cap(vi.NameArena)+cap(vi.LowerArena)+cap(vi.PinyinArena)) +
		int64(len(vi.FRNToIdx))*24
}

// Index is a thread-safe collection of VolumeIndex shards plus Frecency usage boosts.
type Index struct {
	mu       sync.RWMutex
	volumes  []*VolumeIndex
	frecency map[string]int
}

// NewIndex initializes an empty in-memory search index.
func NewIndex() *Index {
	return &Index{
		frecency: make(map[string]int),
	}
}

// RecordLaunch increments Frecency affinity for an opened path.
func (ix *Index) RecordLaunch(fullPath string) {
	key := strings.ToLower(strings.TrimSpace(fullPath))
	if key == "" {
		return
	}
	ix.mu.Lock()
	ix.frecency[key]++
	if len(ix.frecency) > 2048 {
		for k, v := range ix.frecency {
			if v <= 1 {
				delete(ix.frecency, k)
			}
		}
	}
	ix.mu.Unlock()
}

// SetVolumes replaces all volumes atomically.
func (ix *Index) SetVolumes(vols []*VolumeIndex) {
	ix.mu.Lock()
	ix.volumes = vols
	ix.mu.Unlock()
}

// UpsertVolume replaces a matching volume (by NTFS Letter+Serial or RootPath) or appends it.
func (ix *Index) UpsertVolume(v *VolumeIndex) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for i, existing := range ix.volumes {
		if (v.IsNTFS && existing.IsNTFS && existing.Letter == v.Letter) ||
			strings.EqualFold(filepath.Clean(existing.RootPath), filepath.Clean(v.RootPath)) {
			ix.volumes[i] = v
			return
		}
	}
	ix.volumes = append(ix.volumes, v)
}

// MutateVolume acquires a write lock on the volume matching letter (or rootPath) and runs fn.
func (ix *Index) MutateVolume(letter byte, rootPath string, fn func(*VolumeIndex)) bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, vi := range ix.volumes {
		if (letter != 0 && vi.IsNTFS && vi.Letter == letter) ||
			(rootPath != "" && strings.EqualFold(filepath.Clean(vi.RootPath), filepath.Clean(rootPath))) {
			fn(vi)
			return true
		}
	}
	return false
}

// SnapshotVolumes returns shallow references to current VolumeIndex shards under read lock.
func (ix *Index) SnapshotStats() (files, dirs, volCount int, memBytes int64, volStats []VolumeStats) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	volCount = len(ix.volumes)
	volStats = make([]VolumeStats, 0, volCount)
	for _, vi := range ix.volumes {
		files += vi.FileCount
		dirs += vi.DirCount
		memBytes += vi.ApproxMemBytes()
		volStats = append(volStats, VolumeStats{
			RootPath:  vi.RootPath,
			Letter:    vi.Letter,
			Label:     vi.Label,
			IsNTFS:    vi.IsNTFS,
			FileCount: vi.FileCount,
			DirCount:  vi.DirCount,
			JournalID: vi.JournalID,
			NextUsn:   vi.NextUsn,
		})
	}
	return files, dirs, volCount, memBytes, volStats
}

type rawCandidate struct {
	volIdx  int
	nodeIdx uint32
	score   int
}

type candidateMinHeap []rawCandidate

func (h candidateMinHeap) Len() int { return len(h) }
func (h candidateMinHeap) Less(i, j int) bool {
	if h[i].score != h[j].score {
		return h[i].score < h[j].score
	}
	if h[i].volIdx != h[j].volIdx {
		return h[i].volIdx > h[j].volIdx
	}
	return h[i].nodeIdx > h[j].nodeIdx
}
func (h candidateMinHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *candidateMinHeap) Push(x any)   { *h = append(*h, x.(rawCandidate)) }
func (h *candidateMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// Search queries all indexed volumes in parallel and returns ranked/sorted results.
func (ix *Index) Search(ctx context.Context, req SearchRequest, enablePinyin bool, metaLookup func(string) FileMeta) SearchResponse {
	start := time.Now()
	pq := ParseQuery(req.Query)
	limit := req.MaxResults
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	keepCap := limit

	ix.mu.RLock()
	vols := append([]*VolumeIndex(nil), ix.volumes...)
	var frecCopy map[string]int
	if len(ix.frecency) > 0 {
		frecCopy = make(map[string]int, len(ix.frecency))
		for k, v := range ix.frecency {
			frecCopy[k] = v
		}
	}
	ix.mu.RUnlock()

	if len(vols) == 0 {
		return SearchResponse{Elapsed: time.Since(start)}
	}

	type workRange struct {
		volIdx int
		start  uint32
		end    uint32
	}
	var ranges []workRange
	const chunkSize uint32 = 32768
	for viIdx, vi := range vols {
		n := uint32(len(vi.Nodes))
		for s := uint32(1); s < n; s += chunkSize {
			e := s + chunkSize
			if e > n {
				e = n
			}
			ranges = append(ranges, workRange{volIdx: viIdx, start: s, end: e})
		}
	}
	if len(ranges) == 0 {
		return SearchResponse{Elapsed: time.Since(start)}
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers > len(ranges) {
		workers = len(ranges)
	}
	if workers < 1 {
		workers = 1
	}

	// Only collect exact Top-K per worker during scanning when sorting by relevance.
	// For Name/Path/Size/ModTime sorting, we also cap at keepCap if query matches > keepCap
	// unless keepCap already accommodates virtualized display (e.g. 50,000).
	useTopKHeap := req.SortBy == SortRelevance

	type workerOut struct {
		total int
		cands []rawCandidate
	}
	outs := make([]workerOut, workers)
	var nextRangeIdx sync.Mutex
	curRange := 0

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			var scratch [64][]byte
			var minH candidateMinHeap
			var list []rawCandidate
			localTotal := 0

			for {
				if ctx != nil && ctx.Err() != nil {
					break
				}
				nextRangeIdx.Lock()
				rIdx := curRange
				if rIdx < len(ranges) {
					curRange++
				}
				nextRangeIdx.Unlock()
				if rIdx >= len(ranges) {
					break
				}

				rng := ranges[rIdx]
				vi := vols[rng.volIdx]
				nodes := vi.Nodes
				nameArena := vi.NameArena
				lowerArena := vi.LowerArena
				pinyinArena := vi.PinyinArena

				for i := rng.start; i < rng.end; i++ {
					if i&4095 == 0 && ctx != nil && ctx.Err() != nil {
						break
					}
					nd := nodes[i]
					if nd.Flags&flagDeleted != 0 || nd.Flags&flagIsRoot != 0 {
						continue
					}
					if !req.ShowHidden && nd.Flags&flagHidden != 0 {
						continue
					}
					isDir := nd.Flags&flagIsDir != 0
					if pq.WantFolders && !isDir {
						continue
					}
					if pq.WantFiles && isDir {
						continue
					}
					if req.Category != CatAll && nd.Category() != req.Category {
						continue
					}

					lowerName := bytesToStringView(sliceBytes(lowerArena, nd.LowerOff, nd.LowerLen))
					var pyCombined string
					if enablePinyin && nd.Flags&flagHasPinyin != 0 {
						pyCombined = bytesToStringView(sliceBytes(pinyinArena, nd.PinyinOff, nd.PinyinLen))
					}

					score, ok := pq.MatchNameTerms(lowerName, pyCombined, enablePinyin)
					if !ok {
						continue
					}
					if pq.NeedFullPath {
						lPath := vi.buildLowerPath(i, &scratch)
						ps, pok := pq.MatchPathTerms(lPath)
						if !pok {
							continue
						}
						score += ps
					}

					if nd.Category() == CatApp {
						score += 60
					} else if isDir {
						score += 40
					}

					_ = nameArena
					localTotal++

					cand := rawCandidate{volIdx: rng.volIdx, nodeIdx: i, score: score}
					if useTopKHeap {
						if len(minH) < keepCap {
							heap.Push(&minH, cand)
						} else if minH[0].score < cand.score {
							minH[0] = cand
							heap.Fix(&minH, 0)
						}
					} else if len(list) < keepCap {
						list = append(list, cand)
					}
				}
			}

			if useTopKHeap {
				outs[wid] = workerOut{total: localTotal, cands: minH}
			} else {
				outs[wid] = workerOut{total: localTotal, cands: list}
			}
		}(w)
	}
	wg.Wait()

	if ctx != nil && ctx.Err() != nil {
		return SearchResponse{Elapsed: time.Since(start)}
	}

	totalMatches := 0
	var merged []rawCandidate
	if useTopKHeap {
		var finalHeap candidateMinHeap
		for _, o := range outs {
			totalMatches += o.total
			for _, cand := range o.cands {
				if len(finalHeap) < keepCap {
					heap.Push(&finalHeap, cand)
				} else if finalHeap[0].score < cand.score {
					finalHeap[0] = cand
					heap.Fix(&finalHeap, 0)
				}
			}
		}
		merged = finalHeap
	} else {
		for _, o := range outs {
			totalMatches += o.total
			if len(merged) < keepCap {
				rem := keepCap - len(merged)
				if rem > len(o.cands) {
					rem = len(o.cands)
				}
				merged = append(merged, o.cands[:rem]...)
			}
		}
	}

	// Resolve paths & final depth/frecency boost once per surviving result.
	results := make([]SearchResult, len(merged))
	for i, cand := range merged {
		vi := vols[cand.volIdx]
		nd := vi.Nodes[cand.nodeIdx]
		fullPath := vi.BuildPath(cand.nodeIdx)
		name := vi.nodeName(cand.nodeIdx)
		dir := filepath.Dir(fullPath)
		depth := strings.Count(fullPath, `\`)
		score := cand.score
		if bonus := 60 - depth*6; bonus > 0 {
			score += bonus
		}
		if len(frecCopy) > 0 {
			if cnt := frecCopy[strings.ToLower(fullPath)]; cnt > 0 {
				if cnt > 20 {
					cnt = 20
				}
				score += cnt * 80
			}
		}
		res := SearchResult{
			FullPath:  fullPath,
			Name:      name,
			Dir:       dir,
			Category:  nd.Category(),
			IsDir:     nd.IsDir(),
			Hidden:    nd.IsHidden(),
			Score:     score,
			VolumeIdx: cand.volIdx,
			NodeIdx:   cand.nodeIdx,
		}
		if metaLookup != nil {
			if m := metaLookup(fullPath); m.OK {
				res.Size = m.Size
				res.ModTime = m.ModTime
				res.MetaLoaded = true
			}
		}
		results[i] = res
	}

	sortResults(results, req.SortBy, req.SortDesc)
	return SearchResponse{
		Results:      results,
		TotalMatches: totalMatches,
		Elapsed:      time.Since(start),
	}
}

func sortResults(results []SearchResult, by SortField, desc bool) {
	slices.SortFunc(results, func(a, b SearchResult) int {
		var c int
		switch by {
		case SortName:
			c = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			if desc {
				c = -c
			}
		case SortPath:
			c = strings.Compare(strings.ToLower(a.FullPath), strings.ToLower(b.FullPath))
			if desc {
				c = -c
			}
		case SortSize:
			c = cmp.Compare(a.Size, b.Size)
			if desc {
				c = -c
			}
		case SortModTime:
			c = a.ModTime.Compare(b.ModTime)
			if desc {
				c = -c
			}
		default:
			// SortRelevance defaults descending regardless of SortDesc unless toggled.
			c = cmp.Compare(b.Score, a.Score)
			if c == 0 {
				c = cmp.Compare(len(a.FullPath), len(b.FullPath))
			}
			if c == 0 {
				c = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			}
			return c
		}
		if c == 0 {
			c = strings.Compare(strings.ToLower(a.FullPath), strings.ToLower(b.FullPath))
		}
		return c
	})
}
