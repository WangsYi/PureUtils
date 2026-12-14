//go:build windows

package ocr

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/url"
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
	// NativeAPIVersion matches POCR_API_VERSION in tools/build-pureocr-engine/pureocr_engine.h.
	NativeAPIVersion uint32 = 0x00010000

	CapPPOCRv5 uint32 = 1 << 0
	CapCPU     uint32 = 1 << 1

	DefaultEngineTag      = "pureocr-engine"
	DefaultEngineAsset    = "pureocr-engine-x64.7z"
	DefaultChecksumsAsset = "SHA256SUMS.txt"
	DefaultEngineAPI      = "https://api.github.com/repos/WangsYi/PureUtils/releases/tags/pureocr-engine"

	NativeDLLName     = "pureocr_engine.dll"
	NativeDetModel    = "PP-OCRv5_mobile_det_fp16.mnn"
	NativeRecModel    = "PP-OCRv5_mobile_rec_fp16.mnn"
	NativeKeysFile    = "ppocr_keys_v5.txt"
	NativeLicenseFile = "LICENSES-pureocr-engine.txt"
	NativeModelName   = "PP-OCRv5 Mobile (FP16)"
	nativeManifest    = "manifest.json"

	nativeIdleUnloadDelay = 60 * time.Second
)

// ErrEngineReleaseNotFound indicates the remote pureocr-engine release or checksums
// asset returned HTTP 404 across download sources (for example, before publishing).
var ErrEngineReleaseNotFound = errors.New("pureocr-engine release asset not found (HTTP 404)")

// DownloadProgress reports mirror selection, stage transitions, and byte progress.
type DownloadProgress struct {
	SourceLabel string
	Stage       string // "checksum" | "download" | "install"
	Downloaded  int64
	Total       int64
}

type httpStatusError struct {
	StatusCode int
	URL        string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

var requiredBundleFiles = []string{
	NativeDLLName,
	NativeDetModel,
	NativeRecModel,
	NativeKeysFile,
}

type nativeProcs struct {
	apiVersion       uintptr
	capabilities     uintptr
	lastError        uintptr
	createFromMemory uintptr
	engineDestroy    uintptr
	recognizeRGBA    uintptr
	freeString       uintptr
}

var (
	nativeMu        sync.Mutex
	nativeRunMu     sync.Mutex
	nativeLoaded    bool
	nativeCaps      uint32
	nativePluginDir string
	nativeBundleDir string
	nativeDLL       windows.Handle
	nativeP         nativeProcs
	nativeEnginePtr uintptr
	nativeRefs      int
	nativeIdleTimer *time.Timer
	nativeTimerGen  uint64
)

// Manifest records installed enhanced OCR engine metadata.
type Manifest struct {
	Version     string `json:"version"`
	ModelName   string `json:"modelName"`
	InstalledAt string `json:"installedAt"`
	TotalBytes  int64  `json:"totalBytes"`
	SHA256      string `json:"sha256,omitempty"`
}

// SetNativePluginDir records PureShot's OCR data directory as a runtime DLL/model search location.
func SetNativePluginDir(dir string) {
	nativeMu.Lock()
	nativePluginDir = strings.TrimSpace(dir)
	nativeMu.Unlock()
}

func stopNativeIdleTimerLocked() {
	nativeTimerGen++
	if nativeIdleTimer != nil {
		nativeIdleTimer.Stop()
		nativeIdleTimer = nil
	}
}

func scheduleNativeIdleTimerLocked(delay time.Duration) {
	if delay <= 0 {
		delay = nativeIdleUnloadDelay
	}
	nativeTimerGen++
	gen := nativeTimerGen
	if nativeIdleTimer != nil {
		nativeIdleTimer.Stop()
	}
	nativeIdleTimer = time.AfterFunc(delay, func() {
		nativeMu.Lock()
		defer nativeMu.Unlock()
		if gen != nativeTimerGen || !nativeLoaded || nativeRefs > 0 {
			return
		}
		nativeIdleTimer = nil
		unloadNativeLocked()
	})
}

func unloadNativeLocked() bool {
	if !nativeLoaded || nativeRefs > 0 {
		return false
	}
	if nativeEnginePtr != 0 && nativeP.engineDestroy != 0 {
		_, _, _ = syscall.SyscallN(nativeP.engineDestroy, nativeEnginePtr)
	}
	nativeEnginePtr = 0
	nativeP = nativeProcs{}
	nativeLoaded = false
	nativeCaps = 0
	nativeBundleDir = ""
	h := nativeDLL
	nativeDLL = 0
	if h != 0 {
		_ = windows.FreeLibrary(h)
	}
	return true
}

// UnloadNative releases pureocr_engine.dll and cached MNN session when idle.
func UnloadNative() bool {
	nativeMu.Lock()
	defer nativeMu.Unlock()
	stopNativeIdleTimerLocked()
	return unloadNativeLocked()
}

// ResetNativeLoader clears idle DLL bindings so a newly downloaded bundle can be loaded.
func ResetNativeLoader() {
	UnloadNative()
}

// NativeLoadedFast reports whether pureocr_engine.dll and its model session are currently loaded.
func NativeLoadedFast() (bool, uint32) {
	nativeMu.Lock()
	defer nativeMu.Unlock()
	return nativeLoaded, nativeCaps
}

// NativeCandidateDirs returns ordered search directories for the enhanced OCR bundle.
func NativeCandidateDirs(pluginDir string) []string {
	var out []string
	if strings.TrimSpace(pluginDir) != "" {
		out = append(out, strings.TrimSpace(pluginDir))
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		out = append(out,
			filepath.Join(exeDir, "libs", "ocr"),
			exeDir,
		)
	}
	out = append(out,
		filepath.Join("libs", "ocr"),
		filepath.Join("..", "..", "libs", "ocr"),
		filepath.Join("..", "..", "..", "libs", "ocr"),
	)
	return out
}

func hasCompleteBundleInDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	for _, name := range requiredBundleFiles {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.IsDir() || info.Size() == 0 {
			return false
		}
	}
	return true
}

