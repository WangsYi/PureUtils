//go:build windows

package pureimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/bodgit/sevenzip"
	"golang.org/x/sys/windows"

	"pureutils/pkg/purekit/i18n"
)

const (
	// CodecsAPIVersion matches PIC_API_VERSION in tools/build-pureimage-codecs/pureimage_codecs.h.
	CodecsAPIVersion uint32 = 0x00010000

	PicFmtAuto uint32 = 0
	PicFmtJPEG uint32 = 1
	PicFmtWebP uint32 = 2
	PicFmtAVIF uint32 = 3
	PicFmtHEIC uint32 = 4
	PicFmtJXL  uint32 = 5

	PicCapJPEG       uint32 = 1 << 0
	PicCapWebP       uint32 = 1 << 1
	PicCapAVIF       uint32 = 1 << 2
	PicCapHEIC       uint32 = 1 << 3
	PicCapJXL        uint32 = 1 << 4
	PicCapJPEGRegion uint32 = 1 << 5

	PicFlagAutoRotated uint32 = 1 << 0

	defaultCodecsTag      = "pureimage-codecs"
	defaultCodecsAsset    = "pureimage-codecs-x64.7z"
	defaultCodecsAPI      = "https://api.github.com/repos/WangsYi/PureUtils/releases/tags/pureimage-codecs"
	codecsIdleUnloadDelay = 90 * time.Second
)

type codecsProcs struct {
	apiVersion       uintptr
	capabilities     uintptr
	decodeImage      uintptr
	decodeAnimation  uintptr
	decodeJPEGRegion uintptr
	resultFrameCount uintptr
	resultOrigWidth  uintptr
	resultOrigHeight uintptr
	resultFlags      uintptr
	resultFrameWidth uintptr
	resultFrameHt    uintptr
	resultFrameDelay uintptr
	resultFrameRGBA  uintptr
	resultExif       uintptr
	resultError      uintptr
	resultFree       uintptr
}

var (
	codecsMu        sync.Mutex
	codecsLoaded    bool
	codecsTried     bool
	codecsErr       error
	codecsPluginDir string
	codecsHandle    windows.Handle
	codecsP         codecsProcs
	codecsRefs      int
	codecsIdleTimer *time.Timer
	codecsTimerGen  uint64
)

// SetCodecsPluginDir records the plugin directory as an additional DLL search path.
func SetCodecsPluginDir(dir string) {
	codecsMu.Lock()
	next := strings.TrimSpace(dir)
	if codecsPluginDir != next {
		codecsPluginDir = next
		if !codecsLoaded {
			codecsTried = false
			codecsErr = nil
		}
	}
	codecsMu.Unlock()
}

// CodecsCandidates returns ordered candidate paths for pureimage_codecs.dll.
func CodecsCandidates(pluginDir string) []string {
	var out []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		out = append(out,
			filepath.Join(dir, "pureimage_codecs.dll"),
			filepath.Join(dir, "libs", "codecs", "pureimage_codecs.dll"),
		)
	}
	out = append(out,
		filepath.Join("libs", "codecs", "pureimage_codecs.dll"),
		filepath.Join("..", "..", "libs", "codecs", "pureimage_codecs.dll"),
	)
	if strings.TrimSpace(pluginDir) != "" {
		out = append(out, filepath.Join(pluginDir, "pureimage_codecs.dll"))
	}
	out = append(out, "pureimage_codecs.dll")
	return out
}

// FindCodecsDLL locates the first existing pureimage_codecs.dll on disk.
func FindCodecsDLL(pluginDir string) (string, bool) {
	for _, cand := range CodecsCandidates(pluginDir) {
		if cand == "pureimage_codecs.dll" {
			if _, _, err := ProbeCodecs(cand); err == nil {
				return cand, true
			}
			continue
		}
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Size() > 0 {
			return cand, true
		}
	}
	return "", false
}

// CodecsLoadedFast reports whether pureimage_codecs.dll is currently loaded in-process
// without touching disk or calling LoadLibrary.
func CodecsLoadedFast() bool {
	codecsMu.Lock()
	loaded := codecsLoaded
	codecsMu.Unlock()
	return loaded
}

