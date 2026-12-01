//go:build windows

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// EngineAPIVersion matches PRE_API_VERSION in tools/build-purerecord-engine/purerecord_engine.h.
	EngineAPIVersion uint32 = 0x00010000

	CapWGC             uint32 = 1 << 0
	CapDXGI            uint32 = 1 << 1
	CapGDI             uint32 = 1 << 2
	CapWASAPI          uint32 = 1 << 3
	CapProcessLoopback uint32 = 1 << 4
	CapHardwareMF      uint32 = 1 << 5
	CapLibx264         uint32 = 1 << 6
	CapGIFPalette      uint32 = 1 << 7

	SourceRegion  uint32 = 0
	SourceMonitor uint32 = 1
	SourceWindow  uint32 = 2

	FlagLosslessRaw uint32 = 1 << 0

	defaultEngineTag   = "purerecord-engine"
	defaultEngineAsset = "purerecord-engine-x64.7z"
	defaultEngineAPI   = "https://api.github.com/repos/WangsYi/PureUtils/releases/tags/purerecord-engine"
)

// C ABI mirrors matching tools/build-purerecord-engine/purerecord_engine.h (Win64 alignment).
type preRecordConfig struct {
	Size                 uint32
	SourceMode           uint32
	Left                 int32
	Top                  int32
	Width                int32
	Height               int32
	HWND                 uint64
	TargetPID            uint32
	FPS                  int32
	VideoKbps            int32
	AudioKbps            int32
	RecordSystemAudio    int32
	RecordMicAudio       int32
	GameProcessAudioOnly int32
	IncludeCursor        int32
	PreferHardwareEnc    int32
	ReservedFlags        uint32
	OutputPathUTF8       uintptr
}

type preStats struct {
	Size          uint32
	CaptureMethod uint32
	ElapsedMs     int64
	BytesWritten  int64
	FramesEncoded int64
	DroppedFrames int64
	Paused        int32
	Active        int32
	UsingHardware int32
	Reserved      int32
}

type preMediaInfo struct {
	Size        uint32
	Width       int32
	Height      int32
	HasAudio    int32
	FastStart   int32
	Reserved    int32
	FPS         float64
	DurationSec float64
	SizeBytes   int64
	VideoCodec  [32]byte
	PixFmt      [32]byte
	AudioCodec  [32]byte
}

type preMP4Opts struct {
	Size              uint32
	Width             int32
	Height            int32
	FPS               int32
	VideoKbps         int32
	AudioKbps         int32
	CRF               int32
	PreferHardwareEnc int32
}

type preGIFOpts struct {
	Size      uint32
	MaxSide   int32
	FPS       int32
	MaxColors int32
}

var (
	engineMu         sync.Mutex
	engineLoaded     bool
	engineCaps       uint32
	engineCapsLoaded bool
	enginePluginDir  string

	preAPIVersion     *syscall.LazyProc
	preCapabilities   *syscall.LazyProc
	preLastError      *syscall.LazyProc
	preSessionCreate  *syscall.LazyProc
	preSessionStart   *syscall.LazyProc
	preSessionPause   *syscall.LazyProc
	preSessionStop    *syscall.LazyProc
	preSessionStats   *syscall.LazyProc
	preSessionDestroy *syscall.LazyProc
	preProbeMedia     *syscall.LazyProc
	preTranscodeMP4   *syscall.LazyProc
	preTranscodeGIF   *syscall.LazyProc
)

// SetEnginePluginDir records PureRecord's plugin data directory as a runtime DLL search location.
func SetEnginePluginDir(dir string) {
	engineMu.Lock()
	enginePluginDir = strings.TrimSpace(dir)
	engineMu.Unlock()
}

// ResetEngineLoader clears cached LazyDLL bindings so a freshly downloaded DLL can be loaded.
func ResetEngineLoader() {
	engineMu.Lock()
	engineLoaded = false
	engineCaps = 0
	engineCapsLoaded = false
	preAPIVersion = nil
	preCapabilities = nil
	preLastError = nil
	preSessionCreate = nil
	preSessionStart = nil
	preSessionPause = nil
	preSessionStop = nil
	preSessionStats = nil
	preSessionDestroy = nil
	preProbeMedia = nil
	preTranscodeMP4 = nil
	preTranscodeGIF = nil
	engineMu.Unlock()
	ResetBackendProbeCache()
}

