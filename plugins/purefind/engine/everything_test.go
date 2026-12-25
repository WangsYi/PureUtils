//go:build windows

package engine

import (
	"context"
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