// HasCodecsDLLFile checks whether pureimage_codecs.dll exists on disk in known directories
// without invoking LoadLibrary or PATH lookups.
func HasCodecsDLLFile() bool {
	codecsMu.Lock()
	pluginDir := codecsPluginDir
	codecsMu.Unlock()
	for _, cand := range CodecsCandidates(pluginDir) {
		if cand == "pureimage_codecs.dll" {
			continue
		}
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Size() > 0 {
			return true
		}
	}
	return false
}

// ProbeCodecs temporarily loads dllPath and verifies its API version and capability bitmask.
func ProbeCodecs(dllPath string) (apiVer, caps uint32, err error) {
	h, err := windows.LoadLibrary(dllPath)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: %w", i18n.F("无法加载 %s", "Failed to load %s", filepath.Base(dllPath)), err)
	}
	defer func() { _ = windows.FreeLibrary(h) }()

	verProc, err := windows.GetProcAddress(h, "pic_api_version")
	if err != nil || verProc == 0 {
		return 0, 0, fmt.Errorf("%s", i18n.F("%s 缺少 pic_api_version 导出", "%s is missing pic_api_version export", filepath.Base(dllPath)))
	}
	capsProc, err := windows.GetProcAddress(h, "pic_capabilities")
	if err != nil || capsProc == 0 {
		return 0, 0, fmt.Errorf("%s", i18n.F("%s 缺少 pic_capabilities 导出", "%s is missing pic_capabilities export", filepath.Base(dllPath)))
	}
	verRet, _, _ := syscall.SyscallN(verProc)
	if uint32(verRet) != CodecsAPIVersion {
		return uint32(verRet), 0, fmt.Errorf("%s (0x%08X)", i18n.F("%s API 版本不匹配", "%s API version mismatch", filepath.Base(dllPath)), uint32(verRet))
	}
	capsRet, _, _ := syscall.SyscallN(capsProc)
	return uint32(verRet), uint32(capsRet), nil
}

func stopCodecsIdleTimerLocked() {
	codecsTimerGen++
	if codecsIdleTimer != nil {
		codecsIdleTimer.Stop()
		codecsIdleTimer = nil
	}
}

func scheduleCodecsIdleTimerLocked(delay time.Duration) {
	if delay <= 0 {
		delay = codecsIdleUnloadDelay
	}
	codecsTimerGen++
	gen := codecsTimerGen
	if codecsIdleTimer != nil {
		codecsIdleTimer.Stop()
	}
	codecsIdleTimer = time.AfterFunc(delay, func() {
		codecsMu.Lock()
		defer codecsMu.Unlock()
		if gen != codecsTimerGen || !codecsLoaded || codecsRefs > 0 {
			return
		}
		codecsIdleTimer = nil
		unloadCodecsLocked()
	})
}

func unloadCodecsLocked() bool {
	if !codecsLoaded || codecsRefs > 0 {
		return false
	}
	h := codecsHandle
	codecsHandle = 0
	codecsP = codecsProcs{}
	codecsLoaded = false
	codecsTried = false
	codecsErr = nil
	if h != 0 {
		_ = windows.FreeLibrary(h)
	}
	return true
}

