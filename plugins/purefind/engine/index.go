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
	"unicode"
	"unicode/utf8"
	"unsafe"

	"pureutils/plugins/purefind/pinyin"
	"pureutils/plugins/purefind/usn"
)

const (
	defaultSearchLimit    = 50000
	maxMetaSortCandidates = 4000
	fileAttrDirectory     = 0x10
	fileAttrHidden        = 0x02
	fileAttrSystem        = 0x04

	dirtyBlockShift = 8
	dirtyBlockSize  = 1 << dirtyBlockShift // 256 base nodes per dirty bit
)

// volumeDelta stores incremental USN / watcher mutations in a compact heap
// layer so immutable mmap-backed base slices never need copy-on-write edits.
type volumeDelta struct {
	baseDeleted   map[uint32]struct{}
	baseOverrides map[uint32]Node
	dirtyBlocks   []uint64
	addedNodes    []Node
	addedFRN      map[uint64]uint32 // frn -> global node index (len(base.Nodes) + relAddedIdx)
	nameArena     []byte
	pinyinArena   []byte
}

func (d *volumeDelta) isBlockDirty(blockIdx uint32) bool {
	if d == nil {
		return false
	}
	w := int(blockIdx >> 6)
	if w >= len(d.dirtyBlocks) {
		return false
	}
	return d.dirtyBlocks[w]&(uint64(1)<<(uint(blockIdx)&63)) != 0
}

func (d *volumeDelta) markDirtyBlock(baseIdx uint32, baseLen int) {
	if baseLen <= 0 || int(baseIdx) >= baseLen {
		return
	}
	totalBlocks := (baseLen + dirtyBlockSize - 1) >> dirtyBlockShift
	wordsNeeded := (totalBlocks + 63) >> 6
	if cap(d.dirtyBlocks) < wordsNeeded {
		grown := make([]uint64, wordsNeeded)
		copy(grown, d.dirtyBlocks)
		d.dirtyBlocks = grown
	} else if len(d.dirtyBlocks) < wordsNeeded {
		d.dirtyBlocks = d.dirtyBlocks[:wordsNeeded]
	}
	blk := int(baseIdx >> dirtyBlockShift)
	d.dirtyBlocks[blk>>6] |= uint64(1) << (uint(blk) & 63)
}

func (d *volumeDelta) allocBytes(raw []byte) (off uint32, length uint16) {
	if len(raw) > maxNodeNameLen {
		raw = raw[:maxNodeNameLen]
	}
	off = uint32(len(d.nameArena))
	length = uint16(len(raw))
	d.nameArena = append(d.nameArena, raw...)
	return off, length
}

func (d *volumeDelta) allocPinyinBytes(raw []byte) (off uint32, length uint16) {
	if len(raw) > maxNodePinyinLen {
		raw = raw[:maxNodePinyinLen]
	}
	off = uint32(len(d.pinyinArena))
	length = uint16(len(raw))
	d.pinyinArena = append(d.pinyinArena, raw...)
	return off, length
}

func (d *volumeDelta) allocStrings(name string, enablePinyin bool) (nOff uint32, nLen uint16, pOff uint32, pLen uint16, hasPy bool) {
	name = clampUTF8(name, maxNodeNameLen)
	nOff = uint32(len(d.nameArena))
	nLen = uint16(len(name))
	d.nameArena = append(d.nameArena, name...)

	if enablePinyin {
		if full, init, ok := pinyin.Convert(name); ok {
			combined := clampUTF8(full+"\x00"+init, maxNodePinyinLen)
			pOff = uint32(len(d.pinyinArena))
			pLen = uint16(len(combined))
			d.pinyinArena = append(d.pinyinArena, combined...)
			hasPy = true
		}
	}
	return
}

func (d *volumeDelta) opsCount() int {
	if d == nil {
		return 0
	}
	return len(d.baseDeleted) + len(d.baseOverrides) + len(d.addedNodes)
}

func (d *volumeDelta) approxMemBytes() int64 {
	if d == nil {
		return 0
	}
	return int64(cap(d.addedNodes))*int64(unsafe.Sizeof(Node{})) +
		int64(cap(d.nameArena)+cap(d.pinyinArena)) +
		int64(cap(d.dirtyBlocks))*8 +
		int64(len(d.baseDeleted))*16 +
		int64(len(d.baseOverrides))*40 +
		int64(len(d.addedFRN))*24
}

func (d *volumeDelta) clone() *volumeDelta {
	if d == nil {
		return nil
	}
	cp := &volumeDelta{
		dirtyBlocks: slices.Clone(d.dirtyBlocks),
		addedNodes:  slices.Clone(d.addedNodes),
		nameArena:   slices.Clone(d.nameArena),
		pinyinArena: slices.Clone(d.pinyinArena),
	}
	if len(d.baseDeleted) > 0 {
		cp.baseDeleted = make(map[uint32]struct{}, len(d.baseDeleted))
		for k := range d.baseDeleted {
			cp.baseDeleted[k] = struct{}{}
		}
	}
	if len(d.baseOverrides) > 0 {
		cp.baseOverrides = make(map[uint32]Node, len(d.baseOverrides))
		for k, v := range d.baseOverrides {
			cp.baseOverrides[k] = v
		}
	}
	if len(d.addedFRN) > 0 {
		cp.addedFRN = make(map[uint64]uint32, len(d.addedFRN))
		for k, v := range d.addedFRN {
			cp.addedFRN[k] = v
		}
	}
	return cp
}

// VolumeIndex holds a single NTFS volume or user-mode root inside flat pointer-free slices.
// When mapped == true, Nodes/NameArena/PinyinArena alias read-only Windows VirtualAlloc mmap
// pages and incremental updates reside in delta until periodic merge/remap.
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
	PinyinArena []byte
	sortedEnd   int // Nodes[1:sortedEnd] sorted ascending by FileID

	mapped      bool
	region      *mmapRegion
	delta       *volumeDelta
	bulkFRN     map[uint64]uint32 // temporary FRN->idx map alive only during bulk ingest
	PendingPFRN []uint64          // temporary parent FRNs populated only during bulk ingest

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
		sortedEnd: 1,
	}
	// Node 0 is always the sentinel volume root.
	vi.Nodes = append(vi.Nodes, Node{
		FileID:    rootFRN,
		ParentIdx: nodeParentRoot,
		Meta:      packNodeMeta(0, 0, flagIsDir|flagIsRoot|encodeCategoryFlags(CatFolder)),
	})
	return vi
}

// IsMapped reports whether base Nodes/NameArena/PinyinArena are backed by a read-only OS mmap.
func (vi *VolumeIndex) IsMapped() bool {
	return vi != nil && vi.mapped && vi.region != nil
}

// MappedBytes returns the size of the OS-mapped read-only base tables in bytes.
func (vi *VolumeIndex) MappedBytes() int64 {
	if !vi.IsMapped() {
		return 0
	}
	return int64(len(vi.Nodes))*int64(unsafe.Sizeof(Node{})) + int64(len(vi.NameArena)+len(vi.PinyinArena))
}