// FindNativeBundleDir returns the first directory containing the complete enhanced OCR bundle.
func FindNativeBundleDir(pluginDir string) (string, bool) {
	for _, dir := range NativeCandidateDirs(pluginDir) {
		if hasCompleteBundleInDir(dir) {
			return dir, true
		}
	}
	return "", false
}

// HasNativeBundle reports whether a complete enhanced OCR bundle exists on disk.
func HasNativeBundle() bool {
	nativeMu.Lock()
	pluginDir := nativePluginDir
	nativeMu.Unlock()
	_, ok := FindNativeBundleDir(pluginDir)
	return ok
}

// ProbeNativeEngine temporarily loads dllPath and verifies its ABI version and capability flags.
func ProbeNativeEngine(dllPath string) (apiVer, caps uint32, err error) {
	h, err := windows.LoadLibrary(dllPath)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: %w", i18n.F("无法加载 %s", "Failed to load %s", filepath.Base(dllPath)), err)
	}
	defer func() { _ = windows.FreeLibrary(h) }()

	verProc, err := windows.GetProcAddress(h, "pocr_api_version")
	if err != nil || verProc == 0 {
		return 0, 0, errors.New(i18n.F("%s 缺少 pocr_api_version 导出", "%s is missing pocr_api_version export", filepath.Base(dllPath)))
	}
	capsProc, err := windows.GetProcAddress(h, "pocr_capabilities")
	if err != nil || capsProc == 0 {
		return 0, 0, errors.New(i18n.F("%s 缺少 pocr_capabilities 导出", "%s is missing pocr_capabilities export", filepath.Base(dllPath)))
	}
	verRet, _, _ := syscall.SyscallN(verProc)
	if uint32(verRet) != NativeAPIVersion {
		return uint32(verRet), 0, fmt.Errorf("%s (0x%08X)", i18n.F("%s API 版本不匹配", "%s API version mismatch", filepath.Base(dllPath)), uint32(verRet))
	}
	capsRet, _, _ := syscall.SyscallN(capsProc)
	return uint32(verRet), uint32(capsRet), nil
}