func loadCodecsLocked() error {
	if codecsLoaded {
		return nil
	}
	if codecsTried {
		return codecsErr
	}
	codecsTried = true

	var lastErr error
	for _, cand := range CodecsCandidates(codecsPluginDir) {
		if cand != "pureimage_codecs.dll" {
			if info, err := os.Stat(cand); err != nil || info.IsDir() || info.Size() == 0 {
				continue
			}
		}
		h, err := windows.LoadLibrary(cand)
		if err != nil {
			lastErr = err
			continue
		}
		var p codecsProcs
		specs := []struct {
			name string
			dst  *uintptr
		}{
			{"pic_api_version", &p.apiVersion},
			{"pic_capabilities", &p.capabilities},
			{"pic_decode_image", &p.decodeImage},
			{"pic_decode_animation", &p.decodeAnimation},
			{"pic_result_frame_count", &p.resultFrameCount},
			{"pic_result_orig_width", &p.resultOrigWidth},
			{"pic_result_orig_height", &p.resultOrigHeight},
			{"pic_result_flags", &p.resultFlags},
			{"pic_result_frame_width", &p.resultFrameWidth},
			{"pic_result_frame_height", &p.resultFrameHt},
			{"pic_result_frame_delay_ms", &p.resultFrameDelay},
			{"pic_result_frame_rgba", &p.resultFrameRGBA},
			{"pic_result_exif", &p.resultExif},
			{"pic_result_error", &p.resultError},
			{"pic_result_free", &p.resultFree},
		}
		var missing error
		for _, sp := range specs {
			addr, gerr := windows.GetProcAddress(h, sp.name)
			if gerr != nil || addr == 0 {
				if gerr == nil {
					gerr = fmt.Errorf("pureimage_codecs missing export %s", sp.name)
				}
				missing = gerr
				break
			}
			*sp.dst = addr
		}
		if missing != nil {
			_ = windows.FreeLibrary(h)
			lastErr = missing
			continue
		}
		verRet, _, _ := syscall.SyscallN(p.apiVersion)
		if uint32(verRet) != CodecsAPIVersion {
			_ = windows.FreeLibrary(h)
			lastErr = fmt.Errorf("pureimage_codecs API mismatch: 0x%08X", uint32(verRet))
			continue
		}
		// Optional export: older pureimage_codecs.dll builds without pic_decode_jpeg_region still load cleanly.
		if addr, gerr := windows.GetProcAddress(h, "pic_decode_jpeg_region"); gerr == nil && addr != 0 {
			p.decodeJPEGRegion = addr
		}
		codecsHandle = h
		codecsP = p
		codecsLoaded = true
		codecsErr = nil
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("pureimage_codecs.dll not found")
	}
	codecsErr = lastErr
	return lastErr
}

// LoadCodecs locates and binds pureimage_codecs.dll lazily without cgo.
func LoadCodecs() error {
	codecsMu.Lock()
	defer codecsMu.Unlock()
	if err := loadCodecsLocked(); err != nil {
		return err
	}
	stopCodecsIdleTimerLocked()
	if codecsRefs == 0 {
		scheduleCodecsIdleTimerLocked(codecsIdleUnloadDelay)
	}
	return nil
}

func acquireCodecs() (codecsProcs, error) {
	codecsMu.Lock()
	defer codecsMu.Unlock()
	if err := loadCodecsLocked(); err != nil {
		return codecsProcs{}, err
	}
	stopCodecsIdleTimerLocked()
	codecsRefs++
	return codecsP, nil
}

func releaseCodecs() {
	codecsMu.Lock()
	if codecsRefs > 0 {
		codecsRefs--
	}
	if codecsRefs == 0 && codecsLoaded {
		scheduleCodecsIdleTimerLocked(codecsIdleUnloadDelay)
	}
	codecsMu.Unlock()
}

// ScheduleCodecsIdleUnload schedules unloading pureimage_codecs.dll after delay if idle.
func ScheduleCodecsIdleUnload(delay time.Duration) {
	codecsMu.Lock()
	if codecsLoaded && codecsRefs == 0 {
		scheduleCodecsIdleTimerLocked(delay)
	}
	codecsMu.Unlock()
}

// UnloadCodecs frees pureimage_codecs.dll via FreeLibrary when no decode calls are in flight.
func UnloadCodecs() bool {
	codecsMu.Lock()
	defer codecsMu.Unlock()
	stopCodecsIdleTimerLocked()
	return unloadCodecsLocked()
}

// CodecsAvailable reports whether native pureimage_codecs.dll is loaded and ready.
func CodecsAvailable() bool {
	return LoadCodecs() == nil
}

// CodecsCapabilities returns the codec capability bitmask exported by pureimage_codecs.dll.
func CodecsCapabilities() uint32 {
	p, err := acquireCodecs()
	if err != nil {
		return 0
	}
	defer releaseCodecs()
	v, _, _ := syscall.SyscallN(p.capabilities)
	return uint32(v)
}

