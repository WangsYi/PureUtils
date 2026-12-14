//go:build windows

package ocr

import (
	"context"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"
)

// Service orchestrates local WinRT OCR (zero-bloat base) and the optional
// downloadable PP-OCRv5 Mobile enhanced engine.
type Service struct {
	winrt  Backend
	native Backend
	mgr    *EngineManager

	langMu        sync.Mutex
	langProbing   bool
	langChecked   bool
	cachedLangs   []LanguageInfo
	langWaiters   []func([]LanguageInfo)
	probeLangsFn  func() ([]LanguageInfo, error)
}

// NewService constructs a Service storing/loading the enhanced engine under ocrDir.
func NewService(ocrDir string) *Service {
	if strings.TrimSpace(ocrDir) != "" {
		SetNativePluginDir(ocrDir)
	}
	return &Service{
		winrt:        WinRTBackend{},
		native:       NativeBackend{},
		mgr:          NewEngineManager(ocrDir),
		probeLangsFn: ListWindowsLanguages,
	}
}

// NewServiceWithBackends builds a Service with custom backends (for tests).
func NewServiceWithBackends(ocrDir string, winrt, native Backend) *Service {
	return &Service{
		winrt:        winrt,
		native:       native,
		mgr:          NewEngineManager(ocrDir),
		probeLangsFn: ListWindowsLanguages,
	}
}

// Manager returns the enhanced engine download/install manager.
func (s *Service) Manager() *EngineManager {
	if s == nil {
		return nil
	}
	return s.mgr
}

// EnhancedAvailable reports whether the optional PP-OCRv5 enhanced engine is ready.
func (s *Service) EnhancedAvailable() bool {
	return s != nil && s.native != nil && s.native.Available()
}

// WindowsAvailable reports whether Windows native OCR is supported on this host.
func (s *Service) WindowsAvailable() bool {
	return s != nil && s.winrt != nil && s.winrt.Available()
}

// CachedWindowsLanguages returns cached language packs without triggering a COM probe.
func (s *Service) CachedWindowsLanguages() (langs []LanguageInfo, checked bool, probing bool) {
	if s == nil {
		return nil, false, false
	}
	s.langMu.Lock()
	defer s.langMu.Unlock()
	return append([]LanguageInfo(nil), s.cachedLangs...), s.langChecked, s.langProbing
}

// ProbeWindowsLanguagesAsync probes installed Windows OCR language packs in the background.
func (s *Service) ProbeWindowsLanguagesAsync(onDone func([]LanguageInfo)) {
	if s == nil {
		return
	}
	s.langMu.Lock()
	if s.langChecked {
		langs := append([]LanguageInfo(nil), s.cachedLangs...)
		s.langMu.Unlock()
		if onDone != nil {
			go onDone(langs)
		}
		return
	}
	if onDone != nil {
		s.langWaiters = append(s.langWaiters, onDone)
	}
	if s.langProbing {
		s.langMu.Unlock()
		return
	}
	s.langProbing = true
	probeFn := s.probeLangsFn
	s.langMu.Unlock()

	go func() {
		var langs []LanguageInfo
		if probeFn != nil {
			if got, err := probeFn(); err == nil {
				langs = got
			}
		}
		s.langMu.Lock()
		s.cachedLangs = append([]LanguageInfo(nil), langs...)
		s.langChecked = true
		s.langProbing = false
		waiters := s.langWaiters
		s.langWaiters = nil
		s.langMu.Unlock()

		for _, cb := range waiters {
			if cb != nil {
				cb(append([]LanguageInfo(nil), langs...))
			}
		}
	}()
}

// Recognize extracts text from img using the configured or requested OCR engine mode.
func (s *Service) Recognize(ctx context.Context, img image.Image, opts Options) (*Result, error) {
	if s == nil {
		return nil, fmt.Errorf("ocr: service not initialized")
	}
	rgba := ToRGBA(img)
	if rgba == nil {
		return nil, ErrEmptyImage
	}
	if ctx == nil {
		ctx = context.Background()
	}

	mode := strings.ToLower(strings.TrimSpace(opts.EngineMode))
	if mode == "" {
		mode = EngineAuto
	}

	var res *Result
	var err error
	start := time.Now()

	switch mode {
	case EngineWindows:
		if s.winrt == nil || !s.winrt.Available() {
			return nil, fmt.Errorf("ocr: Windows OCR unavailable")
		}
		res, err = s.winrt.Recognize(ctx, rgba, opts)
	case EngineEnhanced:
		if s.native == nil || !s.native.Available() {
			return nil, ErrEnhancedNotInstalled
		}
		res, err = s.native.Recognize(ctx, rgba, opts)
	default: // EngineAuto
		if s.native != nil && s.native.Available() {
			res, err = s.native.Recognize(ctx, rgba, opts)
			if err != nil && s.winrt != nil && s.winrt.Available() && ctx.Err() == nil {
				res, err = s.winrt.Recognize(ctx, rgba, opts)
			}
		} else if s.winrt != nil && s.winrt.Available() {
			res, err = s.winrt.Recognize(ctx, rgba, opts)
		} else {
			return nil, fmt.Errorf("ocr: no available OCR engine")
		}
	}
	if err != nil {
		return nil, err
	}
	if res == nil {
		res = &Result{}
	}
	res.Text = FormatLines(res.Lines, opts.MergeLines)
	if res.ElapsedMs <= 0 {
		res.ElapsedMs = time.Since(start).Milliseconds()
	}
	return res, nil
}

// Snapshot returns current enhanced and Windows OCR engine readiness.
func (s *Service) Snapshot() Status {
	if s == nil {
		return Status{}
	}
	var bundleDir string
	if s.mgr != nil && s.mgr.IsInstalled() {
		bundleDir = s.mgr.TargetDir()
	} else {
		targetDir := ""
		if s.mgr != nil {
			targetDir = s.mgr.TargetDir()
		}
		if dir, ok := FindNativeBundleDir(targetDir); ok {
			bundleDir = dir
		}
	}
	installed := bundleDir != "" || s.EnhancedAvailable()
	loaded, _ := NativeLoadedFast()
	var diskBytes int64
	var ver, model string
	if bundleDir != "" {
		diskBytes = bundleSizeBytes(bundleDir)
		if mf, ok := readManifestFromDir(bundleDir); ok {
			ver = mf.Version
			model = mf.ModelName
		}
		if model == "" {
			model = NativeModelName
		}
	} else if installed {
		model = NativeModelName
	}
	langs, _, _ := s.CachedWindowsLanguages()
	return Status{
		EnhancedInstalled: installed,
		EnhancedLoaded:    loaded,
		EnhancedDiskBytes: diskBytes,
		EnhancedVersion:   ver,
		EnhancedModel:     model,
		WindowsAvailable:  s.WindowsAvailable(),
		WindowsLanguages:  langs,
	}
}

// Close releases any loaded native OCR DLL handle.
func (s *Service) Close() {
	UnloadNative()
}
