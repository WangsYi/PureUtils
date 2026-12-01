//go:build windows

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	if len(pq.Tokens) != 3 {
		t.Fatalf("expected 3 positive tokens, got %+v", pq.Tokens)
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
	if got := vi.BuildPath(vi.FRNToIdx[12]); got != `D:\Projects\PureUtils\截图预览.png` {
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

	if got := vi.BuildPath(vi.FRNToIdx[12]); got != `D:\Projects\moved_shot.png` {
		t.Fatalf("renamed/moved path = %q", got)
	}
	resDel := ix.Search(context.Background(), SearchRequest{Query: "draft.md"}, true, nil)
	if resDel.TotalMatches != 0 {
		t.Fatalf("expected deleted draft.md gone, got %+v", resDel)
	}

	// Compaction check
	vi.Compact()
	if vi.DeletedCount != 0 || vi.BuildPath(vi.FRNToIdx[12]) != `D:\Projects\moved_shot.png` {
		t.Fatalf("post-Compact mismatch: deleted=%d path=%q", vi.DeletedCount, vi.BuildPath(vi.FRNToIdx[12]))
	}

	// Snapshot save/load + corruption detection
	snapPath := filepath.Join(t.TempDir(), "find-index.bin")
	ix.RecordLaunch(`D:\Projects\moved_shot.png`)
	if err := ix.SaveSnapshot(snapPath); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	ix2 := NewIndex()
	if err := ix2.LoadSnapshot(snapPath); err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	res2 := ix2.Search(context.Background(), SearchRequest{Query: "moved_shot"}, true, nil)
	if res2.TotalMatches != 1 || res2.Results[0].FullPath != `D:\Projects\moved_shot.png` {
		t.Fatalf("post-snapshot search = %+v", res2)
	}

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
	if memBytes > 25*1024*1024 {
		t.Fatalf("100k node arena footprint too high: %d bytes", memBytes)
	}

	resp := ix.Search(context.Background(), SearchRequest{
		Query:      "PureFindBenchmarkNeedle",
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