// CodecsSupportsJPEGRegion reports whether pureimage_codecs.dll is loaded,
// exports pic_decode_jpeg_region, and advertises PicCapJPEGRegion.
func CodecsSupportsJPEGRegion() bool {
	p, err := acquireCodecs()
	if err != nil {
		return false
	}
	defer releaseCodecs()
	if p.decodeJPEGRegion == 0 {
		return false
	}
	v, _, _ := syscall.SyscallN(p.capabilities)
	return uint32(v)&PicCapJPEGRegion != 0
}

func codecErrorFromResult(p codecsProcs, res uintptr, fallbackCode int32) error {
	if res != 0 && p.resultError != 0 {
		ptr, _, _ := syscall.SyscallN(p.resultError, res)
		if ptr != 0 {
			msg := strings.TrimSpace(windows.BytePtrToString((*byte)(unsafe.Pointer(ptr))))
			if msg != "" {
				return errors.New(msg)
			}
		}
	}
	return fmt.Errorf("pureimage_codecs error %d", fallbackCode)
}

func codecExifFromResult(p codecsProcs, res uintptr) ExifData {
	ex := ExifData{Orientation: 1}
	var exifLen uintptr
	exifPtr, _, _ := syscall.SyscallN(p.resultExif, res, uintptr(unsafe.Pointer(&exifLen)))
	if exifPtr != 0 && exifLen > 0 && exifLen <= 16*1024*1024 {
		raw := unsafe.Slice((*byte)(unsafe.Pointer(exifPtr)), int(exifLen))
		ex = ParseExifRaw(raw)
	}
	flagsRet, _, _ := syscall.SyscallN(p.resultFlags, res)
	if uint32(flagsRet)&PicFlagAutoRotated != 0 {
		ex.Orientation = 1
	}
	return ex
}

func codecFrameImage(p codecsProcs, res uintptr, idx int, opaque bool) (image.Image, int32, error) {
	fwRet, _, _ := syscall.SyscallN(p.resultFrameWidth, res, uintptr(idx))
	fhRet, _, _ := syscall.SyscallN(p.resultFrameHt, res, uintptr(idx))
	fw, fh := int(int32(fwRet)), int(int32(fhRet))
	delayRet, _, _ := syscall.SyscallN(p.resultFrameDelay, res, uintptr(idx))
	delayMs := int32(delayRet)

	var rgbaLen uintptr
	rgbaPtr, _, _ := syscall.SyscallN(p.resultFrameRGBA, res, uintptr(idx), uintptr(unsafe.Pointer(&rgbaLen)))
	wantLen := fw * fh * 4
	if fw <= 0 || fh <= 0 || rgbaPtr == 0 || int(rgbaLen) < wantLen {
		return nil, delayMs, fmt.Errorf("invalid codec frame %d (%dx%d len=%d)", idx, fw, fh, rgbaLen)
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(rgbaPtr)), wantLen)
	if opaque {
		img := image.NewRGBA(image.Rect(0, 0, fw, fh))
		copy(img.Pix, src)
		return img, delayMs, nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, fw, fh))
	copy(img.Pix, src)
	return img, delayMs, nil
}

