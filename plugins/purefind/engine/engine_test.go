//go:build windows

package engine

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"pureutils/plugins/purefind/usn"
)

func TestQueryParserAndGlobSyntax(t *testing.T) {
	pq := ParseQuery(`ext:png;jpg folder:screen !tmp "my doc" *.dat`)
	if !pq.WantFolders {
		t.Fatal("expected WantFolders = true")
	}
	if _, ok := pq.Exts[".png"]; !ok {
		t.Fatal("missing .png in Exts")
	}
	if _, ok := pq.Exts[".jpg"]; !ok {
		t.Fatal("missing .jpg in Exts")
	}
	if len(pq.Negatives) != 1 || pq.Negatives[0].value != "tmp" {
		t.Fatalf("unexpected Negatives: %+v", pq.Negatives)
	}
	if len(pq.Clauses) != 3 {
		t.Fatalf("expected 3 positive clauses, got %+v", pq.Clauses)
	}

	pqPath := ParseQuery(`D:\Work\report`)
	if !pqPath.NeedFullPath {
		t.Fatal("expected NeedFullPath for backslash query")
	}

	if !matchGlob("pure*202?.*", "pureutils_2026.exe") {
		t.Fatal("matchGlob failed expected wildcard match")
	}
	if matchGlob("pure*202?.*", "pureutils_20260.exe") {
		t.Fatal("matchGlob should reject mismatched '?' length")
	}
}

