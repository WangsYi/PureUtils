//go:build windows

package engine

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"pureutils/pkg/purekit/core"
)

// CaptureRequest describes a live recording session target and encoding options.
type CaptureRequest struct {
	Mode                 uint32 // SourceRegion | SourceMonitor | SourceWindow
	Rect                 core.RectI
	TargetHWND           uintptr
	TargetPID            uint32
	OutputPath           string
	FPS                  int
	RecordSystemAudio    bool
	RecordMicAudio       bool
	GameProcessAudioOnly bool
	IncludeCursor        bool
	PreferHardwareEnc    bool
	LosslessRaw          bool
	TargetVideoKbps      int // 0 = default / CRF
	AudioKbps            int // 0 = default 128
}

// LiveStats reports telemetry from an active recording session.
type LiveStats struct {
	ElapsedMs     int64
	BytesWritten  int64
	FramesEncoded int64
	DroppedFrames int64
	Paused        bool
	Active        bool
	UsingHardware bool
	CaptureMethod string // "WGC" | "DXGI" | "GDI" | "FFmpeg"
}

// LiveSession represents an in-flight screen/window recording session.
type LiveSession interface {
	Start() error
	SetPaused(paused bool) error
	Stop() error
	Stats() (LiveStats, error)
	Close()
}

// Backend abstracts native DLL and fallback FFmpeg recording/transcoding engines.
type Backend interface {
	Name() string
	Available() bool
	SupportsPause() bool
	SupportsAudio() bool
	Start(req CaptureRequest) (LiveSession, error)
	ProbeMedia(path string) (MediaInfo, error)
	TranscodeMP4(ctx context.Context, inPath, outPath string, plan MP4TranscodePlan, preferHW bool) error
	TranscodeGIF(ctx context.Context, inPath, outPath string, plan GIFTranscodePlan) error
}

// NativeBackend delegates capture and transcode to purerecord_engine.dll.
type NativeBackend struct{}

func (NativeBackend) Name() string        { return "Native (WGC/DXGI/x264)" }
func (NativeBackend) Available() bool     { return EngineAvailable() }
func (NativeBackend) SupportsPause() bool { return true }
func (NativeBackend) SupportsAudio() bool { return true }

func (NativeBackend) Start(req CaptureRequest) (LiveSession, error) {
	if req.OutputPath == "" {
		return nil, errors.New("empty recording output path")
	}
	procs, err := acquireEngine()
	if err != nil {
		return nil, err
	}
	outBytes, err := windows.BytePtrFromString(req.OutputPath)
	if err != nil {
		releaseEngine()
		return nil, err
	}
	fps := req.FPS
	if fps <= 0 {
		fps = 30
	}
	var reservedFlags uint32
	if req.LosslessRaw {
		reservedFlags |= FlagLosslessRaw
	}
	cfg := preRecordConfig{
		Size:                 uint32(unsafe.Sizeof(preRecordConfig{})),
		SourceMode:           req.Mode,
		Left:                 int32(req.Rect.X),
		Top:                  int32(req.Rect.Y),
		Width:                int32(EvenFloor(req.Rect.W)),
		Height:               int32(EvenFloor(req.Rect.H)),
		HWND:                 uint64(req.TargetHWND),
		TargetPID:            req.TargetPID,
		FPS:                  int32(fps),
		VideoKbps:            int32(req.TargetVideoKbps),
		AudioKbps:            int32(req.AudioKbps),
		RecordSystemAudio:    boolToInt32(req.RecordSystemAudio),
		RecordMicAudio:       boolToInt32(req.RecordMicAudio),
		GameProcessAudioOnly: boolToInt32(req.GameProcessAudioOnly),
		IncludeCursor:        boolToInt32(req.IncludeCursor),
		PreferHardwareEnc:    boolToInt32(req.PreferHardwareEnc),
		ReservedFlags:        reservedFlags,
		OutputPathUTF8:       uintptr(unsafe.Pointer(outBytes)),
	}
	if req.Rect.W <= 0 || req.Rect.H <= 0 {
		cfg.Width = 0
		cfg.Height = 0
	}
	var handle uintptr
	rc, _, _ := syscall.SyscallN(
		procs.sessionCreate,
		uintptr(unsafe.Pointer(&cfg)),
		uintptr(unsafe.Pointer(&handle)),
	)
	runtime.KeepAlive(outBytes)
	if int32(rc) != 0 || handle == 0 {
		err := engineError(procs, int32(rc))
		releaseEngine()
		return nil, err
	}
	return &nativeSession{handle: handle, procs: procs}, nil
}

