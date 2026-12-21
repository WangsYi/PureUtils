//go:build windows

package host

import (
	"image"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	ole "github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"

	"pureutils/pkg/purekit/platform"
)

var (
	modGdi32App          = windows.NewLazySystemDLL("gdi32.dll")
	modUser32App         = windows.NewLazySystemDLL("user32.dll")
	procGetObjectW       = modGdi32App.NewProc("GetObjectW")
	procGetDIBitsApp     = modGdi32App.NewProc("GetDIBits")
	procDeleteObjectApp  = modGdi32App.NewProc("DeleteObject")
	procCreateCompatDC   = modGdi32App.NewProc("CreateCompatibleDC")
	procDeleteDCApp      = modGdi32App.NewProc("DeleteDC")
	procSelectObjectApp  = modGdi32App.NewProc("SelectObject")
	procCreateDIBSection = modGdi32App.NewProc("CreateDIBSection")
	procGetDCApp         = modUser32App.NewProc("GetDC")
	procReleaseDCApp     = modUser32App.NewProc("ReleaseDC")
	procDrawIconExApp    = modUser32App.NewProc("DrawIconEx")
	procDestroyIconApp   = modUser32App.NewProc("DestroyIcon")
	procSHGetFileInfoW   = modShell32App.NewProc("SHGetFileInfoW")

	iidIShellItemImageFactory = windows.GUID{
		Data1: 0xbcc18b79, Data2: 0xba16, Data3: 0x442f,
		Data4: [8]byte{0x80, 0xc4, 0x8a, 0x59, 0xc3, 0x0c, 0x46, 0x3b},
	}
)

const (
	siigbfIconOnly     uintptr = 0x00000004
	siigbfBiggerSizeOK uintptr = 0x00000001
	shgfiIcon          uintptr = 0x000000100
	shgfiLargeIcon     uintptr = 0x000000000
	diNormal           uintptr = 0x0003
	biRGBApp           uint32  = 0
	dibRGBColorsApp    uintptr = 0
)

type winBitmap struct {
	bmType       int32
	bmWidth      int32
	bmHeight     int32
	bmWidthBytes int32
	bmPlanes     uint16
	bmBitsPixel  uint16
	_            uint32
	bmBits       uintptr
}

type winBitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type winBitmapInfo struct {
	bmiHeader winBitmapInfoHeader
	bmiColors [1]uint32
}

type shFileInfoW struct {
	hIcon         uintptr
	iIcon         int32
	dwAttributes  uint32
	szDisplayName [260]uint16
	szTypeName    [80]uint16
}

type iconJob struct {
	key       string
	parsePath string
}

type appIconCache struct {
	mu           sync.RWMutex
	maxItems     int
	cache        map[string]*ui.Bitmap
	order        []string
	pending      map[string]bool
	failed       map[string]bool
	onInvalidate func()

	startOnce sync.Once
	jobs      chan iconJob
	stopCh    chan struct{}
	closed    bool
}

func newAppIconCache(maxItems int, onInvalidate func()) *appIconCache {
	if maxItems <= 0 {
		maxItems = 128
	}
	return &appIconCache{
		maxItems:     maxItems,
		cache:        make(map[string]*ui.Bitmap, 64),
		pending:      make(map[string]bool, 32),
		failed:       make(map[string]bool, 32),
		onInvalidate: onInvalidate,
		jobs:         make(chan iconJob, 64),
		stopCh:       make(chan struct{}),
	}
}

func (c *appIconCache) ensureWorker() {
	c.startOnce.Do(func() {
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			_ = ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
			defer ole.CoUninitialize()

			for {
				select {
				case <-c.stopCh:
					return
				case job := <-c.jobs:
					var rgba *image.RGBA
					func() {
						defer func() { _ = recover() }()
						rgba = extractShellIconRGBA(job.parsePath, 64)
					}()
					if rgba == nil {
						c.mu.Lock()
						delete(c.pending, job.key)
						c.failed[job.key] = true
						c.mu.Unlock()
						continue
					}
					mygo.RunOnMain(func() {
						c.mu.Lock()
						delete(c.pending, job.key)
						if c.closed {
							c.mu.Unlock()
							return
						}
						bmp := ui.NewBitmap(rgba)
						if len(c.order) >= c.maxItems {
							drop := c.order[0]
							c.order = c.order[1:]
							delete(c.cache, drop)
						}
						c.cache[job.key] = bmp
						c.order = append(c.order, job.key)
						inv := c.onInvalidate
						c.mu.Unlock()
						if inv != nil {
							inv()
						}
					})
				}
			}
		}()
	})
}

func (c *appIconCache) Request(key, parsePath string) *ui.Bitmap {
	if c == nil || key == "" || parsePath == "" {
		return nil
	}
	c.mu.RLock()
	if bmp, ok := c.cache[key]; ok {
		c.mu.RUnlock()
		return bmp
	}
	if c.closed || c.pending[key] || c.failed[key] {
		c.mu.RUnlock()
		return nil
	}
	c.mu.RUnlock()

	c.ensureWorker()
	c.mu.Lock()
	if c.closed || c.pending[key] || c.failed[key] {
		c.mu.Unlock()
		return nil
	}
	if bmp, ok := c.cache[key]; ok {
		c.mu.Unlock()
		return bmp
	}
	c.pending[key] = true
	c.mu.Unlock()

	select {
	case c.jobs <- iconJob{key: key, parsePath: parsePath}:
	default:
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
	}
	return nil
}

func (c *appIconCache) Stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.stopCh)
	c.cache = nil
	c.order = nil
	c.mu.Unlock()
}

