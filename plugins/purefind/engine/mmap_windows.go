//go:build windows

package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	snapshotHeaderSize = 16
	snapshotFooterSize = 32
	maxMappedFileBytes = 2 << 30 // 2 GiB safety limit
)

type snapshotHeaderFooter struct {
	version      uint32
	flags        uint32
	directoryOff uint64
	directoryLen uint64
	fileSize     uint64
}

// mmapRegion owns a read-only Windows MapViewOfFile projection and reference count.
// Once refs reaches zero, UnmapViewOfFile releases the virtual address mapping so
// index.bin can be atomically replaced or removed on Windows.
type mmapRegion struct {
	addr     uintptr
	size     int
	path     string
	refs     atomic.Int32
	unmapped atomic.Bool
}

func newMmapRegion(addr uintptr, size int, path string) *mmapRegion {
	r := &mmapRegion{
		addr: addr,
		size: size,
		path: path,
	}
	r.refs.Store(1)
	return r
}

// Retain increments the active reference count when a region stays non-nil.
func (r *mmapRegion) Retain() {
	if r == nil {
		return
	}
	r.refs.Add(1)
}

// Release decrements the active reference count and unmaps the OS view when zero.
func (r *mmapRegion) Release() {
	if r == nil {
		return
	}
	if r.refs.Add(-1) == 0 {
		if r.unmapped.CompareAndSwap(false, true) && r.addr != 0 {
			_ = windows.UnmapViewOfFile(r.addr)
			r.addr = 0
		}
	}
}

// Size returns the mapped file size in bytes.
func (r *mmapRegion) Size() int {
	if r == nil {
		return 0
	}
	return r.size
}

// Path returns the cleaned filesystem path backed by this mapping.
func (r *mmapRegion) Path() string {
	if r == nil {
		return ""
	}
	return r.path
}

// RefCount returns the current reference count (primarily for tests).
func (r *mmapRegion) RefCount() int32 {
	if r == nil {
		return 0
	}
	return r.refs.Load()
}

func (r *mmapRegion) byteSlice(off uint64, length int) ([]byte, error) {
	if length == 0 {
		return nil, nil
	}
	if r == nil || r.addr == 0 || r.unmapped.Load() {
		return nil, errors.New("engine: unmapped region")
	}
	if length < 0 || off > uint64(r.size) || uint64(length) > uint64(r.size)-off {
		return nil, fmt.Errorf("engine: mmap byte range out of bounds (off=%d len=%d size=%d)", off, length, r.size)
	}
	ptr := unsafe.Pointer(r.addr + uintptr(off))
	return unsafe.Slice((*byte)(ptr), length), nil
}

func (r *mmapRegion) nodeSlice(off uint64, count int) ([]Node, error) {
	if count == 0 {
		return nil, nil
	}
	if r == nil || r.addr == 0 || r.unmapped.Load() {
		return nil, errors.New("engine: unmapped region")
	}
	if count < 0 || off%8 != 0 {
		return nil, fmt.Errorf("engine: unaligned mmap nodes offset %d", off)
	}
	byteLen := uint64(count) * uint64(unsafe.Sizeof(Node{}))
	if off > uint64(r.size) || byteLen > uint64(r.size)-off {
		return nil, fmt.Errorf("engine: mmap nodes out of bounds (off=%d count=%d size=%d)", off, count, r.size)
	}
	ptr := unsafe.Pointer(r.addr + uintptr(off))
	return unsafe.Slice((*Node)(ptr), count), nil
}