// DecodeCodecImage decodes a still image using pureimage_codecs.dll.
// For JPEG, maxDim > 0 selects native DCT scaling <= 1x while origW/origH report the full dimensions.
func DecodeCodecImage(format uint32, data []byte, maxDim int) (image.Image, ExifData, int, int, error) {
	if len(data) == 0 {
		return nil, ExifData{Orientation: 1}, 0, 0, errors.New("empty image buffer")
	}
	p, err := acquireCodecs()
	if err != nil {
		return nil, ExifData{Orientation: 1}, 0, 0, err
	}
	defer releaseCodecs()

	var res uintptr
	rc, _, _ := syscall.SyscallN(
		p.decodeImage,
		uintptr(format),
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(int32(maxDim)),
		uintptr(unsafe.Pointer(&res)),
	)
	runtime.KeepAlive(data)
	if res != 0 {
		defer syscall.SyscallN(p.resultFree, res)
	}
	if int32(rc) != 0 || res == 0 {
		return nil, ExifData{Orientation: 1}, 0, 0, codecErrorFromResult(p, res, int32(rc))
	}

	fcRet, _, _ := syscall.SyscallN(p.resultFrameCount, res)
	if int32(fcRet) < 1 {
		return nil, ExifData{Orientation: 1}, 0, 0, errors.New("codec returned zero frames")
	}
	ex := codecExifFromResult(p, res)
	img, _, err := codecFrameImage(p, res, 0, format == PicFmtJPEG)
	if err != nil {
		return nil, ex, 0, 0, err
	}
	owRet, _, _ := syscall.SyscallN(p.resultOrigWidth, res)
	ohRet, _, _ := syscall.SyscallN(p.resultOrigHeight, res)
	origW, origH := int(int32(owRet)), int(int32(ohRet))
	if origW <= 0 || origH <= 0 {
		b := img.Bounds()
		origW, origH = b.Dx(), b.Dy()
	}
	return img, ex, origW, origH, nil
}

// DecodeCodecJPEGRegion decodes the sub-rectangle rect of a JPEG image directly
// into dst.Pix (using dst.Stride) via libjpeg-turbo's cropped scanline decoder
// without allocating a full-image buffer.
func DecodeCodecJPEGRegion(data []byte, rect image.Rectangle, dst *image.RGBA) error {
	if len(data) == 0 {
		return errors.New("empty JPEG buffer")
	}
	if dst == nil {
		return errors.New("nil destination RGBA image")
	}
	if rect.Min.X < 0 || rect.Min.Y < 0 || rect.Dx() <= 0 || rect.Dy() <= 0 {
		return fmt.Errorf("invalid JPEG region rectangle: %v", rect)
	}
	w, h := rect.Dx(), rect.Dy()
	if int64(rect.Min.X) > 0x7FFFFFFF || int64(rect.Min.Y) > 0x7FFFFFFF || int64(w) > 0x7FFFFFFF || int64(h) > 0x7FFFFFFF {
		return fmt.Errorf("JPEG region rectangle out of int32 range: %v", rect)
	}
	if dst.Bounds().Dx() < w || dst.Bounds().Dy() < h {
		return fmt.Errorf("destination RGBA bounds %v smaller than region %dx%d", dst.Bounds(), w, h)
	}
	rowBytes := int64(w) * 4
	if int64(dst.Stride) < rowBytes {
		return fmt.Errorf("destination RGBA stride %d smaller than region row bytes %d", dst.Stride, rowBytes)
	}
	minBytes := int64(h-1)*int64(dst.Stride) + rowBytes
	if int64(len(dst.Pix)) < minBytes {
		return fmt.Errorf("destination RGBA buffer len %d smaller than required %d", len(dst.Pix), minBytes)
	}

	p, err := acquireCodecs()
	if err != nil {
		return err
	}
	defer releaseCodecs()
	if p.decodeJPEGRegion == 0 {
		return errors.New("pureimage_codecs.dll does not export pic_decode_jpeg_region")
	}

	var errBuf [256]byte
	rc, _, _ := syscall.SyscallN(
		p.decodeJPEGRegion,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(uint32(rect.Min.X)),
		uintptr(uint32(rect.Min.Y)),
		uintptr(uint32(w)),
		uintptr(uint32(h)),
		uintptr(unsafe.Pointer(&dst.Pix[0])),
		uintptr(dst.Stride),
		uintptr(len(dst.Pix)),
		uintptr(unsafe.Pointer(&errBuf[0])),
		uintptr(len(errBuf)),
	)
	runtime.KeepAlive(data)
	runtime.KeepAlive(dst)
	runtime.KeepAlive(dst.Pix)
	runtime.KeepAlive(&errBuf)

	if int32(rc) != 0 {
		msg := strings.TrimSpace(windows.ByteSliceToString(errBuf[:]))
		if msg != "" {
			return errors.New(msg)
		}
		return fmt.Errorf("pureimage_codecs jpeg region error %d", int32(rc))
	}
	return nil
}