func acquireNative() (nativeProcs, uintptr, error) {
	nativeMu.Lock()
	defer nativeMu.Unlock()
	stopNativeIdleTimerLocked()
	if !nativeLoaded {
		if err := loadNativeLocked(); err != nil {
			return nativeProcs{}, 0, err
		}
	}
	nativeRefs++
	return nativeP, nativeEnginePtr, nil
}

func releaseNative() {
	nativeMu.Lock()
	if nativeRefs > 0 {
		nativeRefs--
	}
	if nativeRefs == 0 && nativeLoaded {
		scheduleNativeIdleTimerLocked(nativeIdleUnloadDelay)
	}
	nativeMu.Unlock()
}

func loadNativeLocked() error {
	dir, ok := FindNativeBundleDir(nativePluginDir)
	if !ok {
		return ErrEnhancedNotInstalled
	}
	dllPath := filepath.Join(dir, NativeDLLName)
	h, err := windows.LoadLibrary(dllPath)
	if err != nil {
		return fmt.Errorf("load %s: %w", NativeDLLName, err)
	}

	var p nativeProcs
	specs := []struct {
		name string
		dst  *uintptr
	}{
		{"pocr_api_version", &p.apiVersion},
		{"pocr_capabilities", &p.capabilities},
		{"pocr_last_error", &p.lastError},
		{"pocr_engine_create_from_memory", &p.createFromMemory},
		{"pocr_engine_destroy", &p.engineDestroy},
		{"pocr_recognize_rgba", &p.recognizeRGBA},
		{"pocr_free_string", &p.freeString},
	}
	for _, sp := range specs {
		addr, gerr := windows.GetProcAddress(h, sp.name)
		if gerr != nil || addr == 0 {
			_ = windows.FreeLibrary(h)
			return fmt.Errorf("%s missing %s: %w", NativeDLLName, sp.name, gerr)
		}
		*sp.dst = addr
	}

	verRet, _, _ := syscall.SyscallN(p.apiVersion)
	if uint32(verRet) != NativeAPIVersion {
		_ = windows.FreeLibrary(h)
		return fmt.Errorf("%s API version mismatch: 0x%08X", NativeDLLName, uint32(verRet))
	}
	capsRet, _, _ := syscall.SyscallN(p.capabilities)

	detBytes, err := os.ReadFile(filepath.Join(dir, NativeDetModel))
	if err != nil {
		_ = windows.FreeLibrary(h)
		return fmt.Errorf("read %s: %w", NativeDetModel, err)
	}
	recBytes, err := os.ReadFile(filepath.Join(dir, NativeRecModel))
	if err != nil {
		_ = windows.FreeLibrary(h)
		return fmt.Errorf("read %s: %w", NativeRecModel, err)
	}
	keysBytes, err := os.ReadFile(filepath.Join(dir, NativeKeysFile))
	if err != nil {
		_ = windows.FreeLibrary(h)
		return fmt.Errorf("read %s: %w", NativeKeysFile, err)
	}
	if len(detBytes) == 0 || len(recBytes) == 0 || len(keysBytes) == 0 {
		_ = windows.FreeLibrary(h)
		return errors.New("ocr: model bundle contains empty file")
	}

	threads := runtime.NumCPU()
	if threads > 4 {
		threads = 4
	}
	if threads < 1 {
		threads = 1
	}

	var enginePtr uintptr
	rc, _, _ := syscall.SyscallN(
		p.createFromMemory,
		uintptr(unsafe.Pointer(&detBytes[0])),
		uintptr(len(detBytes)),
		uintptr(unsafe.Pointer(&recBytes[0])),
		uintptr(len(recBytes)),
		uintptr(unsafe.Pointer(&keysBytes[0])),
		uintptr(len(keysBytes)),
		uintptr(threads),
		uintptr(unsafe.Pointer(&enginePtr)),
	)
	runtime.KeepAlive(detBytes)
	runtime.KeepAlive(recBytes)
	runtime.KeepAlive(keysBytes)
	if int32(rc) != 0 || enginePtr == 0 {
		errMsg := readNativeLastError(p.lastError)
		_ = windows.FreeLibrary(h)
		if errMsg == "" {
			errMsg = fmt.Sprintf("code %d", int32(rc))
		}
		return fmt.Errorf("%s init failed: %s", NativeDLLName, errMsg)
	}

	nativeDLL = h
	nativeP = p
	nativeCaps = uint32(capsRet)
	nativeEnginePtr = enginePtr
	nativeBundleDir = dir
	nativeLoaded = true
	return nil
}