func extractShellIconRGBA(parsePath string, targetSize int32) *image.RGBA {
	if rgba := extractViaImageFactory(parsePath, targetSize); rgba != nil {
		return rgba
	}
	if !strings.HasPrefix(strings.ToLower(parsePath), "shell:") {
		return extractViaSHGetFileInfo(parsePath, int(targetSize))
	}
	return nil
}

func extractViaImageFactory(parsePath string, size int32) *image.RGBA {
	ptr := platform.Utf16Ptr(parsePath)
	var factory *comObj
	hr, _, _ := procSHCreateItemFromParse.Call(
		uintptr(unsafe.Pointer(ptr)),
		0,
		uintptr(unsafe.Pointer(&iidIShellItemImageFactory)),
		uintptr(unsafe.Pointer(&factory)),
	)
	runtime.KeepAlive(ptr)
	if int32(hr) < 0 || factory == nil {
		return nil
	}
	defer factory.release()

	packedSize := uintptr(uint32(size)) | (uintptr(uint32(size)) << 32)
	var hbm uintptr
	hr, _, _ = syscall.SyscallN(
		factory.vtbl[3], // GetImage
		uintptr(unsafe.Pointer(factory)),
		packedSize,
		siigbfIconOnly|siigbfBiggerSizeOK,
		uintptr(unsafe.Pointer(&hbm)),
	)
	if int32(hr) < 0 || hbm == 0 {
		return nil
	}
	defer procDeleteObjectApp.Call(hbm)
	return hbitmapToRGBA(hbm)
}

func hbitmapToRGBA(hbm uintptr) *image.RGBA {
	var bm winBitmap
	if r, _, _ := procGetObjectW.Call(hbm, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); r == 0 {
		return nil
	}
	w := int(bm.bmWidth)
	h := int(bm.bmHeight)
	if w <= 0 || h <= 0 || w > 512 || h > 512 {
		return nil
	}

	screenDC, _, _ := procGetDCApp.Call(0)
	if screenDC == 0 {
		return nil
	}
	defer procReleaseDCApp.Call(0, screenDC)

	var bi winBitmapInfo
	bi.bmiHeader = winBitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(winBitmapInfoHeader{})),
		biWidth:       int32(w),
		biHeight:      int32(-h), // top-down
		biPlanes:      1,
		biBitCount:    32,
		biCompression: biRGBApp,
	}
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	lines, _, _ := procGetDIBitsApp.Call(
		screenDC,
		hbm,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&rgba.Pix[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColorsApp,
	)
	if lines == 0 {
		return nil
	}
	hasAlpha := false
	for i := 3; i < len(rgba.Pix); i += 4 {
		if rgba.Pix[i] != 0 {
			hasAlpha = true
			break
		}
	}
	for i := 0; i < len(rgba.Pix); i += 4 {
		b := rgba.Pix[i]
		rgba.Pix[i] = rgba.Pix[i+2]
		rgba.Pix[i+2] = b
		if !hasAlpha {
			rgba.Pix[i+3] = 255
		}
	}
	return rgba
}

func extractViaSHGetFileInfo(path string, size int) *image.RGBA {
	if size <= 0 {
		size = 48
	}
	var fi shFileInfoW
	ptr := platform.Utf16Ptr(path)
	ret, _, _ := procSHGetFileInfoW.Call(
		uintptr(unsafe.Pointer(ptr)),
		0,
		uintptr(unsafe.Pointer(&fi)),
		unsafe.Sizeof(fi),
		shgfiIcon|shgfiLargeIcon,
	)
	runtime.KeepAlive(ptr)
	if ret == 0 || fi.hIcon == 0 {
		return nil
	}
	defer procDestroyIconApp.Call(fi.hIcon)

	screenDC, _, _ := procGetDCApp.Call(0)
	if screenDC == 0 {
		return nil
	}
	defer procReleaseDCApp.Call(0, screenDC)

	memDC, _, _ := procCreateCompatDC.Call(screenDC)
	if memDC == 0 {
		return nil
	}
	defer procDeleteDCApp.Call(memDC)

	var bi winBitmapInfo
	bi.bmiHeader = winBitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(winBitmapInfoHeader{})),
		biWidth:       int32(size),
		biHeight:      int32(-size),
		biPlanes:      1,
		biBitCount:    32,
		biCompression: biRGBApp,
	}
	var bits unsafe.Pointer
	hbm, _, _ := procCreateDIBSection.Call(
		memDC,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColorsApp,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hbm == 0 || bits == nil {
		return nil
	}
	defer procDeleteObjectApp.Call(hbm)

	old, _, _ := procSelectObjectApp.Call(memDC, hbm)
	defer procSelectObjectApp.Call(memDC, old)

	_, _, _ = procDrawIconExApp.Call(memDC, 0, 0, fi.hIcon, uintptr(size), uintptr(size), 0, 0, diNormal)

	pixLen := size * size * 4
	src := unsafe.Slice((*byte)(bits), pixLen)
	rgba := image.NewRGBA(image.Rect(0, 0, size, size))
	hasAlpha := false
	for i := 3; i < pixLen; i += 4 {
		if src[i] != 0 {
			hasAlpha = true
			break
		}
	}
	for i := 0; i < pixLen; i += 4 {
		rgba.Pix[i] = src[i+2]
		rgba.Pix[i+1] = src[i+1]
		rgba.Pix[i+2] = src[i]
		if hasAlpha {
			rgba.Pix[i+3] = src[i+3]
		} else {
			rgba.Pix[i+3] = 255
		}
	}
	return rgba
}