// DeltaCount returns the number of uncommitted delta operations held in heap memory.
func (vi *VolumeIndex) DeltaCount() int {
	if vi == nil || vi.delta == nil {
		return 0
	}
	return vi.delta.opsCount()
}

// DeltaMemBytes returns the estimated Go heap bytes occupied by the incremental delta layer.
func (vi *VolumeIndex) DeltaMemBytes() int64 {
	if vi == nil || vi.delta == nil {
		return 0
	}
	return vi.delta.approxMemBytes()
}

func (vi *VolumeIndex) totalNodes() int {
	n := len(vi.Nodes)
	if vi.delta != nil {
		n += len(vi.delta.addedNodes)
	}
	return n
}

func (vi *VolumeIndex) ensureDelta() *volumeDelta {
	if vi.delta == nil {
		vi.delta = &volumeDelta{}
	}
	return vi.delta
}

// getNode resolves global node index idx across immutable base and incremental delta.
// All returned NameOff/PinyinOff indices belong exclusively to the returned nameArena/pyArena.
func (vi *VolumeIndex) getNode(idx uint32) (nd Node, nameArena, pyArena []byte, deleted, ok bool) {
	baseLen := uint32(len(vi.Nodes))
	if idx < baseLen {
		d := vi.delta
		if d != nil {
			if _, del := d.baseDeleted[idx]; del {
				if ov, hasOv := d.baseOverrides[idx]; hasOv {
					return ov, d.nameArena, d.pinyinArena, true, true
				}
				return vi.Nodes[idx], vi.NameArena, vi.PinyinArena, true, true
			}
			if ov, hasOv := d.baseOverrides[idx]; hasOv {
				return ov, d.nameArena, d.pinyinArena, ov.IsDeleted(), true
			}
		}
		nd = vi.Nodes[idx]
		return nd, vi.NameArena, vi.PinyinArena, nd.IsDeleted(), true
	}
	if vi.delta == nil {
		return Node{}, nil, nil, false, false
	}
	rel := idx - baseLen
	if int(rel) >= len(vi.delta.addedNodes) {
		return Node{}, nil, nil, false, false
	}
	nd = vi.delta.addedNodes[rel]
	return nd, vi.delta.nameArena, vi.delta.pinyinArena, nd.IsDeleted(), true
}

func clampUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// lowerToBuf folds raw UTF-8 bytes to lowercase into buf without heap allocations
// for pure-lowercase ASCII names or names fitting within buf.
func lowerToBuf(raw []byte, buf *[1024]byte) string {
	hasUpper := false
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b >= 0x80 {
			out := buf[:0]
			for len(raw) > 0 {
				if raw[0] < 0x80 {
					c := raw[0]
					if c >= 'A' && c <= 'Z' {
						c += 'a' - 'A'
					}
					if len(out) < len(buf) {
						out = append(out, c)
						raw = raw[1:]
						continue
					}
					return string(out) + strings.ToLower(string(raw))
				}
				r, sz := utf8.DecodeRune(raw)
				lr := unicode.ToLower(r)
				rLen := utf8.RuneLen(lr)
				if rLen < 0 {
					rLen = 3
				}
				if len(out)+rLen > len(buf) {
					return string(out) + strings.ToLower(string(raw))
				}
				out = utf8.AppendRune(out, lr)
				raw = raw[sz:]
			}
			return bytesToStringView(out)
		}
		if b >= 'A' && b <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return bytesToStringView(raw)
	}
	n := len(raw)
	if n > len(buf) {
		return strings.ToLower(string(raw))
	}
	dst := buf[:n]
	for i := 0; i < n; i++ {
		b := raw[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		dst[i] = b
	}
	return bytesToStringView(dst)
}

func appendLowerBytes(dst, raw []byte) []byte {
	hasUpperOrNonASCII := false
	for _, b := range raw {
		if (b >= 'A' && b <= 'Z') || b >= 0x80 {
			hasUpperOrNonASCII = true
			break
		}
	}
	if !hasUpperOrNonASCII {
		return append(dst, raw...)
	}
	for len(raw) > 0 {
		b := raw[0]
		if b < 0x80 {
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			dst = append(dst, b)
			raw = raw[1:]
			continue
		}
		r, sz := utf8.DecodeRune(raw)
		dst = utf8.AppendRune(dst, unicode.ToLower(r))
		raw = raw[sz:]
	}
	return dst
}

func (vi *VolumeIndex) findFRNSlot(frn uint64) (uint32, bool) {
	if frn == 0 {
		return 0, false
	}
	if vi.RootFRN != 0 && frn == vi.RootFRN {
		return 0, true
	}
	if vi.bulkFRN != nil {
		if idx, ok := vi.bulkFRN[frn]; ok && int(idx) < len(vi.Nodes) {
			return idx, true
		}
		return 0, false
	}
	if vi.delta != nil && len(vi.delta.addedFRN) > 0 {
		if idx, ok := vi.delta.addedFRN[frn]; ok && int(idx) < vi.totalNodes() {
			return idx, true
		}
	}
	end := vi.sortedEnd
	if end > len(vi.Nodes) {
		end = len(vi.Nodes)
	}
	if end > 1 {
		s := vi.Nodes[1:end]
		pos, found := slices.BinarySearchFunc(s, frn, func(nd Node, target uint64) int {
			return cmp.Compare(nd.FileID, target)
		})
		if found {
			return uint32(1 + pos), true
		}
	}
	return 0, false
}

// FindByFRN returns the node index of the live entry matching frn, if present.
func (vi *VolumeIndex) FindByFRN(frn uint64) (uint32, bool) {
	idx, ok := vi.findFRNSlot(frn)
	if !ok {
		return 0, false
	}
	_, _, _, deleted, exists := vi.getNode(idx)
	if !exists || deleted {
		return 0, false
	}
	return idx, true
}