func (NativeBackend) ProbeMedia(path string) (MediaInfo, error) {
	return nativeProbeMedia(path)
}

func (NativeBackend) TranscodeMP4(_ context.Context, inPath, outPath string, plan MP4TranscodePlan, preferHW bool) error {
	return nativeTranscodeMP4(inPath, outPath, plan, preferHW)
}

func (NativeBackend) TranscodeGIF(_ context.Context, inPath, outPath string, plan GIFTranscodePlan) error {
	return nativeTranscodeGIF(inPath, outPath, plan)
}

type nativeSession struct {
	mu     sync.Mutex
	handle uintptr
	procs  engineProcs
	closed bool
}

func (s *nativeSession) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.handle == 0 {
		return errors.New("session closed")
	}
	rc, _, _ := syscall.SyscallN(s.procs.sessionStart, s.handle)
	if int32(rc) != 0 {
		return engineError(s.procs, int32(rc))
	}
	return nil
}

func (s *nativeSession) SetPaused(paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.handle == 0 {
		return errors.New("session closed")
	}
	rc, _, _ := syscall.SyscallN(s.procs.sessionPause, s.handle, uintptr(boolToInt32(paused)))
	if int32(rc) != 0 {
		return engineError(s.procs, int32(rc))
	}
	return nil
}

func (s *nativeSession) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.handle == 0 {
		return nil
	}
	rc, _, _ := syscall.SyscallN(s.procs.sessionStop, s.handle)
	if int32(rc) != 0 {
		return engineError(s.procs, int32(rc))
	}
	return nil
}

func (s *nativeSession) Stats() (LiveStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.handle == 0 {
		return LiveStats{}, errors.New("session closed")
	}
	var st preStats
	st.Size = uint32(unsafe.Sizeof(st))
	rc, _, _ := syscall.SyscallN(s.procs.sessionStats, s.handle, uintptr(unsafe.Pointer(&st)))
	if int32(rc) != 0 {
		return LiveStats{}, engineError(s.procs, int32(rc))
	}
	method := "GDI"
	switch st.CaptureMethod {
	case 1:
		method = "WGC"
	case 2:
		method = "DXGI"
	case 3:
		method = "GDI"
	}
	return LiveStats{
		ElapsedMs:     st.ElapsedMs,
		BytesWritten:  st.BytesWritten,
		FramesEncoded: st.FramesEncoded,
		DroppedFrames: st.DroppedFrames,
		Paused:        st.Paused != 0,
		Active:        st.Active != 0,
		UsingHardware: st.UsingHardware != 0,
		CaptureMethod: method,
	}, nil
}

func (s *nativeSession) Close() {
	s.mu.Lock()
	if s.closed || s.handle == 0 {
		s.mu.Unlock()
		return
	}
	h := s.handle
	procs := s.procs
	s.handle = 0
	s.procs = engineProcs{}
	s.closed = true
	s.mu.Unlock()
	_, _, _ = syscall.SyscallN(procs.sessionDestroy, h)
	releaseEngine()
}

func boolToInt32(v bool) int32 {
	if v {
		return 1
	}
	return 0
}

// ResolveBackend selects the native purerecord_engine.dll backend when available,
// or falls back to a local ffmpeg.exe installation when found.
func ResolveBackend(externalFFmpeg string) Backend {
	nb := NativeBackend{}
	if nb.Available() {
		_ = EngineCapabilities()
		return nb
	}
	fb := NewFFmpegBackend(externalFFmpeg)
	warmupMu.Lock()
	cachedFFmpegExplicit = externalFFmpeg
	cachedFFmpegPath = fb.ffmpegPath
	cachedFFprobePath = fb.ffprobePath
	cachedFFmpegChecked = true
	warmupMu.Unlock()
	if fb.Available() {
		return fb
	}
	return nil
}