func TestVolumeIndexOrphansUSNEventsCompactionAndSnapshot(t *testing.T) {
	vi := NewVolumeIndex(usn.VolumeInfo{
		Letter:    'D',
		Label:     "Data",
		Serial:    0xBEEF,
		JournalID: 42,
		NextUsn:   100,
		RootFRN:   5,
	}, `D:\`, true)

	excludes := map[string]struct{}{
		"$recycle.bin": {},
		"node_modules": {},
	}
	vi.AddBulkRecords([]usn.Record{
		{FRN: 10, ParentFRN: 5, Attrs: fileAttrDirectory, Name: "Projects"},
		{FRN: 11, ParentFRN: 10, Attrs: fileAttrDirectory, Name: "PureUtils"},
		{FRN: 12, ParentFRN: 11, Attrs: 0x20, Name: "截图预览.png"},
		{FRN: 13, ParentFRN: 10, Attrs: fileAttrDirectory, Name: "node_modules"},
		{FRN: 14, ParentFRN: 13, Attrs: 0x20, Name: "ignored.js"},
		{FRN: 15, ParentFRN: 999999, Attrs: 0x20, Name: "orphan.txt"},
	}, true)
	vi.FinishBulkLoad(excludes)

	if vi.FileCount != 1 || vi.DirCount != 2 {
		t.Fatalf("after FinishBulkLoad: files=%d dirs=%d, want files=1 dirs=2", vi.FileCount, vi.DirCount)
	}
	idx12, ok := vi.FindByFRN(12)
	if !ok {
		t.Fatal("expected FRN 12 found after FinishBulkLoad")
	}
	if got := vi.BuildPath(idx12); got != `D:\Projects\PureUtils\截图预览.png` {
		t.Fatalf("BuildPath(12) = %q", got)
	}

	ix := NewIndex()
	ix.SetVolumes([]*VolumeIndex{vi})

	// Pinyin initials query should match Chinese filename!
	res := ix.Search(context.Background(), SearchRequest{Query: "jtyl", MaxResults: 20}, true, nil)
	if res.TotalMatches != 1 || len(res.Results) != 1 || res.Results[0].Name != "截图预览.png" {
		t.Fatalf("pinyin initials search = %+v", res)
	}

	// Incremental USN create + rename + delete
	vi.ApplyUSNEvents([]usn.USNEvent{
		{FRN: 20, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileCreate | usn.ReasonClose, Usn: 120, Name: "draft.md"},
		{FRN: 12, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonRenameNewName, Usn: 130, Name: "moved_shot.png"},
		{FRN: 20, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileDelete, Usn: 140, Name: "draft.md"},
	}, true, excludes)

	idx12, ok = vi.FindByFRN(12)
	if !ok {
		t.Fatal("expected FRN 12 found after move/rename")
	}
	if got := vi.BuildPath(idx12); got != `D:\Projects\moved_shot.png` {
		t.Fatalf("renamed/moved path = %q", got)
	}
	resDel := ix.Search(context.Background(), SearchRequest{Query: "draft.md"}, true, nil)
	if resDel.TotalMatches != 0 {
		t.Fatalf("expected deleted draft.md gone, got %+v", resDel)
	}

	// Compaction check
	vi.Compact()
	idx12, ok = vi.FindByFRN(12)
	if !ok || vi.DeletedCount != 0 || vi.BuildPath(idx12) != `D:\Projects\moved_shot.png` {
		t.Fatalf("post-Compact mismatch: ok=%v deleted=%d path=%q", ok, vi.DeletedCount, vi.BuildPath(idx12))
	}

	// Snapshot save/load + corruption detection
	snapPath := filepath.Join(t.TempDir(), "find-index.bin")
	ix.RecordLaunch(`D:\Projects\moved_shot.png`)
	if err := ix.SaveSnapshot(snapPath); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	ix2 := NewIndex()
	defer ix2.Close()
	if err := ix2.LoadSnapshot(snapPath); err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	res2 := ix2.Search(context.Background(), SearchRequest{Query: "moved_shot"}, true, nil)
	if res2.TotalMatches != 1 || res2.Results[0].FullPath != `D:\Projects\moved_shot.png` {
		t.Fatalf("post-snapshot search = %+v", res2)
	}
	ix2.Close()

	raw, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xFF
	if err := os.WriteFile(snapPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ix2.LoadSnapshot(snapPath); err == nil {
		t.Fatal("expected checksum error on corrupted snapshot")
	}
	ix2.Close()
}

func Test100kScaleSearchSpeedAndMemory(t *testing.T) {
	vi := NewVolumeIndex(usn.VolumeInfo{Letter: 'C', RootFRN: 5}, `C:\`, true)
	const folderCount = 500
	const totalFiles = 100_000

	recs := make([]usn.Record, 0, folderCount+totalFiles)
	for f := 0; f < folderCount; f++ {
		recs = append(recs, usn.Record{
			FRN:       uint64(100 + f),
			ParentFRN: 5,
			Attrs:     fileAttrDirectory,
			Name:      fmt.Sprintf("dir_%03d", f),
		})
	}
	for i := 0; i < totalFiles; i++ {
		name := fmt.Sprintf("asset_%06d.dat", i)
		if i == 77777 {
			name = "PureFindBenchmarkNeedle.exe"
		}
		recs = append(recs, usn.Record{
			FRN:       uint64(10000 + i),
			ParentFRN: uint64(100 + (i % folderCount)),
			Attrs:     0x20,
			Name:      name,
		})
	}
	vi.AddBulkRecords(recs, true)
	vi.FinishBulkLoad(nil)

	ix := NewIndex()
	ix.SetVolumes([]*VolumeIndex{vi})

	_, _, _, memBytes, _ := ix.SnapshotStats()
	if memBytes > 10*1024*1024 {
		t.Fatalf("100k node arena footprint too high: %d bytes", memBytes)
	}
	if vi.delta != nil || vi.bulkFRN != nil {
		t.Fatalf("expected permanent FRN/delta structures nil after FinishBulkLoad: delta=%v bulk=%d", vi.delta != nil, len(vi.bulkFRN))
	}

	resp := ix.Search(context.Background(), SearchRequest{
		Query:      "path:dir_277 PureFindBenchmarkNeedle",
		Category:   CatApp,
		MaxResults: 20,
	}, true, nil)
	if resp.TotalMatches != 1 || len(resp.Results) != 1 {
		t.Fatalf("unexpected 100k search result: %+v", resp)
	}
	if resp.Elapsed > 250*time.Millisecond {
		t.Fatalf("100k search too slow: %v", resp.Elapsed)
	}
}

func TestNodeSizeSortedFRNRevivalAndNoLowerArena(t *testing.T) {
	if got := unsafe.Sizeof(Node{}); got != 24 {
		t.Fatalf("sizeof(Node) = %d, want 24", got)
	}

	vi := NewVolumeIndex(usn.VolumeInfo{
		Letter:    'E',
		Label:     "Work",
		Serial:    0xCAFE,
		JournalID: 99,
		NextUsn:   200,
		RootFRN:   5,
	}, `E:\`, true)

	// Intentionally out-of-order FRNs + Unicode non-ASCII case folding + Pinyin.
	vi.AddBulkRecords([]usn.Record{
		{FRN: 500, ParentFRN: 250, Attrs: 0x20, Name: "Café_Résumé.PDF"},
		{FRN: 100, ParentFRN: 5, Attrs: fileAttrDirectory, Name: "Projects"},
		{FRN: 300, ParentFRN: 100, Attrs: 0x20, Name: "项目文档.docx"},
		{FRN: 250, ParentFRN: 100, Attrs: fileAttrDirectory, Name: "DocsFolder"},
	}, true)
	vi.FinishBulkLoad(nil)

	if vi.bulkFRN != nil || vi.delta != nil || vi.PendingPFRN != nil {
		t.Fatalf("expected staging maps/slices cleared after FinishBulkLoad: bulk=%v delta=%v pending=%v",
			vi.bulkFRN != nil, vi.delta != nil, vi.PendingPFRN != nil)
	}
	if vi.sortedEnd != len(vi.Nodes) {
		t.Fatalf("sortedEnd = %d, len(Nodes) = %d", vi.sortedEnd, len(vi.Nodes))
	}
	for i := 2; i < vi.sortedEnd; i++ {
		if vi.Nodes[i].FileID <= vi.Nodes[i-1].FileID {
			t.Fatalf("Nodes[%d].FileID=%d not strictly greater than [%d].FileID=%d",
				i, vi.Nodes[i].FileID, i-1, vi.Nodes[i-1].FileID)
		}
	}

	// Binary search FRN lookup works without map.
	idx500, ok := vi.FindByFRN(500)
	if !ok || vi.BuildPath(idx500) != `E:\Projects\DocsFolder\Café_Résumé.PDF` {
		t.Fatalf("FindByFRN(500) = (%d, %v) path=%q", idx500, ok, vi.BuildPath(idx500))
	}

	// Delete FRN 300 then revive it in place (must stay sorted with no duplicate FRN).
	vi.ApplyUSNEvents([]usn.USNEvent{
		{FRN: 300, Reason: usn.ReasonFileDelete, Usn: 210, Name: "项目文档.docx"},
	}, true, nil)
	if _, alive := vi.FindByFRN(300); alive || vi.DeletedCount != 1 {
		t.Fatalf("expected FRN 300 deleted: alive=%v deleted=%d", alive, vi.DeletedCount)
	}
	preReviveNodes := len(vi.Nodes)
	vi.ApplyUSNEvents([]usn.USNEvent{
		{FRN: 300, ParentFRN: 100, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 220, Name: "项目文档V2.docx"},
	}, true, nil)
	if len(vi.Nodes) != preReviveNodes || vi.DeletedCount != 0 {
		t.Fatalf("expected in-place revival without growth: nodes=%d want=%d deleted=%d", len(vi.Nodes), preReviveNodes, vi.DeletedCount)
	}
	idx300, ok := vi.FindByFRN(300)
	if !ok || vi.BuildPath(idx300) != `E:\Projects\项目文档V2.docx` {
		t.Fatalf("revived FRN 300 = (%d, %v) path=%q", idx300, ok, vi.BuildPath(idx300))
	}

	// New USN entries append to compact delta layer without mutating sorted prefix.
	vi.ApplyUSNEvents([]usn.USNEvent{
		{FRN: 600, ParentFRN: 100, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 230, Name: "Notes.TXT"},
		{FRN: 550, ParentFRN: 100, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 240, Name: "Extra.txt"},
	}, true, nil)
	if vi.delta == nil || len(vi.delta.addedFRN) != 2 || len(vi.delta.addedNodes) != 2 {
		t.Fatalf("unexpected delta state after adds: delta=%+v", vi.delta)
	}
	if _, ok := vi.FindByFRN(550); !ok {
		t.Fatal("expected FRN 550 in delta.addedFRN")
	}

	ix := NewIndex()
	ix.SetVolumes([]*VolumeIndex{vi})

	// Non-ASCII Unicode case folding + ext filter without LowerArena.
	rUni := ix.Search(context.Background(), SearchRequest{Query: "café résumé ext:pdf path:\\projects\\docsfolder\\"}, true, nil)
	if rUni.TotalMatches != 1 || rUni.Results[0].Name != "Café_Résumé.PDF" {
		t.Fatalf("Unicode + path query failed: %+v", rUni)
	}
	// Pinyin query + path query on revived node.
	rPy := ix.Search(context.Background(), SearchRequest{Query: "xmwdv2 path:\\projects"}, true, nil)
	if rPy.TotalMatches != 1 || rPy.Results[0].Name != "项目文档V2.docx" {
		t.Fatalf("Pinyin + path query failed: %+v", rPy)
	}

	// Exceeding delta threshold on unmapped volume triggers auto-compaction and clears delta.
	bulkUSN := make([]usn.USNEvent, 0, 4100)
	for i := 0; i < 4100; i++ {
		bulkUSN = append(bulkUSN, usn.USNEvent{
			FRN:       uint64(1000 + i),
			ParentFRN: 100,
			Attrs:     0x20,
			Reason:    usn.ReasonFileCreate,
			Usn:       int64(300 + i),
			Name:      fmt.Sprintf("tail_%04d.log", i),
		})
	}
	vi.ApplyUSNEvents(bulkUSN, false, nil)
	if vi.delta != nil || vi.sortedEnd != len(vi.Nodes) {
		t.Fatalf("expected delta auto-compaction: delta=%v sortedEnd=%d len=%d", vi.delta, vi.sortedEnd, len(vi.Nodes))
	}

	// Snapshot v3 save/load preserves sorted mapped prefix (delta == nil) and rejects legacy version header.
	snapPath := filepath.Join(t.TempDir(), "v3-index.bin")
	if err := ix.SaveSnapshot(snapPath); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	ix2 := NewIndex()
	defer ix2.Close()
	if err := ix2.LoadSnapshot(snapPath); err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	if len(ix2.volumes) != 1 || ix2.volumes[0].delta != nil || !ix2.volumes[0].IsMapped() || ix2.volumes[0].sortedEnd != len(ix2.volumes[0].Nodes) {
		t.Fatalf("loaded v3 snapshot unexpected mapped/sorted state: vols=%d", len(ix2.volumes))
	}
	ix2.Close()
	rawSnap, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint32(rawSnap[8:12], 2) // older v2 version
	if err := os.WriteFile(snapPath, rawSnap, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ix2.LoadSnapshot(snapPath); err == nil {
		t.Fatal("expected unsupported snapshot version error for v2 header")
	}
	ix2.Close()

	// MetaCache.Clear resets cached entries.
	mc := NewMetaCache(nil)
	defer mc.Close()
	mc.put(`e:\a.txt`, FileMeta{Size: 42, OK: true})
	if got := mc.LookupCached(`E:\a.txt`); !got.OK || got.Size != 42 {
		t.Fatalf("LookupCached before Clear = %+v", got)
	}
	mc.Clear()
	if got := mc.LookupCached(`E:\a.txt`); got.OK {
		t.Fatalf("expected LookupCached empty after Clear, got %+v", got)
	}
}

type fakeUSNSource struct {
	mu      sync.Mutex
	vols    []usn.VolumeInfo
	recs    map[byte][]usn.Record
	events  map[byte][]usn.USNEvent
	nextUsn map[byte]int64
}

func (f *fakeUSNSource) ListVolumes(ctx context.Context) ([]usn.VolumeInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]usn.VolumeInfo(nil), f.vols...), nil
}

func (f *fakeUSNSource) EnumVolume(ctx context.Context, letter byte, onBatch func([]usn.Record) error) (usn.VolumeInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.vols {
		if v.Letter == letter {
			if len(f.recs[letter]) > 0 {
				if err := onBatch(f.recs[letter]); err != nil {
					return usn.VolumeInfo{}, err
				}
			}
			return v, nil
		}
	}
	return usn.VolumeInfo{}, usn.ErrVolumeNotFound
}

func (f *fakeUSNSource) ReadUSN(ctx context.Context, letter byte, journalID uint64, startUsn int64, onBatch func([]usn.USNEvent) error) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	evs := f.events[letter]
	f.events[letter] = nil
	if len(evs) > 0 && onBatch != nil {
		if err := onBatch(evs); err != nil {
			return startUsn, err
		}
	}
	if n, ok := f.nextUsn[letter]; ok {
		return n, nil
	}
	return startUsn, nil
}

func TestManagerUserFallbackLiveWatchAndMockUSN(t *testing.T) {
	// 1. User fallback scanner + real ReadDirectoryChangesW live events inside t.TempDir().
	root := t.TempDir()
	sub := filepath.Join(root, "SubFolder")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	initialFile := filepath.Join(sub, "hello_find.txt")
	if err := os.WriteFile(initialFile, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}

	var changes atomic.Int32
	mgr := NewManager(Options{
		SnapshotPath:            filepath.Join(t.TempDir(), "user-idx.bin"),
		DisableDefaultUserRoots: true,
		EnableNTFS:              false,
		ExtraFolders:            []string{root},
		ExcludePatterns:         []string{"ignored_dir"},
		EnablePinyin:            true,
		USNPollInterval:         50 * time.Millisecond,
		OnChanged: func() {
			changes.Add(1)
		},
	})
	if err := mgr.Start(); err != nil {
		t.Fatalf("mgr.Start: %v", err)
	}
	defer mgr.Stop()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		r := mgr.Search(context.Background(), SearchRequest{Query: "hello_find.txt"})
		if r.TotalMatches == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if r := mgr.Search(context.Background(), SearchRequest{Query: "hello_find.txt"}); r.TotalMatches != 1 {
		t.Fatalf("initial scan missed hello_find.txt: %+v", r)
	}

	// Create and then rename a file live; watcher must propagate cleanly.
	liveFile := filepath.Join(sub, "live_created.png")
	if err := os.WriteFile(liveFile, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	renamedFile := filepath.Join(sub, "live_renamed.png")
	time.Sleep(80 * time.Millisecond)
	if err := os.Rename(liveFile, renamedFile); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(4 * time.Second)
	foundRenamed := false
	for time.Now().Before(deadline) {
		r := mgr.Search(context.Background(), SearchRequest{Query: "live_renamed.png", Category: CatImage})
		if r.TotalMatches == 1 && r.Results[0].FullPath == renamedFile {
			foundRenamed = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !foundRenamed {
		t.Fatal("user-mode watcher did not reflect live_renamed.png")
	}

	// Exercise MetaCache lazy stat resolution.
	meta := mgr.meta.LookupSync(renamedFile)
	if !meta.OK || meta.Size != 3 {
		t.Fatalf("LookupSync = %+v, want Size=3 OK=true", meta)
	}
	mgr.Stop()

	// 2. Mock NTFS USN Manager lifecycle + incremental USN event.
	fake := &fakeUSNSource{
		vols: []usn.VolumeInfo{
			{Letter: 'Z', Label: "MockNTFS", Serial: 9001, JournalID: 55, NextUsn: 100, RootFRN: 5},
		},
		recs: map[byte][]usn.Record{
			'Z': {
				{FRN: 10, ParentFRN: 5, Attrs: fileAttrDirectory, Name: "Tools"},
				{FRN: 11, ParentFRN: 10, Attrs: 0x20, Name: "PureUtils.exe"},
			},
		},
		events:  map[byte][]usn.USNEvent{},
		nextUsn: map[byte]int64{'Z': 100},
	}
	usnMgr := NewManager(Options{
		SnapshotPath:            filepath.Join(t.TempDir(), "usn-idx.bin"),
		SourceOverride:          fake,
		DisableDefaultUserRoots: true,
		EnableNTFS:              true,
		EnablePinyin:            true,
		USNPollInterval:         40 * time.Millisecond,
	})
	if err := usnMgr.Start(); err != nil {
		t.Fatalf("usnMgr.Start: %v", err)
	}
	defer usnMgr.Stop()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r := usnMgr.Search(context.Background(), SearchRequest{Query: "PureUtils.exe"}); r.TotalMatches == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r := usnMgr.Search(context.Background(), SearchRequest{Query: "PureUtils.exe"}); r.TotalMatches != 1 {
		t.Fatalf("mock USN scan missed PureUtils.exe: %+v", r)
	}

	fake.mu.Lock()
	fake.events['Z'] = []usn.USNEvent{
		{FRN: 12, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileCreate | usn.ReasonClose, Usn: 120, Name: "added_by_usn.zip"},
	}
	fake.nextUsn['Z'] = 120
	fake.mu.Unlock()

	deadline = time.Now().Add(3 * time.Second)
	foundUSN := false
	for time.Now().Before(deadline) {
		r := usnMgr.Search(context.Background(), SearchRequest{Query: "added_by_usn.zip", Category: CatArchive})
		if r.TotalMatches == 1 && r.Results[0].FullPath == `Z:\Tools\added_by_usn.zip` {
			foundUSN = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !foundUSN {
		t.Fatal("mock USN incremental sync did not index added_by_usn.zip")
	}
}

func TestMmapZeroCopyLowPrivateMemAndDeltaOperations(t *testing.T) {
	if unsafe.Sizeof(Node{}) != 24 ||
		unsafe.Offsetof(Node{}.FileID) != 0 ||
		unsafe.Offsetof(Node{}.ParentIdx) != 8 ||
		unsafe.Offsetof(Node{}.NameOff) != 12 ||
		unsafe.Offsetof(Node{}.PinyinOff) != 16 ||
		unsafe.Offsetof(Node{}.Meta) != 20 {
		t.Fatalf("unexpected Node layout: size=%d", unsafe.Sizeof(Node{}))
	}

	vi := NewVolumeIndex(usn.VolumeInfo{Letter: 'C', Label: "Sys", Serial: 0x1234, JournalID: 10, NextUsn: 500, RootFRN: 5}, `C:\`, true)
	const dirCount = 250
	const totalFiles = 50_000
	recs := make([]usn.Record, 0, dirCount+totalFiles+4)
	recs = append(recs,
		usn.Record{FRN: 50, ParentFRN: 5, Attrs: fileAttrDirectory, Name: "FolderA"},
		usn.Record{FRN: 51, ParentFRN: 5, Attrs: fileAttrDirectory, Name: "FolderDest"},
		usn.Record{FRN: 52, ParentFRN: 50, Attrs: 0x20, Name: "NestedChild.txt"},
		usn.Record{FRN: 53, ParentFRN: 50, Attrs: 0x20, Name: "待复活文件.log"},
	)
	for d := 0; d < dirCount; d++ {
		recs = append(recs, usn.Record{FRN: uint64(100 + d), ParentFRN: 5, Attrs: fileAttrDirectory, Name: fmt.Sprintf("pkg_%03d", d)})
	}
	for i := 0; i < totalFiles; i++ {
		recs = append(recs, usn.Record{
			FRN:       uint64(10000 + i),
			ParentFRN: uint64(100 + (i % dirCount)),
			Attrs:     0x20,
			Name:      fmt.Sprintf("item_resource_payload_%06d.dat", i),
		})
	}
	vi.AddBulkRecords(recs, true)
	vi.FinishBulkLoad(nil)

	ixBuild := NewIndex()
	ixBuild.SetVolumes([]*VolumeIndex{vi})
	ixBuild.RecordLaunch(`C:\FolderA\NestedChild.txt`)

	snapPath := filepath.Join(t.TempDir(), "mmap-50k.bin")
	if err := ixBuild.SaveSnapshot(snapPath); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	ixBuild.Close()

	ixMap := NewIndex()
	defer ixMap.Close()
	if err := ixMap.LoadSnapshot(snapPath); err != nil {
		t.Fatalf("LoadSnapshot(mmap): %v", err)
	}

	mappedBytes, deltaOps, _ := ixMap.MappingStats()
	_, _, _, privMem, _ := ixMap.SnapshotStats()
	if mappedBytes <= 1<<20 {
		t.Fatalf("expected > 1 MB OS-mapped base, got %d", mappedBytes)
	}
	if privMem >= 64<<10 || deltaOps != 0 {
		t.Fatalf("expected < 64 KB private heap when idle on mmap, got priv=%d delta=%d", privMem, deltaOps)
	}
	if !ixMap.volumes[0].IsMapped() {
		t.Fatal("expected VolumeIndex IsMapped == true")
	}

	// Mutate mapped base through delta layer: create, rename file, rename parent dir, move, duplicate delete, base FRN revival.
	ok := ixMap.MutateVolume('C', "", func(mvi *VolumeIndex) {
		mvi.ApplyUSNEvents([]usn.USNEvent{
			{FRN: 90001, ParentFRN: 50, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 601, Name: "delta_created_文档.txt"},
			{FRN: 50, ParentFRN: 5, Attrs: fileAttrDirectory, Reason: usn.ReasonRenameNewName, Usn: 602, Name: "FolderRenamed"},
			{FRN: 90001, ParentFRN: 51, Attrs: 0x20, Reason: usn.ReasonRenameNewName, Usn: 603, Name: "delta_moved_报告.txt"},
			{FRN: 53, Reason: usn.ReasonFileDelete, Usn: 604, Name: "待复活文件.log"},
			{FRN: 53, Reason: usn.ReasonFileDelete, Usn: 605, Name: "待复活文件.log"}, // duplicate delete
			{FRN: 53, ParentFRN: 51, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 606, Name: "已复活文件.log"},
			{FRN: 10000, Reason: usn.ReasonFileDelete, Usn: 607, Name: "item_resource_payload_000000.dat"},
		}, true, nil)
		// Ensure base slices were never copied/replaced onto heap by USN delta mutations.
		if !mvi.IsMapped() {
			t.Fatal("ApplyUSNEvents should preserve mapped read-only base without Compact on mapped volumes")
		}
	})
	if !ok {
		t.Fatal("MutateVolume failed")
	}

	// Base child under renamed directory reflects new path without rewriting base nodes.
	rChild := ixMap.Search(context.Background(), SearchRequest{Query: `path:\folderrenamed\ NestedChild.txt`}, true, nil)
	if rChild.TotalMatches != 1 || rChild.Results[0].FullPath != `C:\FolderRenamed\NestedChild.txt` {
		t.Fatalf("parent dir rename propagation failed: %+v", rChild)
	}
	// Delta Pinyin search across moved + revived nodes.
	rPy := ixMap.Search(context.Background(), SearchRequest{Query: "dfhwj"}, true, nil)
	if rPy.TotalMatches != 0 {
		t.Fatalf("unexpected match count %+v", rPy)
	}
	rRevived := ixMap.Search(context.Background(), SearchRequest{Query: "yfh"}, true, nil)
	if rRevived.TotalMatches != 1 || rRevived.Results[0].FullPath != `C:\FolderDest\已复活文件.log` {
		t.Fatalf("revived base FRN pinyin search = %+v", rRevived)
	}
	rDel := ixMap.Search(context.Background(), SearchRequest{Query: "item_resource_payload_000000.dat"}, true, nil)
	if rDel.TotalMatches != 0 {
		t.Fatalf("deleted base node still returned: %+v", rDel)
	}

	// Run concurrent Searches alongside incremental reads and SaveAndRemap.
	var searchErrs atomic.Int32
	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	for g := 0; g < 3; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stopCh:
					return
				default:
					r := ixMap.Search(context.Background(), SearchRequest{Query: "NestedChild"}, true, nil)
					if len(r.Results) > 0 && r.Results[0].FullPath == "" {
						searchErrs.Add(1)
					}
				}
			}
		}()
	}

	if err := ixMap.SaveAndRemap(snapPath); err != nil {
		close(stopCh)
		wg.Wait()
		t.Fatalf("SaveAndRemap: %v", err)
	}
	close(stopCh)
	wg.Wait()
	if searchErrs.Load() != 0 {
		t.Fatalf("concurrent Search saw %d errors", searchErrs.Load())
	}

	_, postDelta, _ := ixMap.MappingStats()
	if postDelta != 0 || !ixMap.volumes[0].IsMapped() {
		t.Fatalf("expected post-SaveAndRemap delta=0 and IsMapped=true, got delta=%d mapped=%v", postDelta, ixMap.volumes[0].IsMapped())
	}
	rPost := ixMap.Search(context.Background(), SearchRequest{Query: `delta_moved_报告.txt`}, true, nil)
	if rPost.TotalMatches != 1 || rPost.Results[0].FullPath != `C:\FolderDest\delta_moved_报告.txt` {
		t.Fatalf("post-remap search failed: %+v", rPost)
	}
	if ixMap.frecency[strings.ToLower(`C:\FolderA\NestedChild.txt`)] != 1 {
		t.Fatalf("expected frecency preserved across SaveAndRemap, got %+v", ixMap.frecency)
	}

	// Unmap via Close() and confirm Windows releases file lock immediately for os.Remove.
	ixMap.mu.RLock()
	reg := ixMap.volumes[0].region
	ixMap.mu.RUnlock()
	ixMap.Close()
	if reg.RefCount() != 0 {
		t.Fatalf("expected mmapRegion RefCount == 0 after Close, got %d", reg.RefCount())
	}
	if err := os.Remove(snapPath); err != nil {
		t.Fatalf("os.Remove after mmap Close failed: %v", err)
	}
}

func TestAntiHighFrequencyDiskWritePolicy(t *testing.T) {
	fake := &fakeUSNSource{
		vols: []usn.VolumeInfo{
			{Letter: 'Y', Label: "Fast", Serial: 777, JournalID: 12, NextUsn: 100, RootFRN: 5},
		},
		recs: map[byte][]usn.Record{
			'Y': {
				{FRN: 10, ParentFRN: 5, Attrs: fileAttrDirectory, Name: "Work"},
				{FRN: 11, ParentFRN: 10, Attrs: 0x20, Name: "baseline.txt"},
			},
		},
		events:  map[byte][]usn.USNEvent{},
		nextUsn: map[byte]int64{'Y': 100},
	}

	snapPath := filepath.Join(t.TempDir(), "anti-write.bin")
	mgr := NewManager(Options{
		SnapshotPath:            snapPath,
		SourceOverride:          fake,
		DisableDefaultUserRoots: true,
		EnableNTFS:              true,
		EnablePinyin:            false,
		USNPollInterval:         20 * time.Millisecond,
		MinMergeInterval:        450 * time.Millisecond,
		MaxDirtyAge:             2 * time.Second,
		MergeQuietPeriod:        120 * time.Millisecond,
		EmergencyMergeCooldown:  200 * time.Millisecond,
		MinMergeDeltaNodes:      5,
		MaxDeltaNodes:           100,
	})
	if err := mgr.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := mgr.Stats()
		if st.TotalFiles >= 1 && st.MappedBytes > 0 && mgr.PersistCount() >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := mgr.Stats(); st.MappedBytes == 0 || mgr.PersistCount() != 1 {
		mgr.Stop()
		t.Fatalf("expected 1 initial persist and mappedBytes > 0, got stats=%+v persist=%d", st, mgr.PersistCount())
	}

	// 1. Small bursts under MinMergeDeltaNodes and inside MinMergeInterval must stay in delta without writing disk.
	fake.mu.Lock()
	fake.events['Y'] = []usn.USNEvent{
		{FRN: 20, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 101, Name: "small_1.txt"},
		{FRN: 21, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 102, Name: "small_2.txt"},
	}
	fake.nextUsn['Y'] = 102
	fake.mu.Unlock()

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Search(context.Background(), SearchRequest{Query: "small_2.txt"}).TotalMatches == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mgr.RecordLaunch(`Y:\Work\small_2.txt`)
	time.Sleep(160 * time.Millisecond)
	if mgr.PersistCount() != 1 {
		mgr.Stop()
		t.Fatalf("small USN burst + RecordLaunch triggered unexpected disk rewrite: persist=%d", mgr.PersistCount())
	}

	// 2. Reach MinMergeDeltaNodes and wait past quiet + MinMergeInterval -> exactly one merge/remap.
	fake.mu.Lock()
	fake.events['Y'] = []usn.USNEvent{
		{FRN: 22, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 103, Name: "merge_3.txt"},
		{FRN: 23, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 104, Name: "merge_4.txt"},
		{FRN: 24, ParentFRN: 10, Attrs: 0x20, Reason: usn.ReasonFileCreate, Usn: 105, Name: "merge_final.txt"},
	}
	fake.nextUsn['Y'] = 105
	fake.mu.Unlock()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.PersistCount() >= 2 && mgr.Stats().DeltaNodes == 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if st := mgr.Stats(); mgr.PersistCount() != 2 || st.DeltaNodes != 0 || st.MappedBytes == 0 {
		mgr.Stop()
		t.Fatalf("expected single scheduled merge/remap: persist=%d stats=%+v", mgr.PersistCount(), st)
	}
	mgr.Stop()

	// 3. Clean restart & exit with 0 changes must perform ZERO disk writes.
	mgr2 := NewManager(Options{
		SnapshotPath:            snapPath,
		SourceOverride:          fake,
		DisableDefaultUserRoots: true,
		EnableNTFS:              true,
		USNPollInterval:         25 * time.Millisecond,
	})
	if err := mgr2.Start(); err != nil {
		t.Fatalf("mgr2.Start: %v", err)
	}
	time.Sleep(120 * time.Millisecond)
	if r := mgr2.Search(context.Background(), SearchRequest{Query: "merge_final.txt"}); r.TotalMatches != 1 {
		mgr2.Stop()
		t.Fatalf("merged delta missing on restart: %+v", r)
	}
	mgr2.Stop()
	if mgr2.PersistCount() != 0 {
		t.Fatalf("expected 0 disk writes on clean exit with no changes, got %d", mgr2.PersistCount())
	}
}
