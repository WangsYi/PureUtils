package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func seedParallelFiles(t *testing.T, count int) (string, map[string][]byte, time.Time) {
	t.Helper()
	root := t.TempDir()
	src := filepath.Join(root, "bundle")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte, count)
	mtime := time.Date(2025, 9, 10, 11, 12, 0, 0, time.Local)
	for i := 0; i < count; i++ {
		sub := fmt.Sprintf("sub%02d", i%5)
		name := fmt.Sprintf("%s/item_%03d.bin", sub, i)
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		size := 1024 + (i%11)*4096
		payload := bytes.Repeat([]byte{byte('A' + i%26), byte(i), byte(i >> 3), '\n'}, size/4)
		files[name] = payload
		if err := os.WriteFile(p, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return src, files, mtime
}

func TestParallelExtractionZipAnd7zAndCancel(t *testing.T) {
	src, files, mtime := seedParallelFiles(t, 45)
	rootName := filepath.Base(src)

	for _, format := range []Format{FormatZip, Format7z} {
		t.Run(string(format), func(t *testing.T) {
			arcPath := filepath.Join(t.TempDir(), "many"+format.Extension())
			if err := Create(context.Background(), arcPath, []string{src}, CreateOptions{
				Format:  format,
				Level:   LevelDefault,
				Threads: 4,
			}); err != nil {
				t.Fatalf("Create %s: %v", format, err)
			}

			a, err := Open(arcPath, OpenOptions{})
			if err != nil {
				t.Fatalf("Open %s: %v", format, err)
			}
			defer a.Close()

			var mu sync.Mutex
			var lastProg Progress
			monotonic := true
			if err := a.Test(context.Background(), func(p Progress) {
				mu.Lock()
				if p.DoneBytes < lastProg.DoneBytes {
					monotonic = false
				}
				lastProg = p
				mu.Unlock()
			}); err != nil {
				t.Fatalf("Test %s: %v", format, err)
			}
			if !monotonic || (lastProg.TotalBytes > 0 && lastProg.DoneBytes != lastProg.TotalBytes) {
				t.Fatalf("Test progress invalid: monotonic=%v last=%+v", monotonic, lastProg)
			}

			dest := filepath.Join(t.TempDir(), "out")
			lastProg = Progress{}
			monotonic = true
			res, err := a.Extract(context.Background(), ExtractOptions{
				Dest:         dest,
				Overwrite:    OverwriteAll,
				PreserveTime: true,
				Progress: func(p Progress) {
					mu.Lock()
					if p.DoneBytes < lastProg.DoneBytes {
						monotonic = false
					}
					lastProg = p
					mu.Unlock()
				},
			})
			if err != nil {
				t.Fatalf("Extract %s: %v", format, err)
			}
			if res.Files != len(files) {
				t.Fatalf("extracted %d files, want %d", res.Files, len(files))
			}
			if !monotonic || (lastProg.TotalBytes > 0 && lastProg.DoneBytes != lastProg.TotalBytes) {
				t.Fatalf("Extract progress invalid: monotonic=%v last=%+v", monotonic, lastProg)
			}
			for rel, want := range files {
				p := filepath.Join(dest, rootName, filepath.FromSlash(rel))
				got, err := os.ReadFile(p)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("mismatch %s: len=%d want=%d err=%v", rel, len(got), len(want), err)
				}
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				diff := fi.ModTime().Sub(mtime)
				if diff < 0 {
					diff = -diff
				}
				if diff > 2*time.Second {
					t.Fatalf("mtime %s = %v, want ~%v", rel, fi.ModTime(), mtime)
				}
			}

			// Verify OverwriteRename preserves unique paths across concurrent workers.
			resRename, err := a.Extract(context.Background(), ExtractOptions{
				Dest:      dest,
				Overwrite: OverwriteRename,
			})
			if err != nil {
				t.Fatalf("Extract OverwriteRename %s: %v", format, err)
			}
			if resRename.Files != len(files) {
				t.Fatalf("OverwriteRename files=%d, want %d", resRename.Files, len(files))
			}
			if _, err := os.Stat(filepath.Join(dest, rootName, "sub00", "item_000 (2).bin")); err != nil {
				t.Fatalf("missing renamed file: %v", err)
			}

			// Verify mid-flight cancellation aborts deterministically via OnConflict.
			cctx, cancel := context.WithCancel(context.Background())
			var conflicts int
			_, cerr := a.Extract(cctx, ExtractOptions{
				Dest:      dest,
				Overwrite: OverwriteAsk,
				OnConflict: func(string, os.FileInfo, Entry) OverwriteMode {
					conflicts++
					if conflicts >= 3 {
						cancel()
					}
					return OverwriteSkip
				},
			})
			if !errors.Is(cerr, ErrCanceled) {
				t.Fatalf("expected ErrCanceled on mid-flight cancel, got %v", cerr)
			}
		})
	}
}