func (vi *VolumeIndex) allocBulkStrings(name string, enablePinyin bool) (nOff uint32, nLen uint16, pOff uint32, pLen uint16, hasPy bool) {
	name = clampUTF8(name, maxNodeNameLen)

	nOff = uint32(len(vi.NameArena))
	nLen = uint16(len(name))
	vi.NameArena = append(vi.NameArena, name...)

	if enablePinyin {
		if full, init, ok := pinyin.Convert(name); ok {
			combined := clampUTF8(full+"\x00"+init, maxNodePinyinLen)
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
	if vi.bulkFRN == nil {
		est := len(vi.Nodes) + len(recs)
		if est < 1024 {
			est = 1024
		}
		vi.bulkFRN = make(map[uint64]uint32, est)
		if vi.RootFRN != 0 {
			vi.bulkFRN[vi.RootFRN] = 0
		}
		for i := 1; i < len(vi.Nodes); i++ {
			nd := vi.Nodes[i]
			if nd.FileID != 0 && !nd.IsDeleted() {
				vi.bulkFRN[nd.FileID] = uint32(i)
			}
		}
	}
	for _, r := range recs {
		if r.Name == "" || r.FRN == vi.RootFRN || r.Name == "." || r.Name == ".." {
			continue
		}
		if r.FRN != 0 && r.FRN == r.ParentFRN {
			continue
		}
		if _, exists := vi.bulkFRN[r.FRN]; exists {
			continue
		}
		nOff, nLen, pOff, pLen, hasPy := vi.allocBulkStrings(r.Name, enablePinyin)
		flags, isDir := makeFlags(r.Name, r.Attrs, hasPy)
		idx := uint32(len(vi.Nodes))
		vi.Nodes = append(vi.Nodes, Node{
			FileID:    r.FRN,
			ParentIdx: nodeParentUnresolved,
			NameOff:   nOff,
			PinyinOff: pOff,
			Meta:      packNodeMeta(nLen, pLen, flags),
		})
		vi.PendingPFRN = append(vi.PendingPFRN, r.ParentFRN)
		vi.bulkFRN[r.FRN] = idx
		if isDir {
			vi.DirCount++
		} else {
			vi.FileCount++
		}
	}
}

// FinishBulkLoad resolves all ParentIdx links in O(N), prunes unreachable orphan subtrees
// and excluded directory names, releases temporary staging maps, and compacts into sorted order.
func (vi *VolumeIndex) FinishBulkLoad(excludeNames map[string]struct{}) {
	n := len(vi.Nodes)
	if n <= 1 {
		vi.PendingPFRN = nil
		vi.bulkFRN = nil
		vi.sortedEnd = n
		return
	}
	const fallbackRoot48 uint64 = 0x0000000000000005

	frnLookup := vi.bulkFRN
	if frnLookup == nil {
		frnLookup = make(map[uint64]uint32, n)
		if vi.RootFRN != 0 {
			frnLookup[vi.RootFRN] = 0
		}
		for i := 1; i < n; i++ {
			nd := vi.Nodes[i]
			if nd.FileID != 0 && !nd.IsDeleted() {
				frnLookup[nd.FileID] = uint32(i)
			}
		}
	}

	for i := 1; i < n; i++ {
		if len(vi.PendingPFRN) <= i {
			break
		}
		pfrn := vi.PendingPFRN[i]
		if pfrn == vi.RootFRN || (vi.IsNTFS && (pfrn&0x0000FFFFFFFFFFFF) == fallbackRoot48) {
			vi.Nodes[i].ParentIdx = 0
			continue
		}
		if pIdx, ok := frnLookup[pfrn]; ok && pIdx != uint32(i) {
			vi.Nodes[i].ParentIdx = pIdx
		} else {
			vi.Nodes[i].ParentIdx = nodeParentUnresolved
		}
	}
	vi.PendingPFRN = nil
	vi.bulkFRN = nil
	frnLookup = nil

	// Check reachability to root (Node 0) and excluded subtree ancestors.
	// state: 0=unknown, 1=visiting, 2=valid, 3=pruned
	state := make([]uint8, n)
	state[0] = 2
	chain := make([]uint32, 0, 32)
	var lowerBuf [1024]byte

	isExcludedNode := func(idx uint32) bool {
		if len(excludeNames) == 0 || !vi.Nodes[idx].IsDir() {
			return false
		}
		nd := vi.Nodes[idx]
		ln := lowerToBuf(sliceBytes(vi.NameArena, nd.NameOff, nd.NameLen()), &lowerBuf)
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
			vi.Nodes[i].OrFlags(flagDeleted)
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
	vi.Compact()
}

// ApplyUSNEvents incrementally updates VolumeIndex from USN events via the delta
// layer without ever mutating read-only/mapped base slices, and advances NextUsn.
func (vi *VolumeIndex) ApplyUSNEvents(evs []usn.USNEvent, enablePinyin bool, excludeNames map[string]struct{}) {
	baseLen := uint32(len(vi.Nodes))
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

		if (ev.Attrs&fileAttrDirectory != 0) && excludeNames != nil {
			lower := strings.ToLower(ev.Name)
			if _, excluded := excludeNames[lower]; excluded {
				vi.markDeletedFRN(ev.FRN)
				continue
			}
		}

		pIdx, hasParent := vi.resolveParentFRN(ev.ParentFRN)
		if !hasParent {
			continue
		}

		if idx, exists := vi.findFRNSlot(ev.FRN); exists {
			cur, nArena, pyArena, deleted, ok := vi.getNode(idx)
			if !ok {
				continue
			}
			d := vi.ensureDelta()

			if deleted {
				if cur.IsRoot() {
					continue
				}
				nOff, nLen, pOff, pLen, hasPy := d.allocStrings(ev.Name, enablePinyin)
				flags, isDir := makeFlags(ev.Name, ev.Attrs, hasPy)
				revived := Node{
					FileID:    ev.FRN,
					ParentIdx: pIdx,
					NameOff:   nOff,
					PinyinOff: pOff,
					Meta:      packNodeMeta(nLen, pLen, flags),
				}
				if idx < baseLen {
					if d.baseDeleted != nil {
						delete(d.baseDeleted, idx)
					}
					if d.baseOverrides == nil {
						d.baseOverrides = make(map[uint32]Node, 32)
					}
					d.baseOverrides[idx] = revived
					d.markDirtyBlock(idx, int(baseLen))
				} else {
					d.addedNodes[idx-baseLen] = revived
				}
				if vi.DeletedCount > 0 {
					vi.DeletedCount--
				}
				if isDir {
					vi.DirCount++
				} else {
					vi.FileCount++
				}
				continue
			}

			wasDir := cur.IsDir()
			curNameBytes := sliceBytes(nArena, cur.NameOff, cur.NameLen())
			nameChanged := string(curNameBytes) != ev.Name
			targetParent := cur.ParentIdx
			if pIdx != idx {
				targetParent = pIdx
			}

			if idx < baseLen {
				var next Node
				var isDir bool
				if nameChanged {
					nOff, nLen, pOff, pLen, hasPy := d.allocStrings(ev.Name, enablePinyin)
					var flags uint16
					flags, isDir = makeFlags(ev.Name, ev.Attrs, hasPy)
					next = Node{
						FileID:    ev.FRN,
						ParentIdx: targetParent,
						NameOff:   nOff,
						PinyinOff: pOff,
						Meta:      packNodeMeta(nLen, pLen, flags),
					}
				} else {
					var flags uint16
					flags, isDir = makeFlags(ev.Name, ev.Attrs, cur.HasPinyin())
					if targetParent == cur.ParentIdx && flags == cur.Flags() {
						continue
					}
					_, hasOv := d.baseOverrides[idx]
					nOff, nLen := cur.NameOff, cur.NameLen()
					pOff, pLen := cur.PinyinOff, cur.PinyinLen()
					if !hasOv {
						nOff, nLen = d.allocBytes(curNameBytes)
						if cur.HasPinyin() && pLen > 0 {
							pOff, pLen = d.allocPinyinBytes(sliceBytes(pyArena, cur.PinyinOff, pLen))
						} else {
							pOff, pLen = 0, 0
						}
					}
					next = Node{
						FileID:    cur.FileID,
						ParentIdx: targetParent,
						NameOff:   nOff,
						PinyinOff: pOff,
						Meta:      packNodeMeta(nLen, pLen, flags),
					}
				}
				if d.baseOverrides == nil {
					d.baseOverrides = make(map[uint32]Node, 32)
				}
				d.baseOverrides[idx] = next
				d.markDirtyBlock(idx, int(baseLen))
				vi.adjustDirFileCounts(wasDir, isDir)
				continue
			}

			// Mutate entry already inside delta.addedNodes in place.
			rel := idx - baseLen
			next := cur
			next.ParentIdx = targetParent
			var isDir bool
			if nameChanged {
				nOff, nLen, pOff, pLen, hasPy := d.allocStrings(ev.Name, enablePinyin)
				var flags uint16
				flags, isDir = makeFlags(ev.Name, ev.Attrs, hasPy)
				next.NameOff = nOff
				next.PinyinOff = pOff
				next.Meta = packNodeMeta(nLen, pLen, flags)
			} else {
				var flags uint16
				flags, isDir = makeFlags(ev.Name, ev.Attrs, cur.HasPinyin())
				next.SetFlags(flags)
			}
			d.addedNodes[rel] = next
			vi.adjustDirFileCounts(wasDir, isDir)
			continue
		}

		// New node creation appended into delta layer.
		d := vi.ensureDelta()
		nOff, nLen, pOff, pLen, hasPy := d.allocStrings(ev.Name, enablePinyin)
		flags, isDir := makeFlags(ev.Name, ev.Attrs, hasPy)
		idx := baseLen + uint32(len(d.addedNodes))
		d.addedNodes = append(d.addedNodes, Node{
			FileID:    ev.FRN,
			ParentIdx: pIdx,
			NameOff:   nOff,
			PinyinOff: pOff,
			Meta:      packNodeMeta(nLen, pLen, flags),
		})
		if d.addedFRN == nil {
			d.addedFRN = make(map[uint64]uint32, 32)
		}
		d.addedFRN[ev.FRN] = idx
		if isDir {
			vi.DirCount++
		} else {
			vi.FileCount++
		}
	}

	// Mapped volumes defer merging until Manager's periodic quiet SaveAndRemap so
	// they do not materialize 50+ MB heap arenas on every incremental USN batch.
	if !vi.mapped {
		total := vi.totalNodes()
		if (vi.DeletedCount > 1024 && vi.DeletedCount*6 > total) || (vi.delta != nil && vi.delta.opsCount() > 4096) {
			vi.Compact()
		}
	}
}

func (vi *VolumeIndex) adjustDirFileCounts(wasDir, isDir bool) {
	if wasDir == isDir {
		return
	}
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

func (vi *VolumeIndex) resolveParentFRN(pfrn uint64) (uint32, bool) {
	if pfrn == vi.RootFRN || (vi.IsNTFS && (pfrn&0x0000FFFFFFFFFFFF) == 5) {
		return 0, true
	}
	return vi.FindByFRN(pfrn)
}

func (vi *VolumeIndex) markDeletedFRN(frn uint64) {
	idx, ok := vi.findFRNSlot(frn)
	if !ok {
		return
	}
	cur, _, _, deleted, exists := vi.getNode(idx)
	if !exists || deleted || cur.IsRoot() {
		return
	}
	if cur.IsDir() {
		if vi.DirCount > 0 {
			vi.DirCount--
		}
	} else if vi.FileCount > 0 {
		vi.FileCount--
	}

	d := vi.ensureDelta()
	baseLen := uint32(len(vi.Nodes))
	if idx < baseLen {
		if d.baseOverrides != nil {
			delete(d.baseOverrides, idx)
		}
		if d.baseDeleted == nil {
			d.baseDeleted = make(map[uint32]struct{}, 32)
		}
		d.baseDeleted[idx] = struct{}{}
		d.markDirtyBlock(idx, int(baseLen))
	} else {
		rel := idx - baseLen
		d.addedNodes[rel].OrFlags(flagDeleted)
	}
	vi.DeletedCount++
}

// Compact merges live base nodes (applying delta tombstones and overrides) plus live
// delta additions into freshly sorted heap slices, detaching any active mmap region.
func (vi *VolumeIndex) Compact() {
	baseLen := uint32(len(vi.Nodes))
	addedLen := 0
	if vi.delta != nil {
		addedLen = len(vi.delta.addedNodes)
	}
	total := int(baseLen) + addedLen

	if total <= 1 {
		if vi.region != nil {
			vi.region.Release()
			vi.region = nil
		}
		vi.mapped = false
		vi.NameArena = nil
		vi.PinyinArena = nil
		vi.sortedEnd = len(vi.Nodes)
		vi.delta = nil
		vi.bulkFRN = nil
		vi.DeletedCount = 0
		return
	}

	// Compute root-reachability across base + delta so descendants of deleted or
	// excluded directories are pruned cleanly instead of being re-parented to root.
	state := make([]uint8, total)
	state[0] = 2
	chain := make([]uint32, 0, 32)
	for i := 1; i < total; i++ {
		if state[i] != 0 {
			continue
		}
		chain = chain[:0]
		cur := uint32(i)
		verdict := uint8(3)
		for len(chain) < 96 {
			if int(cur) >= total {
				verdict = 3
				break
			}
			if state[cur] == 2 {
				verdict = 2
				break
			}
			if state[cur] == 3 || state[cur] == 1 {
				verdict = 3
				break
			}
			nd, _, _, deleted, ok := vi.getNode(cur)
			if !ok || deleted || nd.ParentIdx == nodeParentUnresolved {
				verdict = 3
				break
			}
			state[cur] = 1
			chain = append(chain, cur)
			if nd.IsRoot() || nd.ParentIdx == nodeParentRoot {
				verdict = 2
				break
			}
			cur = nd.ParentIdx
		}
		for _, c := range chain {
			state[c] = verdict
		}
	}

	capHint := total - vi.DeletedCount
	if capHint < 1 {
		capHint = 1
	}
	liveIdx := make([]uint32, 0, capHint)
	var totalName, totalPinyin int

	for i := 1; i < total; i++ {
		if state[i] != 2 {
			continue
		}
		nd, _, _, deleted, ok := vi.getNode(uint32(i))
		if !ok || deleted {
			continue
		}
		liveIdx = append(liveIdx, uint32(i))
		totalName += int(nd.NameLen())
		totalPinyin += int(nd.PinyinLen())
	}

	fileIDOf := func(globalIdx uint32) uint64 {
		if globalIdx < baseLen {
			if vi.delta != nil && vi.delta.baseOverrides != nil {
				if ov, ok := vi.delta.baseOverrides[globalIdx]; ok {
					return ov.FileID
				}
			}
			return vi.Nodes[globalIdx].FileID
		}
		return vi.delta.addedNodes[globalIdx-baseLen].FileID
	}

	slices.SortFunc(liveIdx, func(a, b uint32) int {
		if c := cmp.Compare(fileIDOf(a), fileIDOf(b)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})

	oldToNew := make([]uint32, total)
	for i := range oldToNew {
		oldToNew[i] = nodeParentUnresolved
	}
	oldToNew[0] = 0

	rootNd, rootNameArena, rootPyArena, _, _ := vi.getNode(0)
	newNodes := make([]Node, 1, 1+len(liveIdx))
	var newName []byte
	if totalName+int(rootNd.NameLen()) > 0 {
		newName = make([]byte, 0, totalName+int(rootNd.NameLen()))
	}
	var newPinyin []byte
	if totalPinyin+int(rootNd.PinyinLen()) > 0 {
		newPinyin = make([]byte, 0, totalPinyin+int(rootNd.PinyinLen()))
	}

	if rn := sliceBytes(rootNameArena, rootNd.NameOff, rootNd.NameLen()); len(rn) > 0 {
		rootNd.NameOff = uint32(len(newName))
		newName = append(newName, rn...)
	} else {
		rootNd.NameOff = 0
	}
	if rp := sliceBytes(rootPyArena, rootNd.PinyinOff, rootNd.PinyinLen()); len(rp) > 0 {
		rootNd.PinyinOff = uint32(len(newPinyin))
		newPinyin = append(newPinyin, rp...)
	} else {
		rootNd.PinyinOff = 0
	}
	newNodes[0] = rootNd

	files, dirs := 0, 0
	for _, oldIdx := range liveIdx {
		nd, nArena, pArena, _, _ := vi.getNode(oldIdx)
		newIdx := uint32(len(newNodes))
		oldToNew[oldIdx] = newIdx

		nStr := sliceBytes(nArena, nd.NameOff, nd.NameLen())
		pStr := sliceBytes(pArena, nd.PinyinOff, nd.PinyinLen())

		nd.NameOff = uint32(len(newName))
		newName = append(newName, nStr...)
		nd.PinyinOff = uint32(len(newPinyin))
		newPinyin = append(newPinyin, pStr...)
		nd.Meta = packNodeMeta(uint16(len(nStr)), uint16(len(pStr)), nd.Flags())

		newNodes = append(newNodes, nd)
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

	if vi.region != nil {
		vi.region.Release()
		vi.region = nil
	}
	vi.mapped = false
	vi.Nodes = newNodes
	vi.NameArena = newName
	vi.PinyinArena = newPinyin
	vi.sortedEnd = len(newNodes)
	vi.delta = nil
	vi.bulkFRN = nil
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
	nd, nArena, _, _, ok := vi.getNode(idx)
	if !ok {
		return ""
	}
	return string(sliceBytes(nArena, nd.NameOff, nd.NameLen()))
}

func (vi *VolumeIndex) nodeLower(idx uint32) string {
	return strings.ToLower(vi.nodeName(idx))
}

// hasDeletedAncestor reports whether node idx is disconnected from root (e.g., its parent
// directory was deleted in delta before the next Compact/SaveAndRemap pass).
func (vi *VolumeIndex) hasDeletedAncestor(idx uint32) bool {
	if idx == 0 {
		return false
	}
	total := vi.totalNodes()
	cur := idx
	for depth := 0; depth < 96 && cur != 0; depth++ {
		if int(cur) >= total {
			return true
		}
		nd, _, _, deleted, ok := vi.getNode(cur)
		if !ok || deleted || nd.ParentIdx == nodeParentUnresolved {
			return true
		}
		if nd.IsRoot() || nd.ParentIdx == nodeParentRoot {
			return false
		}
		cur = nd.ParentIdx
	}
	return cur != 0
}

// BuildPath reconstructs the full Windows path for node idx on demand.
func (vi *VolumeIndex) BuildPath(idx uint32) string {
	if idx == 0 || int(idx) >= vi.totalNodes() {
		return vi.RootPath
	}
	var parts [64]string
	nParts := 0
	cur := idx
	total := vi.totalNodes()
	for cur != 0 && int(cur) < total && nParts < len(parts) {
		nd, nArena, _, _, ok := vi.getNode(cur)
		if !ok || nd.IsRoot() || nd.ParentIdx == nodeParentRoot || nd.ParentIdx == nodeParentUnresolved {
			break
		}
		parts[nParts] = string(sliceBytes(nArena, nd.NameOff, nd.NameLen()))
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

func (vi *VolumeIndex) buildLowerPath(idx uint32, rootLower string, scratch *[64][]byte, pathBuf *[]byte) string {
	nParts := 0
	cur := idx
	total := vi.totalNodes()
	for cur != 0 && int(cur) < total && nParts < len(scratch) {
		nd, nArena, _, _, ok := vi.getNode(cur)
		if !ok || nd.IsRoot() || nd.ParentIdx == nodeParentRoot || nd.ParentIdx == nodeParentUnresolved {
			break
		}
		scratch[nParts] = sliceBytes(nArena, nd.NameOff, nd.NameLen())
		nParts++
		cur = nd.ParentIdx
	}
	needSep := len(rootLower) > 0 && rootLower[len(rootLower)-1] != '\\' && rootLower[len(rootLower)-1] != '/'
	buf := (*pathBuf)[:0]
	buf = append(buf, rootLower...)
	if needSep && nParts > 0 {
		buf = append(buf, '\\')
	}
	for i := nParts - 1; i >= 0; i-- {
		buf = appendLowerBytes(buf, scratch[i])
		if i > 0 {
			buf = append(buf, '\\')
		}
	}
	*pathBuf = buf
	return bytesToStringView(buf)
}

// ApproxMemBytes returns private Go-heap memory consumed by vi (excluding OS mmap base pages).
func (vi *VolumeIndex) ApproxMemBytes() int64 {
	var baseBytes int64
	if !vi.IsMapped() {
		baseBytes = int64(cap(vi.Nodes))*int64(unsafe.Sizeof(Node{})) +
			int64(cap(vi.NameArena)+cap(vi.PinyinArena))
	}
	return baseBytes +
		vi.DeltaMemBytes() +
		int64(len(vi.bulkFRN))*24 +
		int64(cap(vi.PendingPFRN))*8
}

// Index is a thread-safe collection of VolumeIndex shards plus Frecency usage boosts.
type Index struct {
	mu       sync.RWMutex
	volumes  []*VolumeIndex
	frecency map[string]int
	volSeq   uint64
}

// NewIndex initializes an empty in-memory search index.
func NewIndex() *Index {
	return &Index{
		frecency: make(map[string]int),
	}
}

func retainVolumes(vols []*VolumeIndex) {
	for _, vi := range vols {
		if vi != nil && vi.region != nil {
			vi.region.Retain()
		}
	}
}

func releaseVolumes(vols []*VolumeIndex) {
	for _, vi := range vols {
		if vi != nil && vi.region != nil {
			vi.region.Release()
		}
	}
}

// Close detaches all active volumes and unmaps any OS file views immediately.
func (ix *Index) Close() {
	if ix == nil {
		return
	}
	ix.mu.Lock()
	old := ix.volumes
	ix.volumes = nil
	ix.volSeq++
	ix.mu.Unlock()
	releaseVolumes(old)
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

// SetVolumes replaces all volumes atomically, retaining incoming mapped regions before releasing old ones.
func (ix *Index) SetVolumes(vols []*VolumeIndex) {
	retainVolumes(vols)
	ix.mu.Lock()
	old := ix.volumes
	ix.volumes = vols
	ix.volSeq++
	ix.mu.Unlock()
	releaseVolumes(old)
}

// ReplaceFallbackVolumes swaps non-NTFS fallback roots while preserving existing NTFS shards when keepNTFS is true.
func (ix *Index) ReplaceFallbackVolumes(keepNTFS bool, fallbackVols []*VolumeIndex) {
	retainVolumes(fallbackVols)
	ix.mu.Lock()
	var combined []*VolumeIndex
	var dropped []*VolumeIndex
	for _, ev := range ix.volumes {
		if keepNTFS && ev.IsNTFS {
			combined = append(combined, ev)
		} else {
			dropped = append(dropped, ev)
		}
	}
	combined = append(combined, fallbackVols...)
	ix.volumes = combined
	ix.volSeq++
	ix.mu.Unlock()
	releaseVolumes(dropped)
}

// UpsertVolume replaces a matching volume (by NTFS Letter+Serial or RootPath) or appends it.
func (ix *Index) UpsertVolume(v *VolumeIndex) {
	if v != nil && v.region != nil {
		v.region.Retain()
	}
	ix.mu.Lock()
	var dropped *VolumeIndex
	replaced := false
	for i, existing := range ix.volumes {
		if (v.IsNTFS && existing.IsNTFS && existing.Letter == v.Letter) ||
			strings.EqualFold(filepath.Clean(existing.RootPath), filepath.Clean(v.RootPath)) {
			dropped = existing
			ix.volumes[i] = v
			replaced = true
			break
		}
	}
	if !replaced {
		ix.volumes = append(ix.volumes, v)
	}
	ix.volSeq++
	ix.mu.Unlock()
	if dropped != nil && dropped != v && dropped.region != nil {
		dropped.region.Release()
	}
}

// MutateVolume acquires a write lock on the volume matching letter (or rootPath) and runs fn.
func (ix *Index) MutateVolume(letter byte, rootPath string, fn func(*VolumeIndex)) bool {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, vi := range ix.volumes {
		if (letter != 0 && vi.IsNTFS && vi.Letter == letter) ||
			(rootPath != "" && strings.EqualFold(filepath.Clean(vi.RootPath), filepath.Clean(rootPath))) {
			fn(vi)
			ix.volSeq++
			return true
		}
	}
	return false
}

// MappingStats summarizes OS-mapped read-only bytes and pending heap delta counts across active volumes.
func (ix *Index) MappingStats() (mappedBytes int64, deltaNodes int, deltaBytes int64) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	for _, vi := range ix.volumes {
		mappedBytes += vi.MappedBytes()
		deltaNodes += vi.DeltaCount()
		deltaBytes += vi.DeltaMemBytes()
	}
	return mappedBytes, deltaNodes, deltaBytes
}

// SnapshotStats returns aggregate file/folder counts, private heap memory estimate, and per-volume stats.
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
	isDir   bool
	sortKey string // lowercase name or ext when using SortName/SortExt top-K
	nameKey string // lowercase name tie-breaker for SortExt top-K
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

// candCompare ranks a vs b according to SortName / SortExt ascending/descending rules.
// Returns < 0 when a should appear before b in the final sorted output.
func candCompare(a, b rawCandidate, by SortField, desc bool) int {
	var c int
	if a.isDir != b.isDir {
		if a.isDir {
			c = -1
		} else {
			c = 1
		}
	} else {
		c = strings.Compare(a.sortKey, b.sortKey)
		if c == 0 && by == SortExt {
			c = strings.Compare(a.nameKey, b.nameKey)
		}
	}
	if desc {
		c = -c
	}
	if c == 0 {
		c = cmp.Compare(a.volIdx, b.volIdx)
	}
	if c == 0 {
		c = cmp.Compare(a.nodeIdx, b.nodeIdx)
	}
	return c
}

// candidateWorstHeap puts the WORST surviving candidate at index 0 so we can evict it in O(log K).
type candidateWorstHeap struct {
	items []rawCandidate
	by    SortField
	desc  bool
}

func (h candidateWorstHeap) Len() int { return len(h.items) }
func (h candidateWorstHeap) Less(i, j int) bool {
	return candCompare(h.items[i], h.items[j], h.by, h.desc) > 0
}
func (h candidateWorstHeap) Swap(i, j int) { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *candidateWorstHeap) Push(x any)   { h.items = append(h.items, x.(rawCandidate)) }
func (h *candidateWorstHeap) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	h.items = old[:n-1]
	return item
}

func lowerExtOf(lowerName string) string {
	dot := strings.LastIndexByte(lowerName, '.')
	if dot <= 0 || dot == len(lowerName)-1 {
		return ""
	}
	return lowerName[dot+1:]
}

// Search queries all indexed volumes in parallel and returns ranked/sorted results.
// ix.mu.RLock protects base mmap views and delta layers across all node/string lookups
// and releases before disk metaLookup and sorting.
func (ix *Index) Search(ctx context.Context, req SearchRequest, enablePinyin bool, metaLookup func(string) FileMeta) SearchResponse {
	start := time.Now()
	pq := ParseQueryWithOptions(req.Query, QueryOptions{
		MatchCase:      req.MatchCase,
		MatchWholeWord: req.MatchWholeWord,
		MatchPath:      req.MatchPath,
		UseRegex:       req.UseRegex,
	})
	if pq.Err != "" {
		return SearchResponse{Elapsed: time.Since(start), QueryError: pq.Err}
	}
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

	if len(vols) == 0 {
		ix.mu.RUnlock()
		return SearchResponse{Elapsed: time.Since(start)}
	}

	rootLowers := make([]string, len(vols))
	for i, vi := range vols {
		rootLowers[i] = strings.ToLower(vi.RootPath)
	}

	type workRange struct {
		volIdx  int
		isDelta bool
		start   uint32
		end     uint32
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
			ranges = append(ranges, workRange{volIdx: viIdx, isDelta: false, start: s, end: e})
		}
		if vi.delta != nil && len(vi.delta.addedNodes) > 0 {
			an := uint32(len(vi.delta.addedNodes))
			for s := uint32(0); s < an; s += chunkSize {
				e := s + chunkSize
				if e > an {
					e = an
				}
				ranges = append(ranges, workRange{volIdx: viIdx, isDelta: true, start: s, end: e})
			}
		}
	}
	if len(ranges) == 0 {
		ix.mu.RUnlock()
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

	useTopKHeap := req.SortBy == SortRelevance
	useLexTopK := req.SortBy == SortName || req.SortBy == SortExt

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
			var lowerBuf [1024]byte
			var pathBuf []byte
			var minH candidateMinHeap
			lexH := candidateWorstHeap{by: req.SortBy, desc: req.SortDesc}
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
				rootLower := rootLowers[rng.volIdx]
				nodes := vi.Nodes
				baseLen := uint32(len(nodes))
				nameArena := vi.NameArena
				pinyinArena := vi.PinyinArena
				d := vi.delta

				evalNode := func(globalIdx uint32, nd Node, nArena, pArena []byte) {
					flags := nd.Flags()
					if flags&flagDeleted != 0 || flags&flagIsRoot != 0 {
						return
					}
					if !req.ShowHidden && flags&flagHidden != 0 {
						return
					}
					isDir := flags&flagIsDir != 0
					if pq.WantFolders && !isDir {
						return
					}
					if pq.WantFiles && isDir {
						return
					}
					if req.Category != CatAll && nd.Category() != req.Category {
						return
					}

					nameBytes := sliceBytes(nArena, nd.NameOff, nd.NameLen())
					lowerName := lowerToBuf(nameBytes, &lowerBuf)
					rawName := lowerName
					if pq.NeedRawCase {
						rawName = bytesToStringView(nameBytes)
					}
					var pyCombined string
					if enablePinyin && flags&flagHasPinyin != 0 {
						pyCombined = bytesToStringView(sliceBytes(pArena, nd.PinyinOff, nd.PinyinLen()))
					}

					score, ok := pq.MatchNameTermsWithRaw(rawName, lowerName, pyCombined, enablePinyin)
					if !ok {
						return
					}
					if pq.NeedFullPath {
						lPath := vi.buildLowerPath(globalIdx, rootLower, &scratch, &pathBuf)
						rPath := lPath
						if pq.NeedRawCase {
							rPath = vi.BuildPath(globalIdx)
						}
						ps, pok := pq.MatchPathTermsWithRaw(rPath, lPath, rawName, lowerName, pyCombined, enablePinyin)
						if !pok {
							return
						}
						score += ps
					}

					if nd.Category() == CatApp {
						score += 60
					} else if isDir {
						score += 40
					}

					localTotal++

					cand := rawCandidate{volIdx: rng.volIdx, nodeIdx: globalIdx, score: score, isDir: isDir}
					if useTopKHeap {
						if len(minH) < keepCap {
							heap.Push(&minH, cand)
						} else if minH[0].score < cand.score {
							minH[0] = cand
							heap.Fix(&minH, 0)
						}
					} else if useLexTopK {
						if req.SortBy == SortName {
							cand.sortKey = lowerName
						} else {
							if !isDir {
								cand.sortKey = lowerExtOf(lowerName)
							}
							cand.nameKey = lowerName
						}
						if len(lexH.items) < keepCap {
							cand.sortKey = strings.Clone(cand.sortKey)
							if req.SortBy == SortExt {
								cand.nameKey = strings.Clone(cand.nameKey)
							}
							heap.Push(&lexH, cand)
						} else if candCompare(cand, lexH.items[0], req.SortBy, req.SortDesc) < 0 {
							cand.sortKey = strings.Clone(cand.sortKey)
							if req.SortBy == SortExt {
								cand.nameKey = strings.Clone(cand.nameKey)
							}
							lexH.items[0] = cand
							heap.Fix(&lexH, 0)
						}
					} else if len(list) < keepCap {
						list = append(list, cand)
					}
				}

				if rng.isDelta {
					added := d.addedNodes
					dName := d.nameArena
					dPy := d.pinyinArena
					for rel := rng.start; rel < rng.end; rel++ {
						if rel&4095 == 0 && ctx != nil && ctx.Err() != nil {
							break
						}
						evalNode(baseLen+rel, added[rel], dName, dPy)
					}
					continue
				}

				for i := rng.start; i < rng.end; {
					if i&4095 == 0 && ctx != nil && ctx.Err() != nil {
						break
					}
					blk := i >> dirtyBlockShift
					blkEnd := (blk + 1) << dirtyBlockShift
					if blkEnd > rng.end {
						blkEnd = rng.end
					}
					if !d.isBlockDirty(blk) {
						for ; i < blkEnd; i++ {
							if i&4095 == 0 && ctx != nil && ctx.Err() != nil {
								break
							}
							evalNode(i, nodes[i], nameArena, pinyinArena)
						}
						continue
					}
					for ; i < blkEnd; i++ {
						if i&4095 == 0 && ctx != nil && ctx.Err() != nil {
							break
						}
						if _, del := d.baseDeleted[i]; del {
							continue
						}
						if ov, hasOv := d.baseOverrides[i]; hasOv {
							evalNode(i, ov, d.nameArena, d.pinyinArena)
						} else {
							evalNode(i, nodes[i], nameArena, pinyinArena)
						}
					}
				}
			}

			if useTopKHeap {
				outs[wid] = workerOut{total: localTotal, cands: minH}
			} else if useLexTopK {
				outs[wid] = workerOut{total: localTotal, cands: lexH.items}
			} else {
				outs[wid] = workerOut{total: localTotal, cands: list}
			}
		}(w)
	}
	wg.Wait()

	if ctx != nil && ctx.Err() != nil {
		ix.mu.RUnlock()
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
	} else if useLexTopK {
		finalH := candidateWorstHeap{by: req.SortBy, desc: req.SortDesc}
		for _, o := range outs {
			totalMatches += o.total
			for _, cand := range o.cands {
				if len(finalH.items) < keepCap {
					heap.Push(&finalH, cand)
				} else if candCompare(cand, finalH.items[0], req.SortBy, req.SortDesc) < 0 {
					finalH.items[0] = cand
					heap.Fix(&finalH, 0)
				}
			}
		}
		merged = finalH.items
	} else {
		for _, o := range outs {
			totalMatches += o.total
			merged = append(merged, o.cands...)
		}
		// Order deterministically by (volIdx, nodeIdx) before truncating to keepCap
		// so repeated refreshes never shuffle rows across worker races.
		slices.SortFunc(merged, func(a, b rawCandidate) int {
			if a.volIdx != b.volIdx {
				return cmp.Compare(a.volIdx, b.volIdx)
			}
			return cmp.Compare(a.nodeIdx, b.nodeIdx)
		})
		if len(merged) > keepCap {
			merged = merged[:keepCap]
		}
	}

	// Materialize surviving SearchResult strings while ix.mu.RLock keeps mapped regions alive.
	// Skip nodes whose parent directory was deleted in delta and deduplicate identical full paths.
	results := make([]SearchResult, 0, len(merged))
	seenPaths := make(map[string]struct{}, len(merged))
	for _, cand := range merged {
		vi := vols[cand.volIdx]
		if vi.DeletedCount > 0 && vi.hasDeletedAncestor(cand.nodeIdx) {
			if totalMatches > 0 {
				totalMatches--
			}
			continue
		}
		nd, _, _, deleted, ok := vi.getNode(cand.nodeIdx)
		if !ok || deleted {
			if totalMatches > 0 {
				totalMatches--
			}
			continue
		}
		fullPath := vi.BuildPath(cand.nodeIdx)
		lowerFull := strings.ToLower(fullPath)
		if _, dup := seenPaths[lowerFull]; dup {
			if totalMatches > 0 {
				totalMatches--
			}
			continue
		}
		seenPaths[lowerFull] = struct{}{}
		name := vi.nodeName(cand.nodeIdx)
		dir := filepath.Dir(fullPath)
		depth := strings.Count(fullPath, `\`)
		score := cand.score
		if bonus := 60 - depth*6; bonus > 0 {
			score += bonus
		}
		if len(frecCopy) > 0 {
			if cnt := frecCopy[lowerFull]; cnt > 0 {
				if cnt > 20 {
					cnt = 20
				}
				score += cnt * 80
			}
		}
		results = append(results, SearchResult{
			FullPath:  fullPath,
			Name:      name,
			Dir:       dir,
			Category:  nd.Category(),
			IsDir:     nd.IsDir(),
			Hidden:    nd.IsHidden(),
			Score:     score,
			VolumeIdx: cand.volIdx,
			NodeIdx:   cand.nodeIdx,
		})
	}
	ix.mu.RUnlock()

	if metaLookup != nil && len(results) > 0 {
		needSyncMeta := req.SortBy == SortSize || req.SortBy == SortModTime || pq.NeedsMeta()
		metaScanLen := len(results)
		if needSyncMeta && metaScanLen > maxMetaSortCandidates {
			metaScanLen = maxMetaSortCandidates
		}
		if metaScanLen <= 64 {
			for i := 0; i < metaScanLen; i++ {
				if ctx != nil && ctx.Err() != nil {
					break
				}
				if m := metaLookup(results[i].FullPath); m.OK {
					results[i].Size = m.Size
					results[i].ModTime = m.ModTime
					results[i].MetaLoaded = true
				}
			}
		} else {
			metaWorkers := runtime.GOMAXPROCS(0)
			if metaWorkers > 8 {
				metaWorkers = 8
			}
			if metaWorkers < 2 {
				metaWorkers = 2
			}
			var metaMu sync.Mutex
			nextIdx := 0
			var mwg sync.WaitGroup
			for w := 0; w < metaWorkers; w++ {
				mwg.Add(1)
				go func() {
					defer mwg.Done()
					for {
						if ctx != nil && ctx.Err() != nil {
							return
						}
						metaMu.Lock()
						startIdx := nextIdx
						endIdx := startIdx + 32
						if endIdx > metaScanLen {
							endIdx = metaScanLen
						}
						nextIdx = endIdx
						metaMu.Unlock()
						if startIdx >= endIdx {
							return
						}
						for i := startIdx; i < endIdx; i++ {
							if ctx != nil && ctx.Err() != nil {
								return
							}
							if m := metaLookup(results[i].FullPath); m.OK {
								results[i].Size = m.Size
								results[i].ModTime = m.ModTime
								results[i].MetaLoaded = true
							}
						}
					}
				}()
			}
			mwg.Wait()
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return SearchResponse{Elapsed: time.Since(start)}
	}

	if pq.NeedsMeta() {
		filtered := results[:0]
		for _, r := range results {
			m := FileMeta{Size: r.Size, ModTime: r.ModTime, IsDir: r.IsDir, OK: r.MetaLoaded}
			if pq.MatchMeta(m, r.IsDir) {
				filtered = append(filtered, r)
			}
		}
		results = filtered
		totalMatches = len(results)
	}

	sortResults(results, req.SortBy, req.SortDesc)
	return SearchResponse{
		Results:      results,
		TotalMatches: totalMatches,
		Elapsed:      time.Since(start),
	}
}

func sortResults(results []SearchResult, by SortField, desc bool) {
	if len(results) <= 1 {
		return
	}
	type sortEntry struct {
		res     SearchResult
		nameLow string
		dirLow  string
		extLow  string
		fullLow string
	}
	entries := make([]sortEntry, len(results))
	for i := range results {
		r := results[i]
		nameLow := strings.ToLower(r.Name)
		var dirLow, extLow string
		switch by {
		case SortPath:
			dirLow = strings.ToLower(r.Dir)
		case SortExt:
			if !r.IsDir {
				extLow = lowerExtOf(nameLow)
			}
		}
		entries[i] = sortEntry{
			res:     r,
			nameLow: nameLow,
			dirLow:  dirLow,
			extLow:  extLow,
			fullLow: strings.ToLower(r.FullPath),
		}
	}
	slices.SortFunc(entries, func(a, b sortEntry) int {
		var c int
		switch by {
		case SortName:
			if a.res.IsDir != b.res.IsDir {
				if a.res.IsDir {
					c = -1
				} else {
					c = 1
				}
			} else {
				c = strings.Compare(a.nameLow, b.nameLow)
			}
			if desc {
				c = -c
			}
		case SortPath:
			c = strings.Compare(a.dirLow, b.dirLow)
			if c == 0 {
				c = strings.Compare(a.nameLow, b.nameLow)
			}
			if desc {
				c = -c
			}
		case SortExt:
			if a.res.IsDir != b.res.IsDir {
				if a.res.IsDir {
					c = -1
				} else {
					c = 1
				}
			} else {
				c = strings.Compare(a.extLow, b.extLow)
				if c == 0 {
					c = strings.Compare(a.nameLow, b.nameLow)
				}
			}
			if desc {
				c = -c
			}
		case SortSize:
			if a.res.IsDir != b.res.IsDir {
				// Keep folders after files when sorting largest-first, and before files when smallest-first.
				if a.res.IsDir {
					c = -1
				} else {
					c = 1
				}
			} else {
				c = cmp.Compare(a.res.Size, b.res.Size)
			}
			if desc {
				c = -c
			}
		case SortModTime:
			c = a.res.ModTime.Compare(b.res.ModTime)
			if desc {
				c = -c
			}
		default:
			// SortRelevance defaults descending regardless of SortDesc unless toggled.
			c = cmp.Compare(b.res.Score, a.res.Score)
			if c == 0 {
				c = cmp.Compare(len(a.res.FullPath), len(b.res.FullPath))
			}
			if c == 0 {
				c = strings.Compare(a.nameLow, b.nameLow)
			}
			return c
		}
		if c == 0 {
			c = strings.Compare(a.fullLow, b.fullLow)
		}
		return c
	})
	for i := range entries {
		results[i] = entries[i].res
	}
}