func readNativeLastError(proc uintptr) string {
	if proc == 0 {
		return ""
	}
	ptr, _, _ := syscall.SyscallN(proc)
	return cStringFromPtr(ptr)
}

func cStringFromPtr(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	const maxLen = 16 << 20
	var length int
	for length < maxLen {
		b := *(*byte)(unsafe.Add(unsafe.Pointer(ptr), length))
		if b == 0 {
			break
		}
		length++
	}
	if length == 0 {
		return ""
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), length)
	return string(raw)
}

type nativeRecognizePayload struct {
	Lines []struct {
		Text       string  `json:"text"`
		X          float32 `json:"x"`
		Y          float32 `json:"y"`
		W          float32 `json:"w"`
		H          float32 `json:"h"`
		Confidence float32 `json:"confidence"`
	} `json:"lines"`
}

// NativeBackend runs PP-OCRv5 Mobile via pureocr_engine.dll (MNN static engine).
type NativeBackend struct{}

func (NativeBackend) ID() string { return EngineEnhanced }

func (NativeBackend) Label() string { return NativeModelName }

func (NativeBackend) Available() bool {
	if loaded, _ := NativeLoadedFast(); loaded {
		return true
	}
	return HasNativeBundle()
}

func (NativeBackend) Recognize(ctx context.Context, img *image.RGBA, opts Options) (*Result, error) {
	if img == nil || img.Bounds().Empty() {
		return nil, ErrEmptyImage
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start := time.Now()
	p, eng, err := acquireNative()
	if err != nil {
		return nil, err
	}
	defer releaseNative()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if len(img.Pix) == 0 {
		return nil, ErrEmptyImage
	}

	var outPtr uintptr
	nativeRunMu.Lock()
	rc, _, _ := syscall.SyscallN(
		p.recognizeRGBA,
		eng,
		uintptr(unsafe.Pointer(&img.Pix[0])),
		uintptr(int32(w)),
		uintptr(int32(h)),
		uintptr(int32(img.Stride)),
		uintptr(unsafe.Pointer(&outPtr)),
	)
	nativeRunMu.Unlock()
	runtime.KeepAlive(img)
	if outPtr != 0 {
		defer func() {
			_, _, _ = syscall.SyscallN(p.freeString, outPtr)
		}()
	}
	if int32(rc) != 0 {
		msg := readNativeLastError(p.lastError)
		if msg == "" {
			msg = fmt.Sprintf("error %d", int32(rc))
		}
		return nil, fmt.Errorf("native ocr recognize: %s", msg)
	}
	if outPtr == 0 {
		return &Result{
			EngineID:    EngineEnhanced,
			EngineLabel: NativeModelName,
			Language:    "zh/en/ja",
			ElapsedMs:   time.Since(start).Milliseconds(),
		}, nil
	}

	jsonStr := cStringFromPtr(outPtr)
	var payload nativeRecognizePayload
	if err := json.Unmarshal([]byte(jsonStr), &payload); err != nil {
		return nil, fmt.Errorf("decode native ocr output: %w", err)
	}

	lines := make([]Line, 0, len(payload.Lines))
	for _, item := range payload.Lines {
		t := strings.TrimSpace(item.Text)
		if t == "" {
			continue
		}
		lines = append(lines, Line{
			Text:       t,
			Box:        Box{X: item.X, Y: item.Y, W: item.W, H: item.H},
			Confidence: item.Confidence,
		})
	}

	return &Result{
		EngineID:    EngineEnhanced,
		EngineLabel: NativeModelName,
		Language:    "zh/en/ja",
		Lines:       lines,
		Text:        FormatLines(lines, opts.MergeLines),
		ElapsedMs:   time.Since(start).Milliseconds(),
	}, nil
}

// EngineManager downloads, verifies, installs, and uninstalls the enhanced OCR engine bundle.
type EngineManager struct {
	targetDir       string
	httpClient      *http.Client
	releaseAPIURL   string
	fallbackURL     string
	fallbackSumsURL string
	mirrorPrefixes  map[string]string
	probeFn         func(string) (uint32, uint32, error)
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

// NewEngineManager creates a manager targeting outDir/pureocr_engine.dll + PP-OCRv5 models.
func NewEngineManager(outDir string) *EngineManager {
	return &EngineManager{
		targetDir:     strings.TrimSpace(outDir),
		httpClient:    newFastFailoverHTTPClient(),
		releaseAPIURL: DefaultEngineAPI,
		probeFn:       ProbeNativeEngine,
	}
}

// TargetDir returns the managed directory for the enhanced OCR bundle.
func (m *EngineManager) TargetDir() string {
	return m.targetDir
}

// ManagedDLLPath returns targetDir/pureocr_engine.dll.
func (m *EngineManager) ManagedDLLPath() string {
	if m.targetDir == "" {
		return NativeDLLName
	}
	return filepath.Join(m.targetDir, NativeDLLName)
}

// IsInstalled reports whether all required enhanced OCR files exist in targetDir.
func (m *EngineManager) IsInstalled() bool {
	return hasCompleteBundleInDir(m.targetDir)
}

func bundleSizeBytes(dir string) int64 {
	if strings.TrimSpace(dir) == "" {
		return 0
	}
	files := append([]string(nil), requiredBundleFiles...)
	files = append(files, NativeLicenseFile, nativeManifest)
	var total int64
	for _, name := range files {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			total += info.Size()
		}
	}
	return total
}

func readManifestFromDir(dir string) (Manifest, bool) {
	if strings.TrimSpace(dir) == "" {
		return Manifest{}, false
	}
	raw, err := os.ReadFile(filepath.Join(dir, nativeManifest))
	if err != nil {
		return Manifest{}, false
	}
	var mf Manifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return Manifest{}, false
	}
	return mf, true
}

