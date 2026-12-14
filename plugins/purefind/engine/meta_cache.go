//go:build windows

package engine

import (
	"container/list"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const metaCacheCapacity = 8192

type metaCacheEntry struct {
	key  string
	meta FileMeta
}

// MetaCache asynchronously resolves and caches file size and modification timestamps
// for visible list rows so MFT indexing and initial rendering never block on disk stat calls.
type MetaCache struct {
	mu      sync.Mutex
	items   map[string]*list.Element
	lru     *list.List
	pending map[string]struct{}

	queue     chan string
	onUpdated func()
	closed    atomic.Bool
	closeCh   chan struct{}
	wg        sync.WaitGroup

	debMu sync.Mutex
	timer *time.Timer
}

// NewMetaCache creates an async lazy metadata cache invoking onUpdated after batches complete.
func NewMetaCache(onUpdated func()) *MetaCache {
	mc := &MetaCache{
		items:     make(map[string]*list.Element, 512),
		lru:       list.New(),
		pending:   make(map[string]struct{}),
		queue:     make(chan string, 512),
		onUpdated: onUpdated,
		closeCh:   make(chan struct{}),
	}
	for i := 0; i < 2; i++ {
		mc.wg.Add(1)
		go mc.worker()
	}
	return mc
}

// Lookup returns cached metadata if available, or schedules a background stat lookup.
func (mc *MetaCache) Lookup(path string) (FileMeta, bool) {
	if mc == nil || path == "" {
		return FileMeta{}, false
	}
	key := strings.ToLower(path)

	mc.mu.Lock()
	if el, ok := mc.items[key]; ok {
		mc.lru.MoveToFront(el)
		ent := el.Value.(metaCacheEntry)
		mc.mu.Unlock()
		return ent.meta, true
	}
	if !mc.closed.Load() {
		if _, queued := mc.pending[key]; !queued {
			mc.pending[key] = struct{}{}
			select {
			case mc.queue <- path:
			default:
				delete(mc.pending, key)
			}
		}
	}
	mc.mu.Unlock()
	return FileMeta{}, false
}

// LookupCached returns already-cached metadata without scheduling background work.
func (mc *MetaCache) LookupCached(path string) FileMeta {
	if mc == nil || path == "" {
		return FileMeta{}
	}
	key := strings.ToLower(path)
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if el, ok := mc.items[key]; ok {
		return el.Value.(metaCacheEntry).meta
	}
	return FileMeta{}
}

// LookupSync resolves metadata synchronously when sorting explicitly by Size or ModTime.
func (mc *MetaCache) LookupSync(path string) FileMeta {
	if m, ok := mc.Lookup(path); ok {
		return m
	}
	m := statFileMeta(path)
	if mc != nil && m.OK {
		mc.put(strings.ToLower(path), m)
	}
	return m
}

// Invalidate clears a cached path (e.g. after rename/delete).
func (mc *MetaCache) Invalidate(path string) {
	if mc == nil || path == "" {
		return
	}
	key := strings.ToLower(path)
	mc.mu.Lock()
	if el, ok := mc.items[key]; ok {
		mc.lru.Remove(el)
		delete(mc.items, key)
	}
	mc.mu.Unlock()
}

// Clear drops all cached file metadata entries so idle resident memory shrinks cleanly.
func (mc *MetaCache) Clear() {
	if mc == nil {
		return
	}
	mc.mu.Lock()
	mc.items = make(map[string]*list.Element)
	mc.lru.Init()
	mc.pending = make(map[string]struct{})
	mc.mu.Unlock()
}

// Close stops background workers and cancels any pending debounce timer.
func (mc *MetaCache) Close() {
	if mc == nil || mc.closed.Swap(true) {
		return
	}
	close(mc.closeCh)
	mc.wg.Wait()
	mc.debMu.Lock()
	if mc.timer != nil {
		mc.timer.Stop()
		mc.timer = nil
	}
	mc.debMu.Unlock()
}

func (mc *MetaCache) worker() {
	defer mc.wg.Done()
	for {
		select {
		case <-mc.closeCh:
			return
		case path := <-mc.queue:
			key := strings.ToLower(path)
			meta := statFileMeta(path)
			mc.put(key, meta)
			mc.scheduleNotify()
		}
	}
}

func (mc *MetaCache) put(key string, meta FileMeta) {
	mc.mu.Lock()
	delete(mc.pending, key)
	if el, ok := mc.items[key]; ok {
		el.Value = metaCacheEntry{key: key, meta: meta}
		mc.lru.MoveToFront(el)
		mc.mu.Unlock()
		return
	}
	el := mc.lru.PushFront(metaCacheEntry{key: key, meta: meta})
	mc.items[key] = el
	for len(mc.items) > metaCacheCapacity {
		back := mc.lru.Back()
		if back == nil {
			break
		}
		mc.lru.Remove(back)
		delete(mc.items, back.Value.(metaCacheEntry).key)
	}
	mc.mu.Unlock()
}

func (mc *MetaCache) scheduleNotify() {
	if mc.onUpdated == nil || mc.closed.Load() {
		return
	}
	mc.debMu.Lock()
	defer mc.debMu.Unlock()
	if mc.closed.Load() {
		return
	}
	if mc.timer == nil {
		mc.timer = time.AfterFunc(80*time.Millisecond, func() {
			if !mc.closed.Load() && mc.onUpdated != nil {
				mc.onUpdated()
			}
		})
	} else {
		mc.timer.Reset(80 * time.Millisecond)
	}
}

func statFileMeta(path string) FileMeta {
	ptr, err := windows.UTF16PtrFromString(path)
	if err == nil {
		var data windows.Win32FileAttributeData
		if gerr := windows.GetFileAttributesEx(ptr, windows.GetFileExInfoStandard, (*byte)(unsafe.Pointer(&data))); gerr == nil {
			isDir := data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
			size := int64(data.FileSizeHigh)<<32 | int64(data.FileSizeLow)
			if isDir {
				size = 0
			}
			return FileMeta{
				Size:    size,
				ModTime: time.Unix(0, data.LastWriteTime.Nanoseconds()),
				IsDir:   isDir,
				OK:      true,
			}
		}
	}
	info, oerr := os.Stat(path)
	if oerr != nil {
		return FileMeta{}
	}
	sz := info.Size()
	if info.IsDir() {
		sz = 0
	}
	return FileMeta{
		Size:    sz,
		ModTime: info.ModTime(),
		IsDir:   info.IsDir(),
		OK:      true,
	}
}
