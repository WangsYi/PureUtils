//go:build windows

package engine

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"slices"
	"unsafe"
)

const (
	snapshotMagic   = "PFIDX01\x00"
	snapshotVersion = uint32(4)
)

// ErrSnapshotStale indicates index state mutated concurrently while streaming a snapshot.
var ErrSnapshotStale = errors.New("engine: snapshot mutated during write")

type volumeWriteSnap struct {
	rootPath      string
	label         string
	letter        byte
	isNTFS        bool
	serial        uint32
	journalID     uint64
	nextUsn       int64
	rootFRN       uint64
	deletedCount  int
	baseSortedEnd int
	baseNodes     []Node
	baseName      []byte
	basePinyin    []byte
	delta         *volumeDelta
}

type volumeDiskMeta struct {
	fileCount uint32
	dirCount  uint32
	nodesOff  uint64
	nodeCount uint32
	nameOff   uint64
	nameLen   uint32
	pinyinOff uint64
	pinyinLen uint32
}

type countingWriter struct {
	w io.Writer
	n uint64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += uint64(n)
	return n, err
}

func padAlign8(cw *countingWriter) error {
	rem := cw.n & 7
	if rem == 0 {
		return nil
	}
	var zeros [8]byte
	_, err := cw.Write(zeros[:8-rem])
	return err
}

type dirtyMergePlan struct {
	snap       volumeWriteSnap
	reachable  []uint8  // 2 = live & reachable from root; anything else is pruned
	baseOrder  []uint32 // used only if baseSortedEnd < len(baseNodes)
	useRawBase bool     // true when baseNodes[1:len] is already FileID-sorted
	addedOrder []uint32 // live indices into delta.addedNodes sorted by FileID
}

