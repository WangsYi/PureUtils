//go:build windows

package engine

import (
	"context"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"

	"pureutils/plugins/purefind/usn"
)

const userFRNBase uint64 = 1 << 56

// DefaultUserRoots returns standard non-admin folders indexed in fallback mode
// (Start Menu Programs, Desktop, Documents, Downloads).
func DefaultUserRoots() []string {
	var candidates []string
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		candidates = append(candidates, filepath.Join(pd, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		candidates = append(candidates, filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, "Desktop"),
			filepath.Join(home, "Documents"),
			filepath.Join(home, "Downloads"),
		)
	}
	return dedupeExistingDirs(candidates)
}

func dedupeExistingDirs(dirs []string) []string {
	cleaned := make([]string, 0, len(dirs))
	seen := make(map[string]struct{}, len(dirs))
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		abs = filepath.Clean(abs)
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			continue
		}
		key := strings.ToLower(abs)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, abs)
	}
	// Drop child paths whose ancestor is already included in cleaned.
	var out []string
	for _, d := range cleaned {
		ld := strings.ToLower(d)
		covered := false
		for _, other := range cleaned {
			lo := strings.ToLower(other)
			if len(lo) < len(ld) && (strings.HasSuffix(lo, `\`) && strings.HasPrefix(ld, lo) ||
				!strings.HasSuffix(lo, `\`) && strings.HasPrefix(ld, lo+`\`)) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, d)
		}
	}
	return out
}

type dirWatcher struct {
	root      string
	index     *Index
	nextFRN   *atomic.Uint64
	enablePy  bool
	excludes  map[string]struct{}
	onMutated func()

	mu        sync.Mutex
	pathToFRN map[string]uint64

	stopEv windows.Handle
	closed atomic.Bool
	wg     sync.WaitGroup
}

func scanDirectoryIntoVolume(
	ctx context.Context,
	root string,
	nextFRN *atomic.Uint64,
	enablePinyin bool,
	excludes map[string]struct{},
) (*VolumeIndex, map[string]uint64, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, nil, err
	}
	absRoot = filepath.Clean(absRoot)
	rootFRN := nextFRN.Add(1)
	vi := NewVolumeIndex(usn.VolumeInfo{
		Letter:  0,
		Label:   filepath.Base(absRoot),
		RootFRN: rootFRN,
	}, absRoot, false)

	pathToFRN := map[string]uint64{
		strings.ToLower(absRoot): rootFRN,
	}

	var recs []usn.Record
	flush := func() {
		if len(recs) > 0 {
			vi.AddBulkRecords(recs, enablePinyin)
			recs = recs[:0]
		}
	}

	walkErr := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		clean := filepath.Clean(path)
		if strings.EqualFold(clean, absRoot) {
			return nil
		}
		name := d.Name()
		lower := strings.ToLower(name)
		isDir := d.IsDir()
		if isDir && excludes != nil {
			if _, skip := excludes[lower]; skip {
				return filepath.SkipDir
			}
		}
		parentKey := strings.ToLower(filepath.Dir(clean))
		parentFRN, ok := pathToFRN[parentKey]
		if !ok {
			parentFRN = rootFRN
		}
		frn := nextFRN.Add(1)
		pathToFRN[strings.ToLower(clean)] = frn

		var attrs uint32
		if isDir {
			attrs |= fileAttrDirectory
		}
		if strings.HasPrefix(name, ".") {
			attrs |= fileAttrHidden
		}
		recs = append(recs, usn.Record{
			FRN:       frn,
			ParentFRN: parentFRN,
			Attrs:     attrs,
			Name:      name,
		})
		if len(recs) >= 2048 {
			flush()
		}
		return nil
	})
	flush()
	if walkErr != nil && ctx != nil && ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	vi.FinishBulkLoad(excludes)
	return vi, pathToFRN, nil
}

func startDirWatcher(
	ctx context.Context,
	root string,
	idx *Index,
	pathToFRN map[string]uint64,
	nextFRN *atomic.Uint64,
	enablePinyin bool,
	excludes map[string]struct{},
	onMutated func(),
) (*dirWatcher, error) {
	ptr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		ptr,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return nil, err
	}
	stopEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}

	w := &dirWatcher{
		root:      root,
		index:     idx,
		nextFRN:   nextFRN,
		enablePy:  enablePinyin,
		excludes:  excludes,
		onMutated: onMutated,
		pathToFRN: pathToFRN,
		stopEv:    stopEv,
	}
	w.wg.Add(1)
	go w.loop(ctx, h)
	return w, nil
}

func (w *dirWatcher) Stop() {
	if w == nil || w.closed.Swap(true) {
		return
	}
	_ = windows.SetEvent(w.stopEv)
	w.wg.Wait()
	_ = windows.CloseHandle(w.stopEv)
}

func (w *dirWatcher) loop(ctx context.Context, h windows.Handle) {
	defer func() {
		_ = windows.CloseHandle(h)
		w.wg.Done()
	}()

	ioEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	defer windows.CloseHandle(ioEv)

	const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME
	buf := make([]byte, 64*1024)
	var oldRenameRel string

	for {
		if w.closed.Load() || (ctx != nil && ctx.Err() != nil) {
			return
		}
		_ = windows.ResetEvent(ioEv)
		var ov windows.Overlapped
		ov.HEvent = ioEv
		var returned uint32
		err := windows.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), true, mask, &returned, &ov, 0)
		if err != nil && err != windows.ERROR_IO_PENDING {
			return
		}
		ev, werr := windows.WaitForMultipleObjects([]windows.Handle{ioEv, w.stopEv}, false, windows.INFINITE)
		if werr != nil || ev != windows.WAIT_OBJECT_0 || w.closed.Load() {
			_ = windows.CancelIoEx(h, &ov)
			var dummy uint32
			_ = windows.GetOverlappedResult(h, &ov, &dummy, true)
			return
		}
		if gerr := windows.GetOverlappedResult(h, &ov, &returned, false); gerr != nil || returned == 0 {
			continue
		}

		evs := w.processBuffer(buf[:returned], &oldRenameRel)
		if len(evs) > 0 {
			w.index.MutateVolume(0, w.root, func(vi *VolumeIndex) {
				vi.ApplyUSNEvents(evs, w.enablePy, w.excludes)
			})
			if w.onMutated != nil {
				w.onMutated()
			}
		}
	}
}

func (w *dirWatcher) processBuffer(buf []byte, oldRenameRel *string) []usn.USNEvent {
	w.mu.Lock()
	defer w.mu.Unlock()

	var events []usn.USNEvent
	off := 0
	for off+12 <= len(buf) {
		nextOff := int(binary.LittleEndian.Uint32(buf[off : off+4]))
		action := binary.LittleEndian.Uint32(buf[off+4 : off+8])
		nameLen := int(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
		if off+12+nameLen > len(buf) {
			break
		}
		rel := decodeUTF16Slice(buf[off+12 : off+12+nameLen])
		if rel != "" {
			fullPath := filepath.Clean(filepath.Join(w.root, rel))
			key := strings.ToLower(fullPath)
			parentKey := strings.ToLower(filepath.Dir(fullPath))
			base := filepath.Base(fullPath)

			switch action {
			case windows.FILE_ACTION_RENAMED_OLD_NAME:
				*oldRenameRel = fullPath

			case windows.FILE_ACTION_RENAMED_NEW_NAME:
				oldFull := *oldRenameRel
				*oldRenameRel = ""
				if w.isExcludedPath(rel) {
					if frn, ok := w.removeSubtree(oldFull); ok {
						events = append(events, usn.USNEvent{FRN: frn, Reason: usn.ReasonFileDelete, Name: filepath.Base(oldFull)})
					}
					break
				}
				pFRN := w.ensureAncestors(parentKey, &events)
				oldKey := strings.ToLower(oldFull)
				frn, ok := w.pathToFRN[oldKey]
				if !ok {
					frn = w.nextFRN.Add(1)
				} else {
					delete(w.pathToFRN, oldKey)
				}
				w.pathToFRN[key] = frn
				attrs := probeAttrs(fullPath)
				events = append(events, usn.USNEvent{
					FRN:       frn,
					ParentFRN: pFRN,
					Attrs:     attrs,
					Reason:    usn.ReasonRenameNewName,
					Name:      base,
				})

			case windows.FILE_ACTION_ADDED:
				if w.isExcludedPath(rel) {
					break
				}
				pFRN := w.ensureAncestors(parentKey, &events)
				frn, ok := w.pathToFRN[key]
				if !ok {
					frn = w.nextFRN.Add(1)
					w.pathToFRN[key] = frn
				}
				attrs := probeAttrs(fullPath)
				events = append(events, usn.USNEvent{
					FRN:       frn,
					ParentFRN: pFRN,
					Attrs:     attrs,
					Reason:    usn.ReasonFileCreate,
					Name:      base,
				})

			case windows.FILE_ACTION_REMOVED:
				if frn, ok := w.removeSubtree(fullPath); ok {
					events = append(events, usn.USNEvent{
						FRN:    frn,
						Reason: usn.ReasonFileDelete,
						Name:   base,
					})
				}
			}
		}

		if nextOff == 0 {
			break
		}
		off += nextOff
	}
	return events
}

func (w *dirWatcher) isExcludedPath(rel string) bool {
	if len(w.excludes) == 0 {
		return false
	}
	parts := strings.FieldsFunc(strings.ToLower(rel), func(r rune) bool { return r == '\\' || r == '/' })
	for i := 0; i < len(parts); i++ {
		if _, skip := w.excludes[parts[i]]; skip {
			return true
		}
	}
	return false
}

func (w *dirWatcher) ensureAncestors(parentKey string, events *[]usn.USNEvent) uint64 {
	if frn, ok := w.pathToFRN[parentKey]; ok {
		return frn
	}
	rootKey := strings.ToLower(filepath.Clean(w.root))
	if parentKey == rootKey || len(parentKey) <= len(rootKey) {
		return w.pathToFRN[rootKey]
	}
	gpKey := strings.ToLower(filepath.Dir(parentKey))
	gpFRN := w.ensureAncestors(gpKey, events)
	frn := w.nextFRN.Add(1)
	w.pathToFRN[parentKey] = frn
	*events = append(*events, usn.USNEvent{
		FRN:       frn,
		ParentFRN: gpFRN,
		Attrs:     fileAttrDirectory,
		Reason:    usn.ReasonFileCreate,
		Name:      filepath.Base(parentKey),
	})
	return frn
}

func (w *dirWatcher) removeSubtree(fullPath string) (uint64, bool) {
	if fullPath == "" {
		return 0, false
	}
	key := strings.ToLower(filepath.Clean(fullPath))
	frn, ok := w.pathToFRN[key]
	delete(w.pathToFRN, key)
	prefix := key + `\`
	for k := range w.pathToFRN {
		if strings.HasPrefix(k, prefix) {
			delete(w.pathToFRN, k)
		}
	}
	return frn, ok
}

func probeAttrs(fullPath string) uint32 {
	info, err := os.Lstat(fullPath)
	if err != nil {
		return 0
	}
	var attrs uint32
	if info.IsDir() {
		attrs |= fileAttrDirectory
	}
	if strings.HasPrefix(info.Name(), ".") {
		attrs |= fileAttrHidden
	}
	return attrs
}

func decodeUTF16Slice(raw []byte) string {
	if len(raw) < 2 {
		return ""
	}
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	return windows.UTF16ToString(u16)
}

func _keepUnsafeImportUnusedCheck() { _ = unsafe.Sizeof(0) }