// DecodeCodecAnimation decodes all animation frames via pureimage_codecs.dll.
func DecodeCodecAnimation(format uint32, data []byte) ([]image.Image, []time.Duration, ExifData, error) {
	if len(data) == 0 {
		return nil, nil, ExifData{Orientation: 1}, errors.New("empty animation buffer")
	}
	p, err := acquireCodecs()
	if err != nil {
		return nil, nil, ExifData{Orientation: 1}, err
	}
	defer releaseCodecs()

	var res uintptr
	rc, _, _ := syscall.SyscallN(
		p.decodeAnimation,
		uintptr(format),
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(unsafe.Pointer(&res)),
	)
	runtime.KeepAlive(data)
	if res != 0 {
		defer syscall.SyscallN(p.resultFree, res)
	}
	if int32(rc) != 0 || res == 0 {
		return nil, nil, ExifData{Orientation: 1}, codecErrorFromResult(p, res, int32(rc))
	}

	fcRet, _, _ := syscall.SyscallN(p.resultFrameCount, res)
	fc := int(int32(fcRet))
	if fc < 1 {
		return nil, nil, ExifData{Orientation: 1}, errors.New("codec animation returned zero frames")
	}
	ex := codecExifFromResult(p, res)

	frames := make([]image.Image, 0, fc)
	delays := make([]time.Duration, 0, fc)
	for i := 0; i < fc; i++ {
		img, delayMs, err := codecFrameImage(p, res, i, false)
		if err != nil {
			return nil, nil, ex, err
		}
		if delayMs <= 0 {
			delayMs = 100
		}
		frames = append(frames, img)
		delays = append(delays, time.Duration(delayMs)*time.Millisecond)
	}
	return frames, delays, ex, nil
}

// CodecsManager handles downloading, verifying, and extracting pureimage_codecs.dll.
type CodecsManager struct {
	targetDir      string
	httpClient     *http.Client
	releaseAPIURL  string
	fallbackURL    string
	mirrorPrefixes map[string]string
	probeFn        func(string) (uint32, uint32, error)
}

func newFastFailoverHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
	}
	return &http.Client{
		Timeout:   0,
		Transport: tr,
	}
}

// NewCodecsManager creates a manager targeting outDir/pureimage_codecs.dll.
func NewCodecsManager(outDir string) *CodecsManager {
	return &CodecsManager{
		targetDir:     strings.TrimSpace(outDir),
		httpClient:    newFastFailoverHTTPClient(),
		releaseAPIURL: defaultCodecsAPI,
		probeFn:       ProbeCodecs,
	}
}

// ManagedDLLPath returns outDir/pureimage_codecs.dll.
func (m *CodecsManager) ManagedDLLPath() string {
	if m.targetDir == "" {
		return "pureimage_codecs.dll"
	}
	return filepath.Join(m.targetDir, "pureimage_codecs.dll")
}