func openVerifiedMappedFile(path string) (*mmapRegion, snapshotHeaderFooter, error) {
	cleanPath := filepath.Clean(path)
	if cleanPath == "" || cleanPath == "." {
		return nil, snapshotHeaderFooter{}, errors.New("engine: empty snapshot path")
	}
	ptr, err := windows.UTF16PtrFromString(cleanPath)
	if err != nil {
		return nil, snapshotHeaderFooter{}, err
	}

	hFile, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, snapshotHeaderFooter{}, err
	}
	defer windows.CloseHandle(hFile)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(hFile, &info); err != nil {
		return nil, snapshotHeaderFooter{}, err
	}
	fileSize := (int64(info.FileSizeHigh) << 32) | int64(info.FileSizeLow)
	if fileSize < snapshotHeaderSize+snapshotFooterSize || fileSize > maxMappedFileBytes {
		return nil, snapshotHeaderFooter{}, errors.New("engine: snapshot file invalid size")
	}

	// Stream header, payload+directory, and footer sequentially into a reusable
	// buffer to validate version and FNV-64 checksum before mapping pages.
	const chunkSize = 128 * 1024
	buf := make([]byte, chunkSize)
	h := fnv.New64a()
	var header [snapshotHeaderSize]byte
	var tail [snapshotFooterSize]byte

	var offset int64
	hashLimit := fileSize - 8
	for offset < fileSize {
		toRead := chunkSize
		if rem := fileSize - offset; rem < int64(toRead) {
			toRead = int(rem)
		}
		var n uint32
		if rerr := windows.ReadFile(hFile, buf[:toRead], &n, nil); rerr != nil {
			if rerr == io.EOF && n == 0 {
				break
			}
			return nil, snapshotHeaderFooter{}, rerr
		}
		if n == 0 {
			return nil, snapshotHeaderFooter{}, io.ErrUnexpectedEOF
		}

		chunk := buf[:n]
		chunkEnd := offset + int64(n)

		if offset < snapshotHeaderSize {
			copyStart := int(offset)
			copyN := copy(header[copyStart:], chunk)
			_ = copyN
		}

		tailStart := fileSize - snapshotFooterSize
		if chunkEnd > tailStart {
			srcStart := int64(0)
			dstStart := offset - tailStart
			if offset < tailStart {
				srcStart = tailStart - offset
				dstStart = 0
			}
			copy(tail[dstStart:], chunk[srcStart:])
		}

		if offset < hashLimit {
			hashLen := int64(n)
			if offset+hashLen > hashLimit {
				hashLen = hashLimit - offset
			}
			_, _ = h.Write(chunk[:hashLen])
		}
		offset = chunkEnd
	}
	if offset != fileSize {
		return nil, snapshotHeaderFooter{}, io.ErrUnexpectedEOF
	}

	if string(header[:8]) != snapshotMagic {
		return nil, snapshotHeaderFooter{}, errors.New("engine: invalid snapshot magic")
	}
	ver := binary.LittleEndian.Uint32(header[8:12])
	if ver != snapshotVersion {
		return nil, snapshotHeaderFooter{}, fmt.Errorf("engine: unsupported snapshot version %d", ver)
	}
	flags := binary.LittleEndian.Uint32(header[12:16])

	dirOff := binary.LittleEndian.Uint64(tail[0:8])
	dirLen := binary.LittleEndian.Uint64(tail[8:16])
	declaredSize := binary.LittleEndian.Uint64(tail[16:24])
	wantSum := binary.LittleEndian.Uint64(tail[24:32])

	if declaredSize != uint64(fileSize) {
		return nil, snapshotHeaderFooter{}, errors.New("engine: snapshot footer file size mismatch")
	}
	if wantSum != h.Sum64() {
		return nil, snapshotHeaderFooter{}, errors.New("engine: snapshot checksum mismatch")
	}
	if dirOff < snapshotHeaderSize || dirOff+dirLen != uint64(fileSize)-snapshotFooterSize {
		return nil, snapshotHeaderFooter{}, errors.New("engine: snapshot directory bounds invalid")
	}

	hMap, err := windows.CreateFileMapping(hFile, nil, windows.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		return nil, snapshotHeaderFooter{}, err
	}
	defer windows.CloseHandle(hMap)

	addr, err := windows.MapViewOfFile(hMap, windows.FILE_MAP_READ, 0, 0, uintptr(fileSize))
	if err != nil {
		return nil, snapshotHeaderFooter{}, err
	}

	hf := snapshotHeaderFooter{
		version:      ver,
		flags:        flags,
		directoryOff: dirOff,
		directoryLen: dirLen,
		fileSize:     declaredSize,
	}
	return newMmapRegion(addr, int(fileSize), cleanPath), hf, nil
}

func renameFileWithRetry(tmpPath, dstPath string) error {
	from, err := windows.UTF16PtrFromString(filepath.Clean(tmpPath))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(filepath.Clean(dstPath))
	if err != nil {
		return err
	}
	backoffs := []time.Duration{
		15 * time.Millisecond,
		30 * time.Millisecond,
		50 * time.Millisecond,
		80 * time.Millisecond,
		120 * time.Millisecond,
	}
	for attempt := 0; ; attempt++ {
		err = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING)
		if err == nil {
			return nil
		}
		if (err != windows.ERROR_SHARING_VIOLATION && err != windows.ERROR_ACCESS_DENIED) || attempt >= len(backoffs) {
			return err
		}
		time.Sleep(backoffs[attempt])
	}
}

func sameFilePath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	aa, errA := filepath.Abs(a)
	ba, errB := filepath.Abs(b)
	if errA == nil && errB == nil {
		return strings.EqualFold(filepath.Clean(aa), filepath.Clean(ba))
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