// InstalledSizeBytes returns total bytes occupied by the enhanced OCR bundle in targetDir.
func (m *EngineManager) InstalledSizeBytes() int64 {
	return bundleSizeBytes(m.targetDir)
}

// ReadManifest reads manifest.json from targetDir if present.
func (m *EngineManager) ReadManifest() (Manifest, bool) {
	return readManifestFromDir(m.targetDir)
}

// Uninstall unloads the native DLL and removes enhanced OCR bundle files from targetDir.
func (m *EngineManager) Uninstall() error {
	UnloadNative()
	if m.targetDir == "" {
		return nil
	}
	files := append([]string(nil), requiredBundleFiles...)
	files = append(files, NativeLicenseFile, nativeManifest)
	for _, name := range files {
		p := filepath.Join(m.targetDir, name)
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// Download fetches pureocr-engine-x64.7z and SHA256SUMS.txt, verifies SHA-256,
// extracts the bundle, validates the DLL ABI, and installs atomically into targetDir.
func (m *EngineManager) Download(ctx context.Context, source, customURL string, onProgress func(downloaded, total int64)) error {
	return m.DownloadWithProgress(ctx, source, customURL, func(pr DownloadProgress) {
		if onProgress != nil && pr.Stage == "download" {
			onProgress(pr.Downloaded, pr.Total)
		}
	})
}

// DownloadWithProgress behaves like Download and additionally reports the active mirror source and stage.
func (m *EngineManager) DownloadWithProgress(ctx context.Context, source, customURL string, onProgress func(DownloadProgress)) error {
	if m.targetDir == "" {
		return errors.New("ocr output directory is not configured")
	}
	if err := os.MkdirAll(m.targetDir, 0o755); err != nil {
		return err
	}

	rawAssetURL, rawSumsURL, releaseVer := m.resolveAssetURLs(ctx, source)
	assetCands := BuildMirrorCandidates(source, customURL, rawAssetURL, m.mirrorPrefixes)

	tmpDir, err := os.MkdirTemp(m.targetDir, "ocr-dl-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// Fetch SHA256SUMS.txt from candidate sources first.
	sumsCands := m.buildSumsCandidates(source, customURL, rawSumsURL)
	var expectedHash string
	var sumsErr error
	var sawSums404 bool
	workingMirrorIdx := -1
	for i, sURL := range sumsCands {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if onProgress != nil {
			onProgress(DownloadProgress{
				SourceLabel: mirrorSourceLabel(sURL),
				Stage:       "checksum",
			})
		}
		sumsPath := filepath.Join(tmpDir, DefaultChecksumsAsset)
		if err := m.downloadFile(ctx, sURL, sumsPath, nil); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			var st *httpStatusError
			if errors.As(err, &st) && st.StatusCode == http.StatusNotFound {
				sawSums404 = true
			}
			sumsErr = err
			continue
		}
		rawSums, rerr := os.ReadFile(sumsPath)
		if rerr != nil {
			sumsErr = rerr
			continue
		}
		h, perr := parseSHA256Sums(string(rawSums), DefaultEngineAsset)
		if perr != nil {
			sumsErr = perr
			continue
		}
		expectedHash = h
		workingMirrorIdx = i
		break
	}
	if expectedHash == "" {
		if sawSums404 {
			return fmt.Errorf("%w: %s", ErrEngineReleaseNotFound, DefaultChecksumsAsset)
		}
		if sumsErr != nil {
			return fmt.Errorf("fetch %s: %w", DefaultChecksumsAsset, sumsErr)
		}
		return fmt.Errorf("failed to resolve SHA-256 checksum for %s", DefaultEngineAsset)
	}

	// Promote the healthy mirror that served checksums so the archive download skips dead mirrors.
	if workingMirrorIdx > 0 && workingMirrorIdx < len(assetCands) {
		promoted := make([]string, 0, len(assetCands))
		promoted = append(promoted, assetCands[workingMirrorIdx])
		promoted = append(promoted, assetCands[:workingMirrorIdx]...)
		promoted = append(promoted, assetCands[workingMirrorIdx+1:]...)
		assetCands = promoted
	}

	var lastErr error
	var sawAsset404 bool
	for _, urlStr := range assetCands {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		srcLabel := mirrorSourceLabel(urlStr)
		if onProgress != nil {
			onProgress(DownloadProgress{
				SourceLabel: srcLabel,
				Stage:       "download",
			})
		}
		arcPath := filepath.Join(tmpDir, DefaultEngineAsset)
		var lastTotal int64
		if err := m.downloadFile(ctx, urlStr, arcPath, func(dl, total int64) {
			if total > 0 {
				lastTotal = total
			} else if dl > lastTotal {
				lastTotal = dl
			}
			if onProgress != nil {
				onProgress(DownloadProgress{
					SourceLabel: srcLabel,
					Stage:       "download",
					Downloaded:  dl,
					Total:       total,
				})
			}
		}); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			var st *httpStatusError
			if errors.As(err, &st) && st.StatusCode == http.StatusNotFound {
				sawAsset404 = true
			}
			lastErr = err
			continue
		}
		actualHash, err := fileSHA256Hex(arcPath)
		if err != nil {
			lastErr = err
			continue
		}
		if !strings.EqualFold(actualHash, expectedHash) {
			lastErr = fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s", DefaultEngineAsset, actualHash, expectedHash)
			continue
		}
		if onProgress != nil {
			onProgress(DownloadProgress{
				SourceLabel: srcLabel,
				Stage:       "install",
				Downloaded:  lastTotal,
				Total:       lastTotal,
			})
		}
		if err := m.installFromArchive(arcPath, releaseVer, expectedHash); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	if sawAsset404 {
		var st *httpStatusError
		if errors.As(lastErr, &st) && st.StatusCode == http.StatusNotFound {
			return fmt.Errorf("%w: %s", ErrEngineReleaseNotFound, DefaultEngineAsset)
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("all pureocr-engine download sources failed")
}

// ImportLocal validates, extracts, probes, and installs a local pureocr-engine-x64.7z archive.
func (m *EngineManager) ImportLocal(archivePath string) error {
	if m.targetDir == "" {
		return errors.New("ocr output directory is not configured")
	}
	p := strings.TrimSpace(archivePath)
	if p == "" {
		return errors.New("archive path is required")
	}
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if info.IsDir() || !strings.EqualFold(filepath.Ext(p), ".7z") {
		return errors.New("expected a pureocr-engine .7z archive file")
	}
	if err := os.MkdirAll(m.targetDir, 0o755); err != nil {
		return err
	}
	shaHex, err := fileSHA256Hex(p)
	if err != nil {
		return err
	}
	return m.installFromArchive(p, "local-import", shaHex)
}

func (m *EngineManager) installFromArchive(arcPath, releaseVer, expectedHash string) error {
	stageDir, err := os.MkdirTemp(m.targetDir, "ocr-stage-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	if err := extractBundleFrom7z(arcPath, stageDir); err != nil {
		return err
	}
	tmpDLL := filepath.Join(stageDir, NativeDLLName)
	if m.probeFn != nil {
		if _, _, err := m.probeFn(tmpDLL); err != nil {
			return err
		}
	}

	UnloadNative()

	installFiles := append([]string(nil), requiredBundleFiles...)
	if info, err := os.Stat(filepath.Join(stageDir, NativeLicenseFile)); err == nil && !info.IsDir() {
		installFiles = append(installFiles, NativeLicenseFile)
	}
	var totalBytes int64
	for _, name := range installFiles {
		src := filepath.Join(stageDir, name)
		dst := filepath.Join(m.targetDir, name)
		_ = os.Remove(dst)
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		if info, err := os.Stat(dst); err == nil {
			totalBytes += info.Size()
		}
	}

	mf := Manifest{
		Version:     releaseVer,
		ModelName:   NativeModelName,
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
		TotalBytes:  totalBytes,
		SHA256:      expectedHash,
	}
	if mfBytes, err := json.MarshalIndent(mf, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(m.targetDir, nativeManifest), mfBytes, 0o644)
	}
	SetNativePluginDir(m.targetDir)
	return nil
}

func (m *EngineManager) buildSumsCandidates(source, customURL, rawSumsURL string) []string {
	var derivedCustom string
	if c := strings.TrimSpace(customURL); c != "" && strings.HasSuffix(strings.ToLower(c), ".7z") {
		if idx := strings.LastIndex(c, "/"); idx > 0 {
			derivedCustom = c[:idx+1] + DefaultChecksumsAsset
		}
	} else {
		derivedCustom = customURL
	}
	return BuildMirrorCandidates(source, derivedCustom, rawSumsURL, m.mirrorPrefixes)
}

func (m *EngineManager) resolveAssetURLs(ctx context.Context, source string) (assetURL, sumsURL, version string) {
	assetURL = strings.TrimSpace(m.fallbackURL)
	if assetURL == "" {
		assetURL = fmt.Sprintf("https://github.com/WangsYi/PureUtils/releases/download/%s/%s", DefaultEngineTag, DefaultEngineAsset)
	}
	sumsURL = strings.TrimSpace(m.fallbackSumsURL)
	if sumsURL == "" {
		if idx := strings.LastIndex(assetURL, "/"); idx > 0 {
			sumsURL = assetURL[:idx+1] + DefaultChecksumsAsset
		} else {
			sumsURL = fmt.Sprintf("https://github.com/WangsYi/PureUtils/releases/download/%s/%s", DefaultEngineTag, DefaultChecksumsAsset)
		}
	}
	version = DefaultEngineTag

	apiURL := strings.TrimSpace(m.releaseAPIURL)
	// Skip blocked direct api.github.com queries under mirror/auto modes when using default fixed tag URLs.
	if apiURL == "" || (apiURL == DefaultEngineAPI && strings.ToLower(strings.TrimSpace(source)) != "github") {
		return assetURL, sumsURL, version
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, m.releaseAPIURL, nil)
	if err != nil {
		return assetURL, sumsURL, version
	}
	req.Header.Set("User-Agent", "PureUtils-PureShot-OCR")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return assetURL, sumsURL, version
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return assetURL, sumsURL, version
	}
	var payload struct {
		TagName string `json:"tag_name"`
		Name    string `json:"name"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return assetURL, sumsURL, version
	}
	if strings.TrimSpace(payload.TagName) != "" {
		version = strings.TrimSpace(payload.TagName)
	}
	for _, a := range payload.Assets {
		u := strings.TrimSpace(a.BrowserDownloadURL)
		if u == "" {
			continue
		}
		if strings.EqualFold(a.Name, DefaultEngineAsset) {
			assetURL = u
		} else if strings.EqualFold(a.Name, DefaultChecksumsAsset) {
			sumsURL = u
		}
	}
	return assetURL, sumsURL, version
}

// BuildMirrorCandidates returns ordered mirror URLs matching PureUtils' download settings.
func BuildMirrorCandidates(source, customURL, rawGH string, overrides map[string]string) []string {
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
		low := strings.ToLower(custom)
		if strings.Contains(custom, "{url}") {
			appendUnique(strings.ReplaceAll(custom, "{url}", rawGH))
		} else if strings.HasSuffix(low, ".7z") || strings.HasSuffix(low, ".txt") {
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

func mirrorSourceLabel(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "mirror"
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "mirror"
	}
	if host == "github.com" {
		return "GitHub"
	}
	return host
}

func (m *EngineManager) downloadFile(ctx context.Context, urlStr, dst string, onProgress func(downloaded, total int64)) error {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "PureUtils-PureShot-OCR")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &httpStatusError{StatusCode: resp.StatusCode, URL: urlStr}
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 32*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return werr
			}
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			_ = out.Close()
			return rerr
		}
	}
	return out.Close()
}

func parseSHA256Sums(content, targetName string) (string, error) {
	sc := bufio.NewScanner(strings.NewReader(content))
	var singleFallback string
	lineCount := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lineCount++
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		hashHex := strings.TrimSpace(fields[0])
		if !isSHA256Hex(hashHex) {
			continue
		}
		if len(fields) == 1 {
			singleFallback = hashHex
			continue
		}
		namePart := strings.TrimPrefix(fields[len(fields)-1], "*")
		if strings.EqualFold(filepath.Base(namePart), targetName) {
			return strings.ToLower(hashHex), nil
		}
	}
	if lineCount == 1 && singleFallback != "" {
		return strings.ToLower(singleFallback), nil
	}
	return "", fmt.Errorf("checksum entry for %s not found in %s", targetName, DefaultChecksumsAsset)
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func extractBundleFrom7z(src7z, dstDir string) error {
	r, err := sevenzip.OpenReader(src7z)
	if err != nil {
		return err
	}
	defer r.Close()

	want := map[string]bool{
		strings.ToLower(NativeDLLName):     true,
		strings.ToLower(NativeDetModel):    true,
		strings.ToLower(NativeRecModel):    true,
		strings.ToLower(NativeKeysFile):    true,
		strings.ToLower(NativeLicenseFile): true,
	}
	extracted := map[string]bool{}

	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		low := strings.ToLower(base)
		if !want[low] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		// Normalize canonical casing on extracted filename.
		outName := base
		for _, req := range requiredBundleFiles {
			if strings.EqualFold(req, base) {
				outName = req
				break
			}
		}
		if strings.EqualFold(NativeLicenseFile, base) {
			outName = NativeLicenseFile
		}
		out, err := os.Create(filepath.Join(dstDir, outName))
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
		if closeErr != nil {
			return closeErr
		}
		extracted[low] = true
	}

	for _, req := range requiredBundleFiles {
		if !extracted[strings.ToLower(req)] {
			return fmt.Errorf("%s not found in %s", req, filepath.Base(src7z))
		}
	}
	return nil
}