func newDirtyMergePlan(s volumeWriteSnap) *dirtyMergePlan {
	p := &dirtyMergePlan{snap: s}
	baseLen := len(s.baseNodes)
	d := s.delta
	addedLen := 0
	if d != nil {
		addedLen = len(d.addedNodes)
	}
	total := baseLen + addedLen
	if total < 1 {
		total = 1
	}

	nodeAndDeleted := func(idx uint32) (Node, bool) {
		if int(idx) < baseLen {
			if d != nil {
				if _, del := d.baseDeleted[idx]; del {
					return Node{}, true
				}
				if ov, ok := d.baseOverrides[idx]; ok {
					return ov, ov.IsDeleted()
				}
			}
			nd := s.baseNodes[idx]
			return nd, nd.IsDeleted()
		}
		rel := int(idx) - baseLen
		if d == nil || rel < 0 || rel >= len(d.addedNodes) {
			return Node{}, true
		}
		nd := d.addedNodes[rel]
		return nd, nd.IsDeleted()
	}

	// Prune orphaned subtrees whose parent directory was deleted in delta so streaming
	// snapshot compaction never re-parents deleted-folder descendants to root (ParentIdx=0).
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
			nd, del := nodeAndDeleted(cur)
			if del || nd.ParentIdx == nodeParentUnresolved {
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
	p.reachable = state

	isBaseLive := func(idx uint32) bool {
		return int(idx) < len(state) && state[idx] == 2
	}

	if s.baseSortedEnd == baseLen {
		p.useRawBase = true
	} else if baseLen > 1 {
		p.baseOrder = make([]uint32, 0, baseLen-1)
		for i := 1; i < baseLen; i++ {
			if isBaseLive(uint32(i)) {
				p.baseOrder = append(p.baseOrder, uint32(i))
			}
		}
		fileIDBase := func(idx uint32) uint64 {
			if d != nil && d.baseOverrides != nil {
				if ov, ok := d.baseOverrides[idx]; ok {
					return ov.FileID
				}
			}
			return s.baseNodes[idx].FileID
		}
		slices.SortFunc(p.baseOrder, func(a, b uint32) int {
			if c := cmp.Compare(fileIDBase(a), fileIDBase(b)); c != 0 {
				return c
			}
			return cmp.Compare(a, b)
		})
	}

	if d != nil && len(d.addedNodes) > 0 {
		p.addedOrder = make([]uint32, 0, len(d.addedNodes))
		for j := 0; j < len(d.addedNodes); j++ {
			if state[baseLen+j] == 2 {
				p.addedOrder = append(p.addedOrder, uint32(j))
			}
		}
		slices.SortFunc(p.addedOrder, func(a, b uint32) int {
			if c := cmp.Compare(d.addedNodes[a].FileID, d.addedNodes[b].FileID); c != 0 {
				return c
			}
			return cmp.Compare(a, b)
		})
	}
	return p
}

func (p *dirtyMergePlan) baseNodeAt(idx uint32) (nd Node, nameB, pyB []byte, deleted bool) {
	if int(idx) >= len(p.reachable) || p.reachable[idx] != 2 {
		return Node{}, nil, nil, true
	}
	d := p.snap.delta
	if d != nil {
		if _, del := d.baseDeleted[idx]; del {
			return Node{}, nil, nil, true
		}
		if ov, ok := d.baseOverrides[idx]; ok {
			if ov.IsDeleted() {
				return Node{}, nil, nil, true
			}
			return ov, sliceBytes(d.nameArena, ov.NameOff, ov.NameLen()), sliceBytes(d.pinyinArena, ov.PinyinOff, ov.PinyinLen()), false
		}
	}
	nd = p.snap.baseNodes[idx]
	if nd.IsDeleted() {
		return Node{}, nil, nil, true
	}
	return nd, sliceBytes(p.snap.baseName, nd.NameOff, nd.NameLen()), sliceBytes(p.snap.basePinyin, nd.PinyinOff, nd.PinyinLen()), false
}

func (p *dirtyMergePlan) nodeZero() (nd Node, nameB, pyB []byte) {
	if len(p.snap.baseNodes) == 0 {
		return Node{ParentIdx: nodeParentRoot, Meta: packNodeMeta(0, 0, flagIsDir|flagIsRoot|encodeCategoryFlags(CatFolder))}, nil, nil
	}
	nd, nameB, pyB, _ = p.baseNodeAt(0)
	if nd.IsRoot() || len(p.snap.baseNodes) > 0 {
		// Force base[0] directly even if flagged.
		if p.snap.delta != nil && p.snap.delta.baseOverrides != nil {
			if ov, ok := p.snap.delta.baseOverrides[0]; ok {
				return ov, sliceBytes(p.snap.delta.nameArena, ov.NameOff, ov.NameLen()), sliceBytes(p.snap.delta.pinyinArena, ov.PinyinOff, ov.PinyinLen())
			}
		}
		nd0 := p.snap.baseNodes[0]
		return nd0, sliceBytes(p.snap.baseName, nd0.NameOff, nd0.NameLen()), sliceBytes(p.snap.basePinyin, nd0.PinyinOff, nd0.PinyinLen())
	}
	return nd, nameB, pyB
}

// forEachLiveMerged iterates all live non-root nodes in FileID ascending order without allocating heap arenas.
func (p *dirtyMergePlan) forEachLiveMerged(fn func(globalOldIdx uint32, nd Node, nameB, pyB []byte) error) error {
	baseLen := uint32(len(p.snap.baseNodes))
	d := p.snap.delta

	var bi int
	var bEnd int
	if p.useRawBase {
		bi = 1
		bEnd = len(p.snap.baseNodes)
	} else {
		bi = 0
		bEnd = len(p.baseOrder)
	}
	ai := 0
	aEnd := len(p.addedOrder)

	nextBase := func() (globalIdx uint32, nd Node, nameB, pyB []byte, ok bool) {
		for bi < bEnd {
			var idx uint32
			if p.useRawBase {
				idx = uint32(bi)
			} else {
				idx = p.baseOrder[bi]
			}
			var del bool
			nd, nameB, pyB, del = p.baseNodeAt(idx)
			if !del {
				return idx, nd, nameB, pyB, true
			}
			bi++
		}
		return 0, Node{}, nil, nil, false
	}

	nextAdded := func() (globalIdx uint32, nd Node, nameB, pyB []byte, ok bool) {
		if ai >= aEnd || d == nil {
			return 0, Node{}, nil, nil, false
		}
		rel := p.addedOrder[ai]
		nd = d.addedNodes[rel]
		return baseLen + rel, nd, sliceBytes(d.nameArena, nd.NameOff, nd.NameLen()), sliceBytes(d.pinyinArena, nd.PinyinOff, nd.PinyinLen()), true
	}

	for {
		bIdx, bNd, bName, bPy, hasB := nextBase()
		aIdx, aNd, aName, aPy, hasA := nextAdded()
		switch {
		case !hasB && !hasA:
			return nil
		case hasB && (!hasA || bNd.FileID <= aNd.FileID):
			bi++
			if err := fn(bIdx, bNd, bName, bPy); err != nil {
				return err
			}
		default:
			ai++
			if err := fn(aIdx, aNd, aName, aPy); err != nil {
				return err
			}
		}
	}
}

func (ix *Index) captureWriteState(needRegionRetain bool) (snaps []volumeWriteSnap, frec map[string]int, retained []*mmapRegion, seq uint64) {
	ix.mu.RLock()
	seq = ix.volSeq
	snaps = make([]volumeWriteSnap, 0, len(ix.volumes))
	for _, vi := range ix.volumes {
		if needRegionRetain && vi.region != nil {
			vi.region.Retain()
			retained = append(retained, vi.region)
		}
		snaps = append(snaps, volumeWriteSnap{
			rootPath:      vi.RootPath,
			label:         vi.Label,
			letter:        vi.Letter,
			isNTFS:        vi.IsNTFS,
			serial:        vi.Serial,
			journalID:     vi.JournalID,
			nextUsn:       vi.NextUsn,
			rootFRN:       vi.RootFRN,
			deletedCount:  vi.DeletedCount,
			baseSortedEnd: vi.sortedEnd,
			baseNodes:     vi.Nodes,
			baseName:      vi.NameArena,
			basePinyin:    vi.PinyinArena,
			delta:         vi.delta.clone(),
		})
	}
	frec = make(map[string]int, len(ix.frecency))
	for k, v := range ix.frecency {
		frec[k] = v
	}
	ix.mu.RUnlock()
	return snaps, frec, retained, seq
}

func releaseRegionSlice(regs []*mmapRegion) {
	for _, r := range regs {
		r.Release()
	}
}

func writeCompactedSnapshotFile(tmpPath string, snaps []volumeWriteSnap, frec map[string]int) error {
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}

	bw := bufio.NewWriterSize(f, 256*1024)
	h := fnv.New64a()
	mw := &countingWriter{w: io.MultiWriter(bw, h)}

	writeErr := func() error {
		// 16-byte file header: magic (8B) + version (4B) + flags (4B)
		var hdr [snapshotHeaderSize]byte
		copy(hdr[0:8], snapshotMagic)
		binary.LittleEndian.PutUint32(hdr[8:12], snapshotVersion)
		binary.LittleEndian.PutUint32(hdr[12:16], 0)
		if _, err := mw.Write(hdr[:]); err != nil {
			return err
		}

		metas := make([]volumeDiskMeta, len(snaps))
		for i, s := range snaps {
			if err := writeVolumePayload(mw, s, &metas[i]); err != nil {
				return err
			}
		}

		// Directory section: frecency table + per-volume metadata descriptors
		dirOff := mw.n
		if err := writeUint32(mw, uint32(len(frec))); err != nil {
			return err
		}
		for k, v := range frec {
			if err := writeSnapString(mw, k); err != nil {
				return err
			}
			if err := writeUint32(mw, uint32(v)); err != nil {
				return err
			}
		}

		if err := writeUint32(mw, uint32(len(snaps))); err != nil {
			return err
		}
		for i, s := range snaps {
			if err := writeSnapString(mw, s.rootPath); err != nil {
				return err
			}
			if err := writeSnapString(mw, s.label); err != nil {
				return err
			}
			m := metas[i]
			var metaBuf [74]byte
			metaBuf[0] = s.letter
			if s.isNTFS {
				metaBuf[1] = 1
			}
			binary.LittleEndian.PutUint32(metaBuf[2:6], s.serial)
			binary.LittleEndian.PutUint64(metaBuf[6:14], s.journalID)
			binary.LittleEndian.PutUint64(metaBuf[14:22], uint64(s.nextUsn))
			binary.LittleEndian.PutUint64(metaBuf[22:30], s.rootFRN)
			binary.LittleEndian.PutUint32(metaBuf[30:34], m.fileCount)
			binary.LittleEndian.PutUint32(metaBuf[34:38], m.dirCount)
			binary.LittleEndian.PutUint64(metaBuf[38:46], m.nodesOff)
			binary.LittleEndian.PutUint32(metaBuf[46:50], m.nodeCount)
			binary.LittleEndian.PutUint64(metaBuf[50:58], m.nameOff)
			binary.LittleEndian.PutUint32(metaBuf[58:62], m.nameLen)
			binary.LittleEndian.PutUint64(metaBuf[62:70], m.pinyinOff)
			binary.LittleEndian.PutUint32(metaBuf[70:74], m.pinyinLen)
			if _, err := mw.Write(metaBuf[:]); err != nil {
				return err
			}
		}
		dirLen := mw.n - dirOff

		// 32-byte trailer: dirOff(8) + dirLen(8) + fileSize(8) + FNV64(8)
		totalSize := mw.n + snapshotFooterSize
		var tailPrefix [24]byte
		binary.LittleEndian.PutUint64(tailPrefix[0:8], dirOff)
		binary.LittleEndian.PutUint64(tailPrefix[8:16], dirLen)
		binary.LittleEndian.PutUint64(tailPrefix[16:24], totalSize)
		if _, err := mw.Write(tailPrefix[:]); err != nil {
			return err
		}

		var sum [8]byte
		binary.LittleEndian.PutUint64(sum[:], h.Sum64())
		if _, err := bw.Write(sum[:]); err != nil {
			return err
		}
		return bw.Flush()
	}()

	_ = f.Close()
	if writeErr != nil {
		_ = os.Remove(tmpPath)
		return writeErr
	}
	return nil
}