// Download fetches pureimage-codecs-x64.7z via mirrors, extracts pureimage_codecs.dll,
// validates PE and ABI exports, and installs it atomically.
func (m *CodecsManager) Download(ctx context.Context, source, customURL string) error {
	if m.targetDir == "" {
		return errors.New("codecs output directory is not configured")
	}
	if err := os.MkdirAll(m.targetDir, 0o755); err != nil {
		return err
	}
	rawGH := m.resolveAssetURL(ctx, source)
	cands := buildCodecsMirrorCandidates(source, customURL, rawGH, m.mirrorPrefixes)

	tmpDir, err := os.MkdirTemp(m.targetDir, "codecs-dl-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	var lastErr error
	for _, urlStr := range cands {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		arcPath := filepath.Join(tmpDir, defaultCodecsAsset)
		if err := m.downloadFile(ctx, urlStr, arcPath); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			lastErr = err
			continue
		}
		tmpDLL := filepath.Join(tmpDir, "pureimage_codecs.dll")
		if err := extractCodecsDLLFrom7z(arcPath, tmpDLL); err != nil {
			lastErr = err
			continue
		}
		if m.probeFn != nil {
			if _, _, err := m.probeFn(tmpDLL); err != nil {
				lastErr = err
				continue
			}
		}
		dst := m.ManagedDLLPath()
		_ = os.Remove(dst)
		if err := os.Rename(tmpDLL, dst); err != nil {
			return err
		}
		codecsMu.Lock()
		if !codecsLoaded {
			codecsTried = false
			codecsErr = nil
		}
		codecsMu.Unlock()
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("all pureimage-codecs download sources failed")
}

func (m *CodecsManager) resolveAssetURL(ctx context.Context, source string) string {
	fallback := strings.TrimSpace(m.fallbackURL)
	if fallback == "" {
		fallback = fmt.Sprintf("https://github.com/WangsYi/PureUtils/releases/download/%s/%s", defaultCodecsTag, defaultCodecsAsset)
	}
	apiURL := strings.TrimSpace(m.releaseAPIURL)
	// Skip blocked direct api.github.com queries under mirror/auto modes when using default fixed tag URLs.
	if apiURL == "" || (apiURL == defaultCodecsAPI && strings.ToLower(strings.TrimSpace(source)) != "github") {
		return fallback
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return fallback
	}
	req.Header.Set("User-Agent", "PureUtils-PureImage")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return fallback
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fallback
	}
	var payload struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return fallback
	}
	for _, a := range payload.Assets {
		if strings.EqualFold(a.Name, defaultCodecsAsset) && strings.TrimSpace(a.BrowserDownloadURL) != "" {
			return strings.TrimSpace(a.BrowserDownloadURL)
		}
	}
	return fallback
}

func buildCodecsMirrorCandidates(source, customURL, rawGH string, overrides map[string]string) []string {
	ghProxy := "https://gh-proxy.org/"
	ghProxyHK := "https://hk.gh-proxy.org/"
	ghFast := "https://ghfast.top/"
	if overrides != nil {
		ghProxyHK = ""
		if v, ok := overrides["ghproxy"]; ok {
			ghProxy = v
		}
		if v, ok := overrides["ghproxy_hk"]; ok {
			ghProxyHK = v
		}
		if v, ok := overrides["ghfast"]; ok {
			ghFast = v
		}
	}
	var out []string
	seen := make(map[string]bool, 6)
	appendUnique := func(u string) {
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	if custom := strings.TrimSpace(customURL); custom != "" {
		if strings.Contains(custom, "{url}") {
			appendUnique(strings.ReplaceAll(custom, "{url}", rawGH))
		} else if strings.HasSuffix(strings.ToLower(custom), ".7z") {
			appendUnique(custom)
		} else {
			appendUnique(strings.TrimRight(custom, "/") + "/" + rawGH)
		}
	}
	var order []string
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "ghproxy":
		order = []string{"ghproxy", "ghproxy_hk", "ghfast", "github"}
	case "ghfast":
		order = []string{"ghfast", "ghproxy", "ghproxy_hk", "github"}
	case "github":
		order = []string{"github", "ghproxy", "ghproxy_hk", "ghfast"}
	default:
		order = []string{"ghproxy", "ghproxy_hk", "ghfast", "github"}
	}
	for _, id := range order {
		switch id {
		case "ghproxy":
			if ghProxy != "" {
				appendUnique(ghProxy + rawGH)
			}
		case "ghproxy_hk":
			if ghProxyHK != "" {
				appendUnique(ghProxyHK + rawGH)
			}
		case "ghfast":
			if ghFast != "" {
				appendUnique(ghFast + rawGH)
			}
		case "github":
			appendUnique(rawGH)
		}
	}
	return out
}

func (m *CodecsManager) downloadFile(ctx context.Context, urlStr, dst string) error {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "PureUtils-PureImage")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func extractCodecsDLLFrom7z(src7z, dstDLL string) error {
	r, err := sevenzip.OpenReader(src7z)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if f.FileInfo().IsDir() || !strings.EqualFold(filepath.Base(f.Name), "pureimage_codecs.dll") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(dstDLL)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, cpErr := io.Copy(out, rc)
		closeErr := out.Close()
		_ = rc.Close()
		if cpErr != nil {
			return cpErr
		}
		return closeErr
	}
	return errors.New("pureimage_codecs.dll not found in 7z archive")
}
