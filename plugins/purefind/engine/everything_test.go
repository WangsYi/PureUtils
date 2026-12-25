//go:build windows

package engine

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pureutils/plugins/purefind/usn"
)

func TestEverythingQueryOperatorsAndColumnSorting(t *testing.T) {
	vi := NewVolumeIndex(usn.VolumeInfo{Letter: 'E', RootFRN: 5}, `E:\`, true)
	vi.AddBulkRecords([]usn.Record{
		{FRN: 10, ParentFRN: 5, Attrs: 0x10, Name: "Docs"},
		{FRN: 11, ParentFRN: 5, Attrs: 0x10, Name: "Projects"},
		{FRN: 20, ParentFRN: 10, Attrs: 0x20, Name: "Report.pdf"},
		{FRN: 21, ParentFRN: 10, Attrs: 0x20, Name: "report_draft.txt"},
		{FRN: 22, ParentFRN: 11, Attrs: 0x20, Name: "main.go"},
		{FRN: 23, ParentFRN: 11, Attrs: 0x20, Name: "domain.go"},
		{FRN: 24, ParentFRN: 11, Attrs: 0x20, Name: "video.mp4"},
	}, true)
	vi.FinishBulkLoad(nil)

	ix := NewIndex()
	ix.SetVolumes([]*VolumeIndex{vi})

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, now.Location())
	oldTime := time.Date(2024, 5, 1, 8, 0, 0, 0, now.Location())

	metaMap := map[string]FileMeta{
		`E:\Docs`:                  {IsDir: true, ModTime: oldTime, OK: true},
		`E:\Projects`:              {IsDir: true, ModTime: today, OK: true},
		`E:\Docs\Report.pdf`:       {Size: 2 << 20, ModTime: today, OK: true},
		`E:\Docs\report_draft.txt`: {Size: 512, ModTime: oldTime, OK: true},
		`E:\Projects\main.go`:      {Size: 4096, ModTime: today, OK: true},
		`E:\Projects\domain.go`:    {Size: 8192, ModTime: oldTime, OK: true},
		`E:\Projects\video.mp4`:    {Size: 20 << 20, ModTime: today, OK: true},
	}
	lookup := func(p string) FileMeta { return metaMap[p] }

	// 1. OR operator (`|` and spaced `|`).
	r := ix.Search(context.Background(), SearchRequest{Query: "Report.pdf|video.mp4"}, true, lookup)
	if r.TotalMatches != 2 {
		t.Fatalf("OR query got %d matches: %+v", r.TotalMatches, r.Results)
	}
	r = ix.Search(context.Background(), SearchRequest{Query: "Report.pdf | video.mp4"}, true, lookup)
	if r.TotalMatches != 2 {
		t.Fatalf("spaced OR query got %d matches: %+v", r.TotalMatches, r.Results)
	}

	// 2. MatchCase.
	r = ix.Search(context.Background(), SearchRequest{Query: "Report", MatchCase: true}, true, lookup)
	if r.TotalMatches != 1 || r.Results[0].Name != "Report.pdf" {
		t.Fatalf("MatchCase got %+v, want only Report.pdf", r.Results)
	}

	// 3. MatchWholeWord (`main` must match `main.go` and NOT `domain.go`).
	r = ix.Search(context.Background(), SearchRequest{Query: "main", MatchWholeWord: true}, true, lookup)
	if r.TotalMatches != 1 || r.Results[0].Name != "main.go" {
		t.Fatalf("MatchWholeWord got %+v, want only main.go", r.Results)
	}

	// 4. MatchPath (`Projects` matches files inside E:\Projects).
	r = ix.Search(context.Background(), SearchRequest{Query: "Projects go", MatchPath: true}, true, lookup)
	if r.TotalMatches != 2 {
		t.Fatalf("MatchPath got %d matches: %+v", r.TotalMatches, r.Results)
	}

	// 5. Regex & invalid regex error feedback.
	r = ix.Search(context.Background(), SearchRequest{Query: `^report.*\.(pdf|txt)$`, UseRegex: true}, true, lookup)
	if r.TotalMatches != 2 || r.QueryError != "" {
		t.Fatalf("Regex query got %d err=%q", r.TotalMatches, r.QueryError)
	}
	r = ix.Search(context.Background(), SearchRequest{Query: `[unclosed`, UseRegex: true}, true, lookup)
	if r.QueryError == "" {
		t.Fatal("expected QueryError for invalid regex")
	}

	// 6. Size filter (`size:>1mb` -> Report.pdf + video.mp4; `size:1kb..10kb` -> main.go + domain.go).
	r = ix.Search(context.Background(), SearchRequest{Query: "size:>1mb"}, true, lookup)
	if r.TotalMatches != 2 {
		t.Fatalf("size:>1mb got %d: %+v", r.TotalMatches, r.Results)
	}
	r = ix.Search(context.Background(), SearchRequest{Query: "size:1kb..10kb"}, true, lookup)
	if r.TotalMatches != 2 {
		t.Fatalf("size:1kb..10kb got %d: %+v", r.TotalMatches, r.Results)
	}

	// 7. Date Modified filter (`dm:today`).
	r = ix.Search(context.Background(), SearchRequest{Query: "file: dm:today"}, true, lookup)
	if r.TotalMatches != 3 {
		t.Fatalf("file: dm:today got %d: %+v", r.TotalMatches, r.Results)
	}

	// 8. Length filter (`len:>12` -> report_draft.txt).
	r = ix.Search(context.Background(), SearchRequest{Query: "len:>12"}, true, lookup)
	if r.TotalMatches != 1 || r.Results[0].Name != "report_draft.txt" {
		t.Fatalf("len:>12 got %+v", r.Results)
	}

	// 9. Column sorting: SortExt (asc -> dirs first, then go, mp4, pdf, txt), SortSize (desc -> video.mp4 first), SortModTime (desc -> today items first).
	rExt := ix.Search(context.Background(), SearchRequest{Query: "file:", SortBy: SortExt, SortDesc: false}, true, lookup)
	if len(rExt.Results) != 5 || rExt.Results[0].Name != "domain.go" || rExt.Results[4].Name != "report_draft.txt" {
		t.Fatalf("SortExt asc order unexpected: %+v", rExt.Results)
	}
	rSize := ix.Search(context.Background(), SearchRequest{SortBy: SortSize, SortDesc: true}, true, lookup)
	if len(rSize.Results) != 7 || rSize.Results[0].Name != "video.mp4" || rSize.Results[1].Name != "Report.pdf" || !rSize.Results[len(rSize.Results)-1].IsDir {
		t.Fatalf("SortSize desc unexpected: %+v", rSize.Results)
	}
	rMod := ix.Search(context.Background(), SearchRequest{Query: "file:", SortBy: SortModTime, SortDesc: true}, true, lookup)
	if len(rMod.Results) != 5 || !rMod.Results[0].ModTime.Equal(today) || !rMod.Results[4].ModTime.Equal(oldTime) {
		t.Fatalf("SortModTime desc unexpected: %+v", rMod.Results)
	}
}

func TestDeletedDirectoryOrphansNeverReparentToRoot(t *testing.T) {
	vi := NewVolumeIndex(usn.VolumeInfo{Letter: 'C', RootFRN: 5, JournalID: 1, NextUsn: 10}, `C:\`, true)
	vi.AddBulkRecords([]usn.Record{
		{FRN: 100, ParentFRN: 5, Attrs: 0x10, Name: "Staging1"},
		{FRN: 101, ParentFRN: 100, Attrs: 0x10, Name: "Sub"},
		{FRN: 102, ParentFRN: 101, Attrs: 0x20, Name: "misc.exe"},
		{FRN: 200, ParentFRN: 5, Attrs: 0x10, Name: "Staging2"},
		{FRN: 201, ParentFRN: 200, Attrs: 0x20, Name: "misc.exe"},
		{FRN: 300, ParentFRN: 5, Attrs: 0x10, Name: "Keep"},
		{FRN: 301, ParentFRN: 300, Attrs: 0x20, Name: "alive.exe"},
	}, true)
	vi.FinishBulkLoad(nil)

	ix := NewIndex()
	ix.SetVolumes([]*VolumeIndex{vi})

	// Delete parent directories Staging1 and Staging2 via USN without child delete events.
	ix.MutateVolume('C', "", func(v *VolumeIndex) {
		v.ApplyUSNEvents([]usn.USNEvent{
			{FRN: 100, ParentFRN: 5, Attrs: 0x10, Reason: usn.ReasonFileDelete, Usn: 20, Name: "Staging1"},
			{FRN: 200, ParentFRN: 5, Attrs: 0x10, Reason: usn.ReasonFileDelete, Usn: 21, Name: "Staging2"},
		}, true, nil)
	})

	// 1. Even BEFORE Compact/SaveAndRemap, deleted-directory descendants must not show up at C:\misc.exe.
	r := ix.Search(context.Background(), SearchRequest{Query: "misc.exe"}, true, nil)
	if len(r.Results) != 0 {
		t.Fatalf("expected 0 orphan results before compact, got %+v", r.Results)
	}

	// 2. Streaming SaveAndRemap (snapshot v4) must prune orphaned subtrees rather than re-parenting to C:\.
	snapPath := filepath.Join(t.TempDir(), "orphan-prune.bin")
	if err := ix.SaveAndRemap(snapPath); err != nil {
		t.Fatalf("SaveAndRemap: %v", err)
	}
	defer ix.Close()

	rAfterSnap := ix.Search(context.Background(), SearchRequest{Query: "misc.exe"}, true, nil)
	if len(rAfterSnap.Results) != 0 {
		t.Fatalf("expected 0 orphan results after SaveAndRemap, got %+v", rAfterSnap.Results)
	}
	rAlive := ix.Search(context.Background(), SearchRequest{Query: "alive.exe"}, true, nil)
	if len(rAlive.Results) != 1 || rAlive.Results[0].FullPath != `C:\Keep\alive.exe` {
		t.Fatalf("alive.exe corrupted after SaveAndRemap: %+v", rAlive.Results)
	}

	// 3. In-memory Compact() must also prune orphaned subtrees rather than re-parenting to C:\.
	ix.MutateVolume('C', "", func(v *VolumeIndex) {
		v.ApplyUSNEvents([]usn.USNEvent{
			{FRN: 300, ParentFRN: 5, Attrs: 0x10, Reason: usn.ReasonFileDelete, Usn: 30, Name: "Keep"},
		}, true, nil)
		v.Compact()
	})
	if r2 := ix.Search(context.Background(), SearchRequest{Query: "alive.exe"}, true, nil); len(r2.Results) != 0 {
		t.Fatalf("expected alive.exe pruned after parent delete + Compact, got %+v", r2.Results)
	}

	// 4. Stale v3 snapshot files from older versions must be rejected so corrupted indexes rebuild cleanly.
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint32(raw[8:12], 3)
	v3Path := filepath.Join(t.TempDir(), "stale-v3.bin")
	if err := os.WriteFile(v3Path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	ix3 := NewIndex()
	if err := ix3.LoadSnapshot(v3Path); err == nil {
		ix3.Close()
		t.Fatal("expected stale v3 snapshot to be rejected by v4 loader")
	}
}