func writeVolumePayload(mw *countingWriter, s volumeWriteSnap, meta *volumeDiskMeta) error {
	clean := s.delta == nil && s.deletedCount == 0 && s.baseSortedEnd == len(s.baseNodes)
	if clean {
		if err := padAlign8(mw); err != nil {
			return err
		}
		meta.nameOff = mw.n
		if len(s.baseName) > 0 {
			if _, err := mw.Write(s.baseName); err != nil {
				return err
			}
		}
		meta.nameLen = uint32(len(s.baseName))

		if err := padAlign8(mw); err != nil {
			return err
		}
		meta.pinyinOff = mw.n
		if len(s.basePinyin) > 0 {
			if _, err := mw.Write(s.basePinyin); err != nil {
				return err
			}
		}
		meta.pinyinLen = uint32(len(s.basePinyin))

		if err := padAlign8(mw); err != nil {
			return err
		}
		meta.nodesOff = mw.n
		meta.nodeCount = uint32(len(s.baseNodes))
		if len(s.baseNodes) > 0 {
			nodeBytes := unsafe.Slice((*byte)(unsafe.Pointer(&s.baseNodes[0])), len(s.baseNodes)*int(unsafe.Sizeof(Node{})))
			if _, err := mw.Write(nodeBytes); err != nil {
				return err
			}
		}
		var files, dirs uint32
		for i := 1; i < len(s.baseNodes); i++ {
			if s.baseNodes[i].IsDeleted() || s.baseNodes[i].IsRoot() {
				continue
			}
			if s.baseNodes[i].IsDir() {
				dirs++
			} else {
				files++
			}
		}
		meta.fileCount = files
		meta.dirCount = dirs
		return nil
	}

	// Dirty volume: 4-pass zero-arena-allocation streaming compaction merge.
	plan := newDirtyMergePlan(s)
	nd0, name0, py0 := plan.nodeZero()

	totalOrig := len(s.baseNodes)
	if s.delta != nil {
		totalOrig += len(s.delta.addedNodes)
	}
	if totalOrig == 0 {
		totalOrig = 1
	}
	oldToNew := make([]uint32, totalOrig)
	for i := range oldToNew {
		oldToNew[i] = nodeParentUnresolved
	}
	oldToNew[0] = 0

	// Walk 0: assign compacted indices in oldToNew and tally live FileCount/DirCount.
	liveTotal := uint32(1)
	var files, dirs uint32
	if err := plan.forEachLiveMerged(func(globalOldIdx uint32, nd Node, _, _ []byte) error {
		if int(globalOldIdx) < len(oldToNew) {
			oldToNew[globalOldIdx] = liveTotal
		}
		liveTotal++
		if !nd.IsRoot() {
			if nd.IsDir() {
				dirs++
			} else {
				files++
			}
		}
		return nil
	}); err != nil {
		return err
	}

	// Walk 1: stream NameArena directly to buffered writer.
	if err := padAlign8(mw); err != nil {
		return err
	}
	meta.nameOff = mw.n
	if len(name0) > 0 {
		if _, err := mw.Write(name0); err != nil {
			return err
		}
	}
	if err := plan.forEachLiveMerged(func(_ uint32, _ Node, nameB, _ []byte) error {
		if len(nameB) > 0 {
			_, err := mw.Write(nameB)
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	meta.nameLen = uint32(mw.n - meta.nameOff)

	// Walk 2: stream PinyinArena directly to buffered writer.
	if err := padAlign8(mw); err != nil {
		return err
	}
	meta.pinyinOff = mw.n
	if len(py0) > 0 {
		if _, err := mw.Write(py0); err != nil {
			return err
		}
	}
	if err := plan.forEachLiveMerged(func(_ uint32, _ Node, _, pyB []byte) error {
		if len(pyB) > 0 {
			_, err := mw.Write(pyB)
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	meta.pinyinLen = uint32(mw.n - meta.pinyinOff)

	// Walk 3: stream 24-byte compacted Node structs with remapped ParentIdx and offsets.
	if err := padAlign8(mw); err != nil {
		return err
	}
	meta.nodesOff = mw.n
	meta.nodeCount = liveTotal
	meta.fileCount = files
	meta.dirCount = dirs

	var batch [128 * 24]byte
	batchLen := 0
	flushBatch := func() error {
		if batchLen == 0 {
			return nil
		}
		_, err := mw.Write(batch[:batchLen])
		batchLen = 0
		return err
	}
	emitNode := func(nd Node) error {
		if batchLen+24 > len(batch) {
			if err := flushBatch(); err != nil {
				return err
			}
		}
		binary.LittleEndian.PutUint64(batch[batchLen:batchLen+8], nd.FileID)
		binary.LittleEndian.PutUint32(batch[batchLen+8:batchLen+12], nd.ParentIdx)
		binary.LittleEndian.PutUint32(batch[batchLen+12:batchLen+16], nd.NameOff)
		binary.LittleEndian.PutUint32(batch[batchLen+16:batchLen+20], nd.PinyinOff)
		binary.LittleEndian.PutUint32(batch[batchLen+20:batchLen+24], nd.Meta)
		batchLen += 24
		return nil
	}

	nd0.NameOff = 0
	nd0.PinyinOff = 0
	nd0.Meta = packNodeMeta(uint16(len(name0)), uint16(len(py0)), nd0.Flags())
	if err := emitNode(nd0); err != nil {
		return err
	}

	curNameOff := uint32(len(name0))
	curPyOff := uint32(len(py0))
	if err := plan.forEachLiveMerged(func(_ uint32, nd Node, nameB, pyB []byte) error {
		newParent := uint32(0)
		if nd.ParentIdx < uint32(len(oldToNew)) && oldToNew[nd.ParentIdx] != nodeParentUnresolved {
			newParent = oldToNew[nd.ParentIdx]
		}
		nLen := uint16(len(nameB))
		pLen := uint16(len(pyB))
		out := Node{
			FileID:    nd.FileID,
			ParentIdx: newParent,
			NameOff:   curNameOff,
			PinyinOff: curPyOff,
			Meta:      packNodeMeta(nLen, pLen, nd.Flags()),
		}
		curNameOff += uint32(nLen)
		curPyOff += uint32(pLen)
		return emitNode(out)
	}); err != nil {
		return err
	}
	return flushBatch()
}

func loadMappedVolumes(path string) ([]*VolumeIndex, map[string]int, error) {
	reg, hf, err := openVerifiedMappedFile(path)
	if err != nil {
		return nil, nil, err
	}
	defer reg.Release()

	dirBytes, err := reg.byteSlice(hf.directoryOff, int(hf.directoryLen))
	if err != nil {
		return nil, nil, err
	}
	dr := bytes.NewReader(dirBytes)

	frecCnt, err := readUint32(dr)
	if err != nil || frecCnt > 100000 {
		return nil, nil, errors.New("engine: invalid snapshot frecency count")
	}
	frec := make(map[string]int, frecCnt)
	for i := uint32(0); i < frecCnt; i++ {
		k, kerr := readSnapString(dr)
		if kerr != nil {
			return nil, nil, kerr
		}
		v, verr := readUint32(dr)
		if verr != nil {
			return nil, nil, verr
		}
		frec[k] = int(v)
	}

	volCnt, err := readUint32(dr)
	if err != nil || volCnt > 64 {
		return nil, nil, errors.New("engine: invalid snapshot volume count")
	}

	vols := make([]*VolumeIndex, 0, volCnt)
	cleanupOnErr := func(e error) ([]*VolumeIndex, map[string]int, error) {
		releaseVolumes(vols)
		return nil, nil, e
	}

	for i := uint32(0); i < volCnt; i++ {
		rootPath, rerr := readSnapString(dr)
		if rerr != nil {
			return cleanupOnErr(rerr)
		}
		label, lerr := readSnapString(dr)
		if lerr != nil {
			return cleanupOnErr(lerr)
		}
		var metaBuf [74]byte
		if _, err := io.ReadFull(dr, metaBuf[:]); err != nil {
			return cleanupOnErr(err)
		}

		files := int(binary.LittleEndian.Uint32(metaBuf[30:34]))
		dirs := int(binary.LittleEndian.Uint32(metaBuf[34:38]))
		nodesOff := binary.LittleEndian.Uint64(metaBuf[38:46])
		nodeCount := binary.LittleEndian.Uint32(metaBuf[46:50])
		nameOff := binary.LittleEndian.Uint64(metaBuf[50:58])
		nameLen := binary.LittleEndian.Uint32(metaBuf[58:62])
		pinyinOff := binary.LittleEndian.Uint64(metaBuf[62:70])
		pinyinLen := binary.LittleEndian.Uint32(metaBuf[70:74])

		if nodeCount > 20_000_000 {
			return cleanupOnErr(errors.New("engine: invalid snapshot node count"))
		}
		if nodesOff < snapshotHeaderSize || nodesOff+uint64(nodeCount)*24 > hf.directoryOff {
			return cleanupOnErr(errors.New("engine: invalid snapshot nodes range"))
		}
		if nameOff < snapshotHeaderSize || uint64(nameLen) > 512<<20 || nameOff+uint64(nameLen) > hf.directoryOff {
			return cleanupOnErr(errors.New("engine: invalid snapshot name arena range"))
		}
		if pinyinOff < snapshotHeaderSize || uint64(pinyinLen) > 512<<20 || pinyinOff+uint64(pinyinLen) > hf.directoryOff {
			return cleanupOnErr(errors.New("engine: invalid snapshot pinyin arena range"))
		}

		nodes, nerr := reg.nodeSlice(nodesOff, int(nodeCount))
		if nerr != nil {
			return cleanupOnErr(nerr)
		}
		nameArena, naErr := reg.byteSlice(nameOff, int(nameLen))
		if naErr != nil {
			return cleanupOnErr(naErr)
		}
		pinyinArena, paErr := reg.byteSlice(pinyinOff, int(pinyinLen))
		if paErr != nil {
			return cleanupOnErr(paErr)
		}

		reg.Retain()
		vols = append(vols, &VolumeIndex{
			RootPath:    rootPath,
			Label:       label,
			Letter:      metaBuf[0],
			IsNTFS:      metaBuf[1] != 0,
			Serial:      binary.LittleEndian.Uint32(metaBuf[2:6]),
			JournalID:   binary.LittleEndian.Uint64(metaBuf[6:14]),
			NextUsn:     int64(binary.LittleEndian.Uint64(metaBuf[14:22])),
			RootFRN:     binary.LittleEndian.Uint64(metaBuf[22:30]),
			FileCount:   files,
			DirCount:    dirs,
			Nodes:       nodes,
			NameArena:   nameArena,
			PinyinArena: pinyinArena,
			sortedEnd:   int(nodeCount),
			mapped:      true,
			region:      reg,
		})
	}
	if dr.Len() != 0 {
		return cleanupOnErr(errors.New("engine: trailing garbage in snapshot directory"))
	}
	return vols, frec, nil
}

// LoadSnapshot verifies and maps a v3 snapshot read-only via Windows CreateFileMapping/MapViewOfFile.
func (ix *Index) LoadSnapshot(path string) error {
	vols, frec, err := loadMappedVolumes(path)
	if err != nil {
		return err
	}
	ix.mu.Lock()
	old := ix.volumes
	ix.volumes = vols
	ix.frecency = frec
	ix.volSeq++
	ix.mu.Unlock()
	releaseVolumes(old)
	return nil
}

// SaveAndRemap streams a compacted v3 snapshot with live delta changes merged to disk,
// atomically unmaps old views and replaces path, then re-maps base slices read-only.
func (ix *Index) SaveAndRemap(path string) error {
	if path == "" {
		return errors.New("engine: empty snapshot path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	snaps, frec, held, startSeq := ix.captureWriteState(true)
	tmp := path + ".tmp"
	writeErr := writeCompactedSnapshotFile(tmp, snaps, frec)
	releaseRegionSlice(held)
	if writeErr != nil {
		return writeErr
	}

	ix.mu.Lock()
	if ix.volSeq != startSeq {
		ix.mu.Unlock()
		_ = os.Remove(tmp)
		return ErrSnapshotStale
	}

	old := ix.volumes
	ix.volumes = nil
	ix.volSeq++
	releaseVolumes(old)

	if err := renameFileWithRetry(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if restored, _, rerr := loadMappedVolumes(path); rerr == nil {
			ix.volumes = restored
			ix.volSeq++
		}
		ix.mu.Unlock()
		return err
	}

	newVols, _, loadErr := loadMappedVolumes(path)
	if loadErr != nil {
		ix.mu.Unlock()
		return loadErr
	}
	ix.volumes = newVols
	ix.volSeq++
	ix.mu.Unlock()
	return nil
}

// SaveSnapshot persists compacted index state atomically to path. If any active volume
// currently maps path, it delegates to SaveAndRemap so existing mmap handles are released cleanly.
func (ix *Index) SaveSnapshot(path string) error {
	if path == "" {
		return errors.New("engine: empty snapshot path")
	}
	ix.mu.RLock()
	needRemap := false
	for _, vi := range ix.volumes {
		if vi != nil && vi.region != nil && sameFilePath(vi.region.Path(), path) {
			needRemap = true
			break
		}
	}
	ix.mu.RUnlock()
	if needRemap {
		return ix.SaveAndRemap(path)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	snaps, frec, held, _ := ix.captureWriteState(true)
	tmp := path + ".tmp"
	writeErr := writeCompactedSnapshotFile(tmp, snaps, frec)
	releaseRegionSlice(held)
	if writeErr != nil {
		return writeErr
	}
	if err := renameFileWithRetry(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SaveAndClose streams a compacted snapshot, unmaps all views, and replaces path before exit.
func (ix *Index) SaveAndClose(path string) error {
	if ix == nil {
		return nil
	}
	if path == "" {
		ix.Close()
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	snaps, frec, held, _ := ix.captureWriteState(true)
	tmp := path + ".tmp"
	writeErr := writeCompactedSnapshotFile(tmp, snaps, frec)
	releaseRegionSlice(held)
	if writeErr != nil {
		ix.Close()
		return writeErr
	}

	ix.mu.Lock()
	old := ix.volumes
	ix.volumes = nil
	ix.volSeq++
	releaseVolumes(old)
	err := renameFileWithRetry(tmp, path)
	if err != nil {
		_ = os.Remove(tmp)
	}
	ix.mu.Unlock()
	return err
}

func writeUint32(w io.Writer, v uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	_, err := w.Write(b[:])
	return err
}

func readUint32(r io.Reader) (uint32, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

func writeSnapString(w io.Writer, s string) error {
	return writeSnapBytes(w, []byte(s))
}

func writeSnapBytes(w io.Writer, b []byte) error {
	if err := writeUint32(w, uint32(len(b))); err != nil {
		return err
	}
	if len(b) > 0 {
		_, err := w.Write(b)
		return err
	}
	return nil
}

func readSnapString(r io.Reader) (string, error) {
	b, err := readSnapBytes(r)
	return string(b), err
}

func readSnapBytes(r io.Reader) ([]byte, error) {
	n, err := readUint32(r)
	if err != nil {
		return nil, err
	}
	if n > 512<<20 {
		return nil, fmt.Errorf("engine: snapshot field too large (%d)", n)
	}
	if n == 0 {
		return nil, nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
}