// EngineLoadedFast reports whether purerecord_engine.dll has already been loaded in-process
// along with any cached capability bitmask, without invoking LoadLibrary or filesystem checks.
func EngineLoadedFast() (loaded bool, caps uint32) {
	engineMu.Lock()
	loaded = engineLoaded
	if engineLoaded && engineCapsLoaded {
		caps = engineCaps
	}
	engineMu.Unlock()
	return loaded, caps
}

// HasEngineDLLFile checks whether purerecord_engine.dll exists on disk in known directories
// without invoking LoadLibrary or PATH lookups.
func HasEngineDLLFile() bool {
	engineMu.Lock()
	pluginDir := enginePluginDir
	engineMu.Unlock()
	for _, cand := range EngineCandidates(pluginDir) {
		if cand == "purerecord_engine.dll" {
			continue
		}
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Size() > 0 {
			return true
		}
	}
	return false
}

// EngineCandidates returns ordered candidate paths for purerecord_engine.dll.
func EngineCandidates(pluginDir string) []string {
	var out []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		out = append(out,
			filepath.Join(dir, "purerecord_engine.dll"),
			filepath.Join(dir, "libs", "recorder", "purerecord_engine.dll"),
		)
	}
	out = append(out,
		filepath.Join("libs", "recorder", "purerecord_engine.dll"),
		filepath.Join("..", "..", "libs", "recorder", "purerecord_engine.dll"),
		filepath.Join("..", "..", "..", "libs", "recorder", "purerecord_engine.dll"),
	)
	if strings.TrimSpace(pluginDir) != "" {
		out = append(out, filepath.Join(pluginDir, "purerecord_engine.dll"))
	}
	out = append(out, "purerecord_engine.dll")
	return out
}