var (
	warmupMu             sync.Mutex
	warmupInFlight       = map[string][]func(Backend){}
	cachedFFmpegExplicit string
	cachedFFmpegPath     string
	cachedFFprobePath    string
	cachedFFmpegChecked  bool
)

// ResetBackendProbeCache clears cached external FFmpeg discovery results.
func ResetBackendProbeCache() {
	warmupMu.Lock()
	cachedFFmpegExplicit = ""
	cachedFFmpegPath = ""
	cachedFFprobePath = ""
	cachedFFmpegChecked = false
	warmupMu.Unlock()
}

// PeekBackendFast inspects already-loaded or cached recorder backends without triggering
// synchronous DLL loads or external process lookups.
func PeekBackendFast(externalFFmpeg string) (backend Backend, resolved bool, likelyAvailable bool) {
	if loaded, _ := EngineLoadedFast(); loaded {
		return NativeBackend{}, true, true
	}
	if HasEngineDLLFile() {
		return nil, false, true
	}
	warmupMu.Lock()
	checked := cachedFFmpegChecked && cachedFFmpegExplicit == externalFFmpeg
	ffPath := cachedFFmpegPath
	fpPath := cachedFFprobePath
	warmupMu.Unlock()
	if checked {
		if ffPath != "" {
			return &FFmpegBackend{ffmpegPath: ffPath, ffprobePath: fpPath}, true, true
		}
		return nil, true, false
	}
	return nil, false, false
}

// WarmupBackendAsync resolves the recorder backend on a background goroutine (deduplicated per
// externalFFmpeg path) and invokes optional onDone when ready.
func WarmupBackendAsync(externalFFmpeg string, onDone func(Backend)) {
	if b, resolved, _ := PeekBackendFast(externalFFmpeg); resolved {
		if onDone != nil {
			go onDone(b)
		}
		return
	}
	warmupMu.Lock()
	if waitList, active := warmupInFlight[externalFFmpeg]; active {
		if onDone != nil {
			warmupInFlight[externalFFmpeg] = append(waitList, onDone)
		}
		warmupMu.Unlock()
		return
	}
	var cbs []func(Backend)
	if onDone != nil {
		cbs = append(cbs, onDone)
	}
	warmupInFlight[externalFFmpeg] = cbs
	warmupMu.Unlock()

	go func() {
		b := ResolveBackend(externalFFmpeg)
		warmupMu.Lock()
		waiters := warmupInFlight[externalFFmpeg]
		delete(warmupInFlight, externalFFmpeg)
		warmupMu.Unlock()
		for _, cb := range waiters {
			if cb != nil {
				cb(b)
			}
		}
	}()
}

// FormatNativeEngineName formats a display label for the loaded native engine capabilities.
func FormatNativeEngineName(caps uint32) string {
	return formatNativeEngineName(caps)
}

func formatNativeEngineName(caps uint32) string {
	method := "GDI"
	if caps&CapWGC != 0 {
		method = "WGC/DXGI"
	} else if caps&CapDXGI != 0 {
		method = "DXGI"
	}
	return fmt.Sprintf("Native %s", method)
}

// EngineSummary describes the active recording engine for UI display.
func EngineSummary(externalFFmpeg string) (name string, isNative bool, ok bool) {
	if EngineAvailable() {
		return formatNativeEngineName(EngineCapabilities()), true, true
	}
	if fb := NewFFmpegBackend(externalFFmpeg); fb.Available() {
		return "FFmpeg CLI", false, true
	}
	return "", false, false
}

// EngineSummaryFast returns the cached recording engine summary without blocking UI renders on
// synchronous DLL loads or PATH scans. probing reports whether detection is not finished yet.
func EngineSummaryFast(externalFFmpeg string) (name string, isNative bool, ok bool, probing bool) {
	if loaded, caps := EngineLoadedFast(); loaded {
		return formatNativeEngineName(caps), true, true, false
	}
	if HasEngineDLLFile() {
		return "", false, true, true
	}
	warmupMu.Lock()
	checked := cachedFFmpegChecked && cachedFFmpegExplicit == externalFFmpeg
	ffPath := cachedFFmpegPath
	warmupMu.Unlock()
	if checked {
		if ffPath != "" {
			return "FFmpeg CLI", false, true, false
		}
		return "", false, false, false
	}
	return "", false, false, true
}