// FindEngineDLL locates the first existing purerecord_engine.dll on disk.
func FindEngineDLL(pluginDir string) (string, bool) {
	for _, cand := range EngineCandidates(pluginDir) {
		if cand == "purerecord_engine.dll" {
			if _, _, err := ProbeEngine(cand); err == nil {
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

// ProbeEngine temporarily loads dllPath and verifies its API version and capability bitmask.
func ProbeEngine(dllPath string) (apiVer, caps uint32, err error) {
	h, err := windows.LoadLibrary(dllPath)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: %w", i18n.F("无法加载 %s", "Failed to load %s", filepath.Base(dllPath)), err)
	}
	defer func() { _ = windows.FreeLibrary(h) }()

	verProc, err := windows.GetProcAddress(h, "pre_api_version")
	if err != nil || verProc == 0 {
		return 0, 0, fmt.Errorf("%s", i18n.F("%s 缺少 pre_api_version 导出", "%s is missing pre_api_version export", filepath.Base(dllPath)))
	}
	capsProc, err := windows.GetProcAddress(h, "pre_capabilities")
	if err != nil || capsProc == 0 {
		return 0, 0, fmt.Errorf("%s", i18n.F("%s 缺少 pre_capabilities 导出", "%s is missing pre_capabilities export", filepath.Base(dllPath)))
	}
	verRet, _, _ := syscall.SyscallN(verProc)
	if uint32(verRet) != EngineAPIVersion {
		return uint32(verRet), 0, fmt.Errorf("%s (0x%08X)", i18n.F("%s API 版本不匹配", "%s API version mismatch", filepath.Base(dllPath)), uint32(verRet))
	}
	capsRet, _, _ := syscall.SyscallN(capsProc)
	return uint32(verRet), uint32(capsRet), nil
}

// LoadEngine locates and binds purerecord_engine.dll lazily without cgo.
func LoadEngine() error {
	engineMu.Lock()
	defer engineMu.Unlock()
	if engineLoaded {
		return nil
	}

	var lastErr error
	for _, cand := range EngineCandidates(enginePluginDir) {
		if cand != "purerecord_engine.dll" {
			if info, err := os.Stat(cand); err != nil || info.IsDir() || info.Size() == 0 {
				continue
			}
		}
		dll := syscall.NewLazyDLL(cand)
		pVer := dll.NewProc("pre_api_version")
		if err := pVer.Find(); err != nil {
			lastErr = err
			continue
		}
		procs := []*syscall.LazyProc{
			pVer,
			dll.NewProc("pre_capabilities"),
			dll.NewProc("pre_last_error"),
			dll.NewProc("pre_session_create"),
			dll.NewProc("pre_session_start"),
			dll.NewProc("pre_session_pause"),
			dll.NewProc("pre_session_stop"),
			dll.NewProc("pre_session_stats"),
			dll.NewProc("pre_session_destroy"),
			dll.NewProc("pre_probe_media"),
			dll.NewProc("pre_transcode_mp4"),
			dll.NewProc("pre_transcode_gif"),
		}
		var missing error
		for _, p := range procs {
			if err := p.Find(); err != nil {
				missing = err
				break
			}
		}
		if missing != nil {
			lastErr = missing
			continue
		}
		verRet, _, _ := pVer.Call()
		if uint32(verRet) != EngineAPIVersion {
			lastErr = fmt.Errorf("purerecord_engine API mismatch: 0x%08X", uint32(verRet))
			continue
		}

		capsRet, _, _ := procs[1].Call()

		preAPIVersion = procs[0]
		preCapabilities = procs[1]
		preLastError = procs[2]
		preSessionCreate = procs[3]
		preSessionStart = procs[4]
		preSessionPause = procs[5]
		preSessionStop = procs[6]
		preSessionStats = procs[7]
		preSessionDestroy = procs[8]
		preProbeMedia = procs[9]
		preTranscodeMP4 = procs[10]
		preTranscodeGIF = procs[11]
		engineCaps = uint32(capsRet)
		engineCapsLoaded = true
		engineLoaded = true
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("purerecord_engine.dll not found")
	}
	return lastErr
}

// EngineAvailable reports whether native purerecord_engine.dll is loaded and ready.
func EngineAvailable() bool {
	return LoadEngine() == nil
}

// EngineCapabilities returns the capability bitmask exported by purerecord_engine.dll.
func EngineCapabilities() uint32 {
	engineMu.Lock()
	if engineLoaded && engineCapsLoaded {
		caps := engineCaps
		engineMu.Unlock()
		return caps
	}
	engineMu.Unlock()

	if err := LoadEngine(); err != nil {
		return 0
	}

	engineMu.Lock()
	if engineLoaded && engineCapsLoaded {
		caps := engineCaps
		engineMu.Unlock()
		return caps
	}
	proc := preCapabilities
	engineMu.Unlock()
	if proc == nil {
		return 0
	}
	v, _, _ := proc.Call()
	caps := uint32(v)
	engineMu.Lock()
	if engineLoaded {
		engineCaps = caps
		engineCapsLoaded = true
	}
	engineMu.Unlock()
	return caps
}

func engineError(fallbackCode int32) error {
	if preLastError != nil {
		ptr, _, _ := preLastError.Call()
		if ptr != 0 {
			msg := strings.TrimSpace(windows.BytePtrToString((*byte)(unsafe.Pointer(ptr))))
			if msg != "" {
				return errors.New(msg)
			}
		}
	}
	return fmt.Errorf("purerecord_engine error %d", fallbackCode)
}

func cstr(buf []byte) string {
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

func nativeProbeMedia(path string) (MediaInfo, error) {
	if err := LoadEngine(); err != nil {
		return MediaInfo{}, err
	}
	pBytes, err := windows.BytePtrFromString(path)
	if err != nil {
		return MediaInfo{}, err
	}
	var raw preMediaInfo
	raw.Size = uint32(unsafe.Sizeof(raw))
	rc, _, _ := preProbeMedia.Call(
		uintptr(unsafe.Pointer(pBytes)),
		uintptr(unsafe.Pointer(&raw)),
	)
	runtime.KeepAlive(pBytes)
	if int32(rc) != 0 {
		return MediaInfo{}, engineError(int32(rc))
	}
	return MediaInfo{
		Width:       int(raw.Width),
		Height:      int(raw.Height),
		HasAudio:    raw.HasAudio != 0,
		FastStart:   raw.FastStart != 0,
		FPS:         raw.FPS,
		DurationSec: raw.DurationSec,
		SizeBytes:   raw.SizeBytes,
		VideoCodec:  strings.ToLower(strings.TrimSpace(cstr(raw.VideoCodec[:]))),
		PixFmt:      strings.ToLower(strings.TrimSpace(cstr(raw.PixFmt[:]))),
		AudioCodec:  strings.ToLower(strings.TrimSpace(cstr(raw.AudioCodec[:]))),
	}, nil
}

func nativeTranscodeMP4(inPath, outPath string, plan MP4TranscodePlan, preferHW bool) error {
	if err := LoadEngine(); err != nil {
		return err
	}
	inBytes, err := windows.BytePtrFromString(inPath)
	if err != nil {
		return err
	}
	outBytes, err := windows.BytePtrFromString(outPath)
	if err != nil {
		return err
	}
	var hw int32
	if preferHW {
		hw = 1
	}
	opts := preMP4Opts{
		Size:              uint32(unsafe.Sizeof(preMP4Opts{})),
		Width:             int32(plan.Width),
		Height:            int32(plan.Height),
		FPS:               int32(plan.FPS),
		VideoKbps:         int32(plan.VideoKbps),
		AudioKbps:         int32(plan.AudioKbps),
		CRF:               int32(plan.CRF),
		PreferHardwareEnc: hw,
	}
	rc, _, _ := preTranscodeMP4.Call(
		uintptr(unsafe.Pointer(inBytes)),
		uintptr(unsafe.Pointer(outBytes)),
		uintptr(unsafe.Pointer(&opts)),
	)
	runtime.KeepAlive(inBytes)
	runtime.KeepAlive(outBytes)
	if int32(rc) != 0 {
		return engineError(int32(rc))
	}
	return nil
}

func nativeTranscodeGIF(inPath, outPath string, plan GIFTranscodePlan) error {
	if err := LoadEngine(); err != nil {
		return err
	}
	inBytes, err := windows.BytePtrFromString(inPath)
	if err != nil {
		return err
	}
	outBytes, err := windows.BytePtrFromString(outPath)
	if err != nil {
		return err
	}
	opts := preGIFOpts{
		Size:      uint32(unsafe.Sizeof(preGIFOpts{})),
		MaxSide:   int32(plan.MaxSide),
		FPS:       int32(plan.FPS),
		MaxColors: int32(plan.MaxColors),
	}
	rc, _, _ := preTranscodeGIF.Call(
		uintptr(unsafe.Pointer(inBytes)),
		uintptr(unsafe.Pointer(outBytes)),
		uintptr(unsafe.Pointer(&opts)),
	)
	runtime.KeepAlive(inBytes)
	runtime.KeepAlive(outBytes)
	if int32(rc) != 0 {
		return engineError(int32(rc))
	}
	return nil
}

// EngineManager handles downloading, verifying, and extracting purerecord_engine.dll.
type EngineManager struct {
	targetDir      string
	httpClient     *http.Client
	releaseAPIURL  string
	fallbackURL    string
	mirrorPrefixes map[string]string
	probeFn        func(string) (uint32, uint32, error)
}

// NewEngineManager creates a manager targeting outDir/purerecord_engine.dll.
func NewEngineManager(outDir string) *EngineManager {
	return &EngineManager{
		targetDir:     strings.TrimSpace(outDir),
		httpClient:    &http.Client{Timeout: 0},
		releaseAPIURL: defaultEngineAPI,
		probeFn:       ProbeEngine,
	}
}

// ManagedDLLPath returns outDir/purerecord_engine.dll.
func (m *EngineManager) ManagedDLLPath() string {
	if m.targetDir == "" {
		return "purerecord_engine.dll"
	}
	return filepath.Join(m.targetDir, "purerecord_engine.dll")
}

// Download fetches purerecord-engine-x64.7z via mirrors, extracts purerecord_engine.dll,
// verifies its PE & pre_* ABI exports, installs atomically, and resets the lazy loader.
func (m *EngineManager) Download(ctx context.Context, source, customURL string) error {
	if m.targetDir == "" {
		return errors.New("recorder output directory is not configured")
	}
	if err := os.MkdirAll(m.targetDir, 0o755); err != nil {
		return err
	}
	rawGH := m.resolveAssetURL(ctx)
	cands := BuildEngineMirrorCandidates(source, customURL, rawGH, m.mirrorPrefixes)

	tmpDir, err := os.MkdirTemp(m.targetDir, "engine-dl-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	var lastErr error
	for _, urlStr := range cands {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		arcPath := filepath.Join(tmpDir, defaultEngineAsset)
		if err := m.downloadFile(ctx, urlStr, arcPath); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			lastErr = err
			continue
		}
		tmpDLL := filepath.Join(tmpDir, "purerecord_engine.dll")
		if err := extractEngineDLLFrom7z(arcPath, tmpDLL); err != nil {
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
		ResetEngineLoader()
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("all purerecord-engine download sources failed")
}

func (m *EngineManager) resolveAssetURL(ctx context.Context) string {
	fallback := strings.TrimSpace(m.fallbackURL)
	if fallback == "" {
		fallback = fmt.Sprintf("https://github.com/WangsYi/PureUtils/releases/download/%s/%s", defaultEngineTag, defaultEngineAsset)
	}
	if strings.TrimSpace(m.releaseAPIURL) == "" {
		return fallback
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, m.releaseAPIURL, nil)
	if err != nil {
		return fallback
	}
	req.Header.Set("User-Agent", "PureUtils-PureRecord")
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
		if strings.EqualFold(a.Name, defaultEngineAsset) && strings.TrimSpace(a.BrowserDownloadURL) != "" {
			return strings.TrimSpace(a.BrowserDownloadURL)
		}
	}
	return fallback
}

// BuildEngineMirrorCandidates returns ordered mirror URLs for fetching purerecord_engine.dll.
func BuildEngineMirrorCandidates(source, customURL, rawGH string, overrides map[string]string) []string {
	ghProxy := "https://gh-proxy.org/"
	ghFast := "https://ghfast.top/"
	if overrides != nil {
		if v, ok := overrides["ghproxy"]; ok {
			ghProxy = v
		}
		if v, ok := overrides["ghfast"]; ok {
			ghFast = v
		}
	}
	var out []string
	if custom := strings.TrimSpace(customURL); custom != "" {
		if strings.Contains(custom, "{url}") {
			out = append(out, strings.ReplaceAll(custom, "{url}", rawGH))
		} else if strings.HasSuffix(strings.ToLower(custom), ".7z") {
			out = append(out, custom)
		} else {
			out = append(out, strings.TrimRight(custom, "/")+"/"+rawGH)
		}
	}
	var order []string
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "ghproxy":
		order = []string{"ghproxy", "ghfast", "github"}
	case "ghfast":
		order = []string{"ghfast", "ghproxy", "github"}
	case "github":
		order = []string{"github", "ghproxy", "ghfast"}
	default:
		order = []string{"ghproxy", "ghfast", "github"}
	}
	for _, id := range order {
		switch id {
		case "ghproxy":
			if ghProxy != "" {
				out = append(out, ghProxy+rawGH)
			}
		case "ghfast":
			if ghFast != "" {
				out = append(out, ghFast+rawGH)
			}
		case "github":
			out = append(out, rawGH)
		}
	}
	return out
}

func (m *EngineManager) downloadFile(ctx context.Context, urlStr, dst string) error {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "PureUtils-PureRecord")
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

func extractEngineDLLFrom7z(src7z, dstDLL string) error {
	r, err := sevenzip.OpenReader(src7z)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if f.FileInfo().IsDir() || !strings.EqualFold(filepath.Base(f.Name), "purerecord_engine.dll") {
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
	return errors.New("purerecord_engine.dll not found in 7z archive")
}
