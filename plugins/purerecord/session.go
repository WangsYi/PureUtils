//go:build windows

package purerecord

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/clipboard"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
	pureui "pureutils/pkg/purekit/ui"
	"pureutils/plugins/purerecord/engine"
)

const (
	recordBarReadyWidthDIP         = 668
	recordBarReadyHeightDIP        = 56
	recordBarReadyAlertHeightDIP   = 98
	recordBarPresetDrawerHeightDIP = 314
	recordBarWindowDrawerHeightDIP = 308
	recordBarLiveWidthDIP          = 460
	recordBarLiveHeightDIP         = 56
	recordBarConvertingWidthDIP    = 460
	recordBarConvertingHeightDIP   = 64
	recordBarDoneWidthDIP          = 668
	recordBarDoneHeightDIP         = 110
	recordBarErrorWidthDIP         = 540
	recordBarErrorHeightDIP        = 92
)

type recordState int

const (
	recordStateReady recordState = iota
	recordStateRecording
	recordStatePaused
	recordStateConverting
	recordStateDone
	recordStateError
)

type barDrawer int

const (
	drawerNone barDrawer = iota
	drawerPresets
	drawerWindows
)

type recordPresetPill struct{}
type recordWindowPill struct{}

var (
	recordStateTransition = ui.ElementTransition{
		Enter:    &ui.Motion{Y: 4, Scale: 0.99},
		Duration: 160 * time.Millisecond,
		Ease:     ui.EaseOut,
	}
	recordDrawerTransition = ui.ElementTransition{
		Enter:    &ui.Motion{Y: -8, Scale: 0.98},
		Exit:     &ui.Motion{Y: -6},
		Duration: 170 * time.Millisecond,
		Ease:     ui.EaseOut,
	}
)

type recordSession struct {
	plugin *Plugin
	win    *mygo.Window
	border *recordingBorder

	mu                   sync.Mutex
	mode                 uint32 // engine.SourceRegion | SourceMonitor | SourceWindow
	drawer               barDrawer
	gamePickerMode       bool
	rect                 core.RectI
	scale                float64
	targetHWND           platform.HWND
	targetPID            uint32
	targetTitle          string
	windows              []platform.CapturableWindow
	selectedWinIdx       int
	d3dExclusiveWarning  bool
	cfg                  config.PureRecordConfig
	presetID             string
	systemAudio          bool
	micAudio             bool
	gameProcessAudioOnly bool
	includeCursor        bool

	state             recordState
	backend           engine.Backend
	liveSess          engine.LiveSession
	rawPath           string
	stats             engine.LiveStats
	exportRes         *engine.ExportResult
	statusNote        string
	errorText         string
	engineProbing     bool
	engineLikely      bool
	pendingStart      bool
	engineDownloading bool
	closed            bool

	pollCancel         chan struct{}
	recStartedAt       time.Time
	recPausedAt        time.Time
	recPausedDur       time.Duration
	dockAutoAnchor     bool
	lastAutoDockBounds core.RectI
	rectSyncPending    atomic.Bool
}

// StartRegionRecord opens the real-time picker overlay in custom-region selection mode.
func (a *Plugin) StartRegionRecord() {
	if a.session != nil {
		if a.session.win != nil {
			a.session.win.Show()
			a.session.win.Focus()
		}
		return
	}
	a.openPicker(pickerModeRegion)
}

// StartWindowRecord opens the real-time picker overlay in window-highlight lock mode.
func (a *Plugin) StartWindowRecord() {
	if a.session != nil {
		if a.session.win != nil {
			a.session.win.Show()
			a.session.win.Focus()
		}
		return
	}
	a.openPicker(pickerModeWindow)
}

// StartRegionRecordForRect opens the floating recording dock bar + border frame targeting rect.
func (a *Plugin) StartRegionRecordForRect(rect core.RectI) {
	if a.session != nil {
		if a.session.win != nil {
			a.session.win.Show()
			a.session.win.Focus()
		}
		return
	}
	rect.W = max(64, engine.EvenFloor(rect.W))
	rect.H = max(64, engine.EvenFloor(rect.H))
	a.openRecordSession(engine.SourceRegion, rect, nil, 0, false, false)
}

// StartWindowRecordForWindow opens the floating dock bar + tracking border directly targeting cw.
func (a *Plugin) StartWindowRecordForWindow(cw platform.CapturableWindow) {
	if a.session != nil {
		if a.session.win != nil {
			a.session.win.Show()
			a.session.win.Focus()
		}
		return
	}
	rect := cw.Bounds
	rect.W = max(64, engine.EvenFloor(rect.W))
	rect.H = max(64, engine.EvenFloor(rect.H))
	cw.Bounds = rect
	a.openRecordSession(engine.SourceWindow, rect, []platform.CapturableWindow{cw}, 0, cw.D3DFullscreen, false)
}

// StartFullscreenRecord opens the floating recording dock bar targeting the active monitor under cursor.
func (a *Plugin) StartFullscreenRecord() {
	if a.session != nil {
		if a.session.win != nil {
			a.session.win.Show()
			a.session.win.Focus()
		}
		return
	}
	mon, err := platform.MonitorAtCursor()
	if err != nil {
		mon = platform.Monitor{Bounds: core.RectI{X: 0, Y: 0, W: 1920, H: 1080}, Scale: 1}
	}
	rect := mon.Bounds
	rect.W = max(64, engine.EvenFloor(rect.W))
	rect.H = max(64, engine.EvenFloor(rect.H))
	a.openRecordSession(engine.SourceMonitor, rect, nil, 0, false, false)
}

// StartGameRecord enumerates visible game/application windows and opens the recording dock bar
// with window drawer expanded and process-audio isolation enabled.
func (a *Plugin) StartGameRecord() {
	if a.session != nil {
		if a.session.win != nil {
			a.session.win.Show()
			a.session.win.Focus()
		}
		return
	}
	fg, hasFG := platform.ProbeForegroundWindow()
	filtered := a.listCapturableTargetWindows()

	selectedIdx := 0
	if hasFG && fg.PID != uint32(os.Getpid()) {
		found := false
		for i, w := range filtered {
			if w.HWND == fg.HWND {
				selectedIdx = i
				found = true
				break
			}
		}
		if !found {
			filtered = append([]platform.CapturableWindow{fg}, filtered...)
			selectedIdx = 0
		}
	}

	var rect core.RectI
	var d3dWarn bool
	if len(filtered) > 0 {
		w := filtered[selectedIdx]
		rect = w.Bounds
		d3dWarn = w.D3DFullscreen
	} else {
		mon, err := platform.MonitorAtCursor()
		if err == nil {
			rect = mon.Bounds
		} else {
			rect = core.RectI{X: 0, Y: 0, W: 1280, H: 720}
		}
	}
	rect.W = max(64, engine.EvenFloor(rect.W))
	rect.H = max(64, engine.EvenFloor(rect.H))
	a.openRecordSession(engine.SourceWindow, rect, filtered, selectedIdx, d3dWarn, true)
}

func (a *Plugin) openRecordSession(
	mode uint32,
	rect core.RectI,
	wins []platform.CapturableWindow,
	selectedIdx int,
	d3dWarn bool,
	openWindowDrawer bool,
) {
	cfg := a.Config()
	presetID := cfg.DefaultPreset
	if presetID == "" {
		presetID = config.RecordPresetWeChatVideo24M
	}

	var targetHWND platform.HWND
	var targetPID uint32
	var targetTitle string
	if mode == engine.SourceWindow && selectedIdx >= 0 && selectedIdx < len(wins) {
		w := wins[selectedIdx]
		targetHWND = w.HWND
		targetPID = w.PID
		targetTitle = w.Title
	}

	initDrawer := drawerNone
	if openWindowDrawer {
		initDrawer = drawerWindows
	}

	openStart := time.Now()
	border := newRecordingBorder(a.headless())
	backend, resolved, likely := engine.PeekBackendFast(cfg.ExternalFFmpegPath)
	engineProbing := !a.headless() && !resolved
	s := &recordSession{
		plugin:               a,
		border:               border,
		mode:                 mode,
		drawer:               initDrawer,
		gamePickerMode:       openWindowDrawer,
		rect:                 rect,
		scale:                1,
		targetHWND:           targetHWND,
		targetPID:            targetPID,
		targetTitle:          targetTitle,
		windows:              wins,
		selectedWinIdx:       selectedIdx,
		d3dExclusiveWarning:  d3dWarn,
		cfg:                  cfg,
		presetID:             presetID,
		systemAudio:          cfg.RecordSystemAudio,
		micAudio:             cfg.RecordMicAudio,
		gameProcessAudioOnly: cfg.GameProcessAudioOnly,
		includeCursor:        cfg.IncludeCursor,
		state:                recordStateReady,
		backend:              backend,
		engineProbing:        engineProbing,
		engineLikely:         likely,
	}
	border.SetOnRectChange(s.onBorderRectChanged)

	if mode == engine.SourceRegion {
		border.UpdateInteractive(rect, borderReady, true)
	} else if cfg.ShowRecordingBorder && mode != engine.SourceMonitor {
		border.Update(rect, borderReady)
	}

	if a.headless() {
		a.session = s
		a.sessionActive.Store(true)
		return
	}

	_ = platform.EnsurePerMonitorV2()
	mon, err := platform.MonitorForRect(rect)
	if err == nil && mon.Scale > 0 {
		s.scale = mon.Scale
	}
	hasEngine := backend != nil || (engineProbing && likely)
	hudW, hudH := computeDesiredBarDIPSize(recordStateReady, initDrawer, hasEngine, false, len(wins), d3dWarn)
	hudPhysBounds := computeRecordBarPhysicalBounds(mode, rect, mon, s.scale, hudW, hudH)
	s.dockAutoAnchor = true
	s.lastAutoDockBounds = hudPhysBounds
	initX := int(math.Round(float64(hudPhysBounds.X) / s.scale))
	initY := int(math.Round(float64(hudPhysBounds.Y) / s.scale))

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             i18n.S("PureRecord 录屏（测试）", "PureRecord Recorder (Beta)"),
		Width:             hudW,
		Height:            hudH,
		X:                 initX,
		Y:                 initY,
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		Panel:             true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		Vibrancy:          mygo.VibrancyMica,
		CornerRadius:      8,
		BackgroundColor:   "#00000000",
		Content:           ui.View(s.view),
	})
	s.win = win
	win.OnClose(func(_ *mygo.CloseEvent) {
		s.signalStopPoll()
		if s.border != nil {
			s.border.Close()
		}
		s.cleanupLiveSession()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		if a.session == s {
			a.session = nil
			a.sessionActive.Store(false)
			if a.host != nil {
				a.host.SetGlobalHookSuppressed("purerecord:session", false)
			}
		}
		a.notifyWindowClosed()
	})

	a.session = s
	a.sessionActive.Store(true)
	if a.host != nil {
		a.host.SetGlobalHookSuppressed("purerecord:session", true)
	}
	platform.SetWindowBoundsPhysical(platform.HWND(win.NativeHandle()), hudPhysBounds, true)
	if mode != engine.SourceWindow {
		_ = platform.SetWindowExcludeFromCapture(platform.HWND(win.NativeHandle()), true)
	}
	win.Show()
	win.Focus()
	win.SetAlwaysOnTop(true)
	s.logInfof("purerecord dock ready in %v (mode=%d, rect=%dx%d, engineReady=%v)",
		time.Since(openStart).Round(time.Millisecond), mode, rect.W, rect.H, resolved)

	if engineProbing {
		extFF := cfg.ExternalFFmpegPath
		engine.WarmupBackendAsync(extFF, func(b engine.Backend) {
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return
			}
			s.backend = b
			s.engineProbing = false
			s.engineLikely = b != nil
			autoStart := s.pendingStart && b != nil && s.state == recordStateReady
			s.pendingStart = false
			s.mu.Unlock()

			mygo.RunOnMain(func() {
				s.mu.Lock()
				closed := s.closed
				s.mu.Unlock()
				if closed {
					return
				}
				if autoStart {
					s.startRecording()
					return
				}
				s.syncWindowSize()
			})
		})
	}
}

func computeDesiredBarDIPSize(st recordState, drawer barDrawer, hasEngine, hasNote bool, winCount int, d3dWarn bool) (int, int) {
	switch st {
	case recordStateRecording, recordStatePaused:
		return recordBarLiveWidthDIP, recordBarLiveHeightDIP
	case recordStateConverting:
		return recordBarConvertingWidthDIP, recordBarConvertingHeightDIP
	case recordStateDone:
		return recordBarDoneWidthDIP, recordBarDoneHeightDIP
	case recordStateError:
		return recordBarErrorWidthDIP, recordBarErrorHeightDIP
	default:
		switch drawer {
		case drawerPresets:
			return recordBarReadyWidthDIP, recordBarPresetDrawerHeightDIP
		case drawerWindows:
			rows := min(4, winCount)
			h := 56 + 1 + 20 + 32 // dock row + divider + padding + header
			if rows == 0 {
				h += 44
			} else {
				h += rows*36 + (rows-1)*6
			}
			if d3dWarn {
				h += 32
			}
			return recordBarReadyWidthDIP, min(recordBarWindowDrawerHeightDIP, h+4)
		default:
			if !hasEngine || hasNote {
				return recordBarReadyWidthDIP, recordBarReadyAlertHeightDIP
			}
			return recordBarReadyWidthDIP, recordBarReadyHeightDIP
		}
	}
}

func computeRecordBarPhysicalBounds(mode uint32, rect core.RectI, mon platform.Monitor, scale float64, dipW, dipH int) core.RectI {
	if scale <= 0 {
		scale = 1
	}
	hudW := max(300, int(math.Round(float64(dipW)*scale)))
	hudH := max(48, int(math.Round(float64(dipH)*scale)))
	work := mon.Work
	if work.Empty() {
		work = mon.Bounds
	}
	if work.Empty() {
		return core.RectI{X: 40, Y: 40, W: hudW, H: hudH}
	}
	const margin = 16
	maxX := max(work.X+margin, work.X+work.W-hudW-margin)
	maxY := max(work.Y+margin, work.Y+work.H-hudH-margin)

	// Fullscreen mode anchors at top-center (Snipping Tool / Studio Dock style).
	if mode == engine.SourceMonitor || rect.W <= 0 || rect.H <= 0 {
		x := clampInt(work.X+(work.W-hudW)/2, work.X+margin, maxX)
		y := clampInt(work.Y+margin, work.Y+margin, maxY)
		return core.RectI{X: x, Y: y, W: hudW, H: hudH}
	}

	// Region & Window modes center horizontally against target rect, preferring below then above.
	centerX := rect.X + (rect.W-hudW)/2
	x := clampInt(centerX, work.X+margin, maxX)
	y := work.Y + work.H - hudH - margin
	aboveMargin := margin
	if mode == engine.SourceRegion {
		aboveMargin = max(margin, int(math.Round(38*scale)))
	}
	if rect.Y+rect.H+margin+hudH <= work.Y+work.H {
		y = rect.Y + rect.H + margin
	} else if rect.Y-aboveMargin-hudH >= work.Y {
		y = rect.Y - aboveMargin - hudH
	} else {
		y = clampInt(work.Y+margin, work.Y+margin, maxY)
	}
	return core.RectI{X: x, Y: y, W: hudW, H: hudH}
}

func (s *recordSession) syncWindowSize() {
	if s.plugin == nil || s.plugin.headless() || s.win == nil {
		return
	}
	mygo.RunOnMain(func() {
		s.mu.Lock()
		closed := s.closed
		w := s.win
		st := s.state
		drawer := s.drawer
		backend := s.backend
		probing := s.engineProbing
		likely := s.engineLikely
		note := s.statusNote
		scale := s.scale
		winCount := len(s.windows)
		d3dWarn := s.d3dExclusiveWarning
		autoAnchor := s.dockAutoAnchor
		lastAuto := s.lastAutoDockBounds
		s.mu.Unlock()
		if closed || w == nil {
			return
		}
		hasEngine := backend != nil || (probing && likely)
		dipW, dipH := computeDesiredBarDIPSize(st, drawer, hasEngine, note != "", winCount, d3dWarn)
		hwnd := platform.HWND(w.NativeHandle())
		cur, ok := platform.WindowBounds(hwnd)
		if !ok || cur.W <= 0 {
			w.Invalidate()
			return
		}
		mon, err := platform.MonitorForRect(cur)
		if err == nil && mon.Scale > 0 {
			scale = mon.Scale
			s.mu.Lock()
			s.scale = scale
			s.mu.Unlock()
		}
		if scale <= 0 {
			scale = 1
		}
		newW := max(300, int(math.Round(float64(dipW)*scale)))
		newH := max(48, int(math.Round(float64(dipH)*scale)))
		work := mon.Work
		if work.Empty() {
			work = mon.Bounds
		}
		newX := cur.X + (cur.W-newW)/2
		newY := cur.Y
		if !work.Empty() {
			const margin = 12
			maxX := max(work.X+margin, work.X+work.W-newW-margin)
			maxY := max(work.Y+margin, work.Y+work.H-newH-margin)
			newX = clampInt(newX, work.X+margin, maxX)
			newY = clampInt(newY, work.Y+margin, maxY)
		}
		next := core.RectI{X: newX, Y: newY, W: newW, H: newH}
		if next != cur {
			platform.SetWindowBoundsPhysical(hwnd, next, true)
			if autoAnchor {
				s.mu.Lock()
				if absInt(cur.X-lastAuto.X) <= 8 && absInt(cur.Y-lastAuto.Y) <= 8 {
					s.lastAutoDockBounds = next
				} else {
					s.dockAutoAnchor = false
				}
				s.mu.Unlock()
			}
		}
		w.Invalidate()
	})
}

func (s *recordSession) onBorderRectChanged(next core.RectI, dragging bool) {
	s.mu.Lock()
	if s.closed || s.state != recordStateReady || s.mode != engine.SourceRegion {
		s.mu.Unlock()
		return
	}
	s.rect = next
	s.mu.Unlock()

	if s.plugin == nil || s.plugin.headless() {
		return
	}
	if !dragging || s.rectSyncPending.CompareAndSwap(false, true) {
		mygo.RunOnMain(func() {
			s.rectSyncPending.Store(false)
			s.syncDockPositionAndInvalidate()
		})
	}
}

func (s *recordSession) syncDockPositionAndInvalidate() {
	s.mu.Lock()
	closed := s.closed
	st := s.state
	mode := s.mode
	w := s.win
	rect := s.rect
	drawer := s.drawer
	backend := s.backend
	probing := s.engineProbing
	likely := s.engineLikely
	note := s.statusNote
	scale := s.scale
	winCount := len(s.windows)
	d3dWarn := s.d3dExclusiveWarning
	autoAnchor := s.dockAutoAnchor
	lastAuto := s.lastAutoDockBounds
	s.mu.Unlock()

	if closed || w == nil || st != recordStateReady {
		return
	}
	if autoAnchor && mode == engine.SourceRegion {
		hwnd := platform.HWND(w.NativeHandle())
		if cur, ok := platform.WindowBounds(hwnd); ok {
			if absInt(cur.X-lastAuto.X) > 8 || absInt(cur.Y-lastAuto.Y) > 8 {
				s.mu.Lock()
				s.dockAutoAnchor = false
				s.mu.Unlock()
			} else {
				mon, err := platform.MonitorForRect(rect)
				if err == nil && mon.Scale > 0 {
					scale = mon.Scale
				}
				if scale <= 0 {
					scale = 1
				}
				hasEngine := backend != nil || (probing && likely)
				dipW, dipH := computeDesiredBarDIPSize(st, drawer, hasEngine, note != "", winCount, d3dWarn)
				nextDock := computeRecordBarPhysicalBounds(mode, rect, mon, scale, dipW, dipH)
				if nextDock != cur {
					platform.SetWindowBoundsPhysical(hwnd, nextDock, true)
				}
				s.mu.Lock()
				s.scale = scale
				s.lastAutoDockBounds = nextDock
				s.mu.Unlock()
			}
		}
	}
	w.Invalidate()
}

func (s *recordSession) nudgeRegion(dx, dy int) {
	s.mu.Lock()
	if s.closed || s.state != recordStateReady || s.mode != engine.SourceRegion {
		s.mu.Unlock()
		return
	}
	orig := s.rect
	b := s.border
	s.mu.Unlock()

	bounds := platform.VirtualBounds()
	next := applyBorderDrag(orig, borderHandleMove, dx, dy, bounds)
	if next == orig {
		return
	}
	s.mu.Lock()
	if s.closed || s.state != recordStateReady || s.mode != engine.SourceRegion {
		s.mu.Unlock()
		return
	}
	s.rect = next
	s.mu.Unlock()

	if b != nil {
		b.UpdateInteractive(next, borderReady, true)
	}
	if s.plugin != nil && !s.plugin.headless() {
		s.syncDockPositionAndInvalidate()
	}
}

func (s *recordSession) resetPollCancelLocked() chan struct{} {
	if s.pollCancel != nil {
		close(s.pollCancel)
	}
	ch := make(chan struct{})
	s.pollCancel = ch
	return ch
}

func (s *recordSession) signalStopPoll() {
	s.mu.Lock()
	ch := s.pollCancel
	s.pollCancel = nil
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (s *recordSession) wallElapsedMsLocked(now time.Time) int64 {
	if s.recStartedAt.IsZero() {
		return 0
	}
	ref := now
	if s.state == recordStatePaused && !s.recPausedAt.IsZero() {
		ref = s.recPausedAt
	}
	d := ref.Sub(s.recStartedAt) - s.recPausedDur
	if d < 0 {
		return 0
	}
	return d.Milliseconds()
}

func (s *recordSession) cleanupLiveSession() {
	s.mu.Lock()
	ls := s.liveSess
	raw := s.rawPath
	st := s.state
	s.liveSess = nil
	s.mu.Unlock()
	if ls != nil {
		ls.Close()
	}
	if (st == recordStateRecording || st == recordStatePaused) && raw != "" {
		_ = os.Remove(raw)
	}
}

func (s *recordSession) scheduleInvalidate() {
	if s.plugin == nil || s.plugin.headless() {
		return
	}
	s.mu.Lock()
	closed := s.closed
	w := s.win
	s.mu.Unlock()
	if !closed && w != nil {
		w.Invalidate()
	}
}

func (s *recordSession) refreshWindowList() {
	if s.plugin == nil {
		return
	}
	fg, hasFG := platform.ProbeForegroundWindow()
	filtered := s.plugin.listCapturableTargetWindows()
	s.mu.Lock()
	s.windows = filtered
	if len(filtered) > 0 {
		idx := 0
		if hasFG {
			for i, w := range filtered {
				if w.HWND == fg.HWND {
					idx = i
					break
				}
			}
		}
		s.selectedWinIdx = idx
		s.selectWindowLocked(idx)
	}
	rect := s.rect
	showBorder := s.cfg.ShowRecordingBorder && s.mode != engine.SourceMonitor
	s.mu.Unlock()
	if s.border != nil && showBorder {
		s.border.Update(rect, borderReady)
	}
	s.scheduleInvalidate()
}

func (s *recordSession) selectWindowLocked(idx int) {
	if idx < 0 || idx >= len(s.windows) {
		return
	}
	w := s.windows[idx]
	s.selectedWinIdx = idx
	s.targetHWND = w.HWND
	s.targetPID = w.PID
	s.targetTitle = w.Title
	s.rect = w.Bounds
	s.rect.W = max(64, engine.EvenFloor(s.rect.W))
	s.rect.H = max(64, engine.EvenFloor(s.rect.H))
	s.d3dExclusiveWarning = w.D3DFullscreen
}

func (s *recordSession) downloadNativeEngine() {
	if s.plugin == nil || s.plugin.host == nil {
		return
	}
	s.mu.Lock()
	if s.engineDownloading {
		s.mu.Unlock()
		return
	}
	s.engineDownloading = true
	s.statusNote = i18n.S("正在下载录屏引擎 (purerecord_engine.dll)…", "Downloading recorder engine (purerecord_engine.dll)…")
	s.mu.Unlock()
	s.syncWindowSize()

	host := s.plugin.host
	pluginDir := host.Paths().PluginDir(PluginID)
	upd := host.HostConfig().Update

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		mgr := engine.NewEngineManager(pluginDir)
		err := mgr.Download(ctx, upd.DownloadSource, "")
		s.mu.Lock()
		s.engineDownloading = false
		if err != nil {
			s.statusNote = i18n.S("下载失败: ", "Download failed: ") + err.Error()
		} else {
			engine.SetEnginePluginDir(pluginDir)
			s.backend = engine.ResolveBackend(s.cfg.ExternalFFmpegPath)
			if s.backend != nil {
				s.statusNote = i18n.S("录屏引擎已就绪，可以开始录制", "Recorder engine ready")
			} else {
				s.statusNote = i18n.S("引擎已下载但初始化失败，请检查日志", "Engine downloaded but failed to initialize")
			}
		}
		s.mu.Unlock()
		s.syncWindowSize()
	}()
}

func (s *recordSession) startRecording() {
	s.mu.Lock()
	if s.state != recordStateReady && s.state != recordStateDone && s.state != recordStateError {
		s.mu.Unlock()
		return
	}
	backend := s.backend
	if backend == nil {
		if s.engineProbing {
			s.pendingStart = true
			s.mu.Unlock()
			s.scheduleInvalidate()
			return
		}
		backend = engine.ResolveBackend(s.cfg.ExternalFFmpegPath)
		s.backend = backend
	}
	if backend == nil {
		s.state = recordStateError
		s.drawer = drawerNone
		s.errorText = i18n.S("未检测到可用录屏引擎，请下载原生引擎或安装 FFmpeg。", "No recording engine found. Download the native engine or install FFmpeg.")
		s.mu.Unlock()
		s.syncWindowSize()
		return
	}
	preset := engine.PresetByID(s.presetID)
	rawPath, err := engine.BuildOutputPath(s.cfg.SaveFolder, s.cfg.FileNamePattern+"_raw", "mp4")
	if err != nil {
		s.state = recordStateError
		s.drawer = drawerNone
		s.errorText = err.Error()
		s.mu.Unlock()
		s.syncWindowSize()
		return
	}
	fps := preset.TargetFPS
	if fps <= 0 {
		fps = 30
	}
	req := engine.CaptureRequest{
		Mode:                 s.mode,
		Rect:                 s.rect,
		TargetHWND:           uintptr(s.targetHWND),
		TargetPID:            s.targetPID,
		OutputPath:           rawPath,
		FPS:                  fps,
		RecordSystemAudio:    s.systemAudio && preset.Format != "gif",
		RecordMicAudio:       s.micAudio && preset.Format != "gif",
		GameProcessAudioOnly: s.gameProcessAudioOnly,
		IncludeCursor:        s.includeCursor,
		PreferHardwareEnc:    s.cfg.PreferHardwareEnc && preset.Format != "gif",
		LosslessRaw:          preset.Format == "gif",
		AudioKbps:            preset.AudioKbps,
	}
	ls, err := backend.Start(req)
	if err != nil {
		s.state = recordStateError
		s.drawer = drawerNone
		s.errorText = err.Error()
		s.mu.Unlock()
		s.syncWindowSize()
		return
	}
	if err := ls.Start(); err != nil {
		ls.Close()
		_ = os.Remove(rawPath)
		s.state = recordStateError
		s.drawer = drawerNone
		s.errorText = err.Error()
		s.mu.Unlock()
		s.syncWindowSize()
		return
	}

	s.liveSess = ls
	s.rawPath = rawPath
	s.exportRes = nil
	s.errorText = ""
	s.statusNote = ""
	s.drawer = drawerNone
	s.stats = engine.LiveStats{Active: true}
	s.state = recordStateRecording
	s.recStartedAt = time.Now()
	s.recPausedAt = time.Time{}
	s.recPausedDur = 0
	pollCh := s.resetPollCancelLocked()
	rect := s.rect
	showBorder := s.cfg.ShowRecordingBorder && s.mode != engine.SourceMonitor
	s.mu.Unlock()

	if s.border != nil {
		if showBorder {
			s.border.Update(rect, borderRecording)
		} else {
			s.border.Hide()
		}
	}
	s.syncWindowSize()
	go s.pollLoop(pollCh)
}

type liveBarPaintKey struct {
	sec           int64
	captureMethod string
	paused        bool
	initialized   bool
}

func liveBarNeedsRepaint(prev liveBarPaintKey, stats engine.LiveStats, paused bool) (liveBarPaintKey, bool) {
	next := liveBarPaintKey{
		sec:           stats.ElapsedMs / 1000,
		captureMethod: stats.CaptureMethod,
		paused:        paused,
		initialized:   true,
	}
	if !prev.initialized || next != prev {
		return next, true
	}
	return prev, false
}

func (s *recordSession) logInfof(format string, args ...any) {
	p := s.plugin
	if p == nil {
		return
	}
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return
	}
	if l := h.Log(); l != nil {
		l.Infof(format, args...)
	}
}

func (s *recordSession) pollLoop(stopCh chan struct{}) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var lastPaint liveBarPaintKey
	startedLogged := false
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			s.mu.Lock()
			ls := s.liveSess
			st := s.state
			mode := s.mode
			hwnd := s.targetHWND
			curRect := s.rect
			presetID := s.presetID
			showBorder := s.cfg.ShowRecordingBorder
			s.mu.Unlock()
			if ls == nil || (st != recordStateRecording && st != recordStatePaused) {
				return
			}
			// Track moved/resized window border in real time.
			if showBorder && mode == engine.SourceWindow && hwnd != 0 {
				if wb, ok := platform.WindowBounds(hwnd); ok && wb.W >= 64 && wb.H >= 64 {
					wb.W = engine.EvenFloor(wb.W)
					wb.H = engine.EvenFloor(wb.H)
					if wb != curRect {
						s.mu.Lock()
						s.rect = wb
						s.mu.Unlock()
						if s.border != nil {
							bst := borderRecording
							if st == recordStatePaused {
								bst = borderPaused
							}
							s.border.Update(wb, bst)
						}
					}
				}
			}
			cur, err := ls.Stats()
			if err == nil && !startedLogged && cur.CaptureMethod != "" {
				startedLogged = true
				preset := engine.PresetByID(presetID)
				fps := preset.TargetFPS
				if fps <= 0 {
					fps = 30
				}
				s.logInfof("purerecord started: mode=%d method=%s hw=%v rect=%dx%d fps=%d", mode, cur.CaptureMethod, cur.UsingHardware, curRect.W, curRect.H, fps)
			}
			now := time.Now()
			s.mu.Lock()
			if s.liveSess != ls || (s.state != recordStateRecording && s.state != recordStatePaused) {
				s.mu.Unlock()
				return
			}
			wallMs := s.wallElapsedMsLocked(now)
			if err == nil {
				if wallMs > cur.ElapsedMs {
					cur.ElapsedMs = wallMs
				}
				if s.stats.ElapsedMs > cur.ElapsedMs {
					cur.ElapsedMs = s.stats.ElapsedMs
				}
				s.stats = cur
			} else if wallMs > s.stats.ElapsedMs {
				s.stats.ElapsedMs = wallMs
			}
			mergedStats := s.stats
			curPaused := s.state == recordStatePaused
			s.mu.Unlock()
			var needPaint bool
			lastPaint, needPaint = liveBarNeedsRepaint(lastPaint, mergedStats, curPaused)
			if needPaint {
				s.scheduleInvalidate()
			}
		}
	}
}

func (s *recordSession) togglePause() {
	s.mu.Lock()
	ls := s.liveSess
	st := s.state
	s.mu.Unlock()
	if ls == nil {
		return
	}
	wantPause := st == recordStateRecording
	if err := ls.SetPaused(wantPause); err != nil {
		s.mu.Lock()
		s.statusNote = err.Error()
		s.mu.Unlock()
		s.scheduleInvalidate()
		return
	}
	now := time.Now()
	s.mu.Lock()
	if wantPause {
		s.state = recordStatePaused
		s.recPausedAt = now
	} else {
		if !s.recPausedAt.IsZero() {
			s.recPausedDur += now.Sub(s.recPausedAt)
			s.recPausedAt = time.Time{}
		}
		s.state = recordStateRecording
	}
	rect := s.rect
	showBorder := s.cfg.ShowRecordingBorder && s.mode != engine.SourceMonitor
	s.mu.Unlock()
	if s.border != nil && showBorder {
		if wantPause {
			s.border.Update(rect, borderPaused)
		} else {
			s.border.Update(rect, borderRecording)
		}
	}
	s.scheduleInvalidate()
}

func (s *recordSession) stopAndExport() {
	s.signalStopPoll()
	if s.border != nil {
		s.border.Hide()
	}
	s.mu.Lock()
	ls := s.liveSess
	raw := s.rawPath
	if ls == nil {
		s.mu.Unlock()
		return
	}
	s.liveSess = nil
	s.state = recordStateConverting
	s.drawer = drawerNone
	s.statusNote = i18n.S("正在封装录制数据…", "Finalizing raw recording…")
	s.mu.Unlock()
	s.syncWindowSize()

	runExport := func() {
		if err := ls.Stop(); err != nil {
			ls.Close()
			s.mu.Lock()
			s.state = recordStateError
			s.errorText = err.Error()
			s.mu.Unlock()
			s.syncWindowSize()
			return
		}
		if st, stErr := ls.Stats(); stErr == nil {
			s.logInfof("purerecord stopped: method=%s frames=%d dropped=%d elapsed=%dms", st.CaptureMethod, st.FramesEncoded, st.DroppedFrames, st.ElapsedMs)
		}
		ls.Close()
		_, _ = s.completeRawFile(context.Background(), raw, true)
	}
	if s.plugin != nil && s.plugin.headless() {
		runExport()
		return
	}
	go runExport()
}

func (s *recordSession) completeRawFile(ctx context.Context, rawPath string, removeRawAfter bool) (*engine.ExportResult, error) {
	s.mu.Lock()
	backend := s.backend
	preset := engine.PresetByID(s.presetID)
	cfg := s.cfg
	s.state = recordStateConverting
	s.drawer = drawerNone
	s.statusNote = i18n.F("正在导出「%s」…", "Exporting %s…", preset.ShortTitle())
	s.mu.Unlock()
	s.syncWindowSize()

	if backend == nil {
		backend = engine.ResolveBackend(cfg.ExternalFFmpegPath)
	}
	destPath, err := engine.BuildOutputPath(cfg.SaveFolder, cfg.FileNamePattern, preset.Format)
	if err != nil {
		s.mu.Lock()
		s.state = recordStateError
		s.errorText = err.Error()
		s.mu.Unlock()
		s.syncWindowSize()
		return nil, err
	}

	res, err := engine.FinishAndConvert(ctx, backend, rawPath, destPath, preset, cfg.PreferHardwareEnc, func(stage string) {
		s.mu.Lock()
		s.statusNote = stage
		s.mu.Unlock()
		s.scheduleInvalidate()
	})
	if err != nil {
		s.mu.Lock()
		s.state = recordStateError
		s.errorText = err.Error()
		s.mu.Unlock()
		s.syncWindowSize()
		return nil, err
	}

	if removeRawAfter && !strings.EqualFold(filepath.Clean(rawPath), filepath.Clean(destPath)) {
		_ = os.Remove(rawPath)
	}

	if cfg.AutoCopyFile {
		if cerr := s.copyOutputToClipboard(destPath); cerr == nil {
			res.CopiedToClipboard = true
		}
	}

	s.mu.Lock()
	s.exportRes = res
	s.rawPath = destPath
	s.state = recordStateDone
	s.statusNote = res.OversizedWarning
	s.mu.Unlock()
	s.syncWindowSize()

	if s.plugin != nil && !s.plugin.headless() {
		body := fmt.Sprintf("%.1f MB · %s", float64(res.SizeBytes)/(1024*1024), filepath.Base(res.OutputPath))
		if res.CopiedToClipboard {
			body += i18n.S(" · 已复制文件到剪贴板，去微信直接 Ctrl+V 发送", " · Copied to clipboard — Ctrl+V in WeChat")
		}
		s.plugin.notifyRich(purekit.Notification{
			Title:    i18n.S("录屏已就绪", "Recording Ready"),
			Body:     body,
			Kind:     purekit.NotifySuccess,
			Icon:     pureui.IconVideoRec,
			FilePath: res.OutputPath,
		})
	}
	return res, nil
}

func (s *recordSession) convertCurrentToPreset(presetID string) {
	s.mu.Lock()
	if s.exportRes == nil || s.exportRes.OutputPath == "" {
		s.mu.Unlock()
		return
	}
	src := s.exportRes.OutputPath
	s.presetID = presetID
	s.mu.Unlock()
	go func() {
		_, _ = s.completeRawFile(context.Background(), src, false)
	}()
}

func (s *recordSession) copyOutputToClipboard(path string) error {
	if s.plugin == nil || s.plugin.host == nil || s.plugin.host.Clipboard() == nil {
		return fmt.Errorf("clipboard service unavailable")
	}
	return s.plugin.host.Clipboard().Write(
		&core.ClipboardContent{Files: []string{path}},
		clipboard.WriteOptions{Source: PluginID},
	)
}

func (s *recordSession) cancel() {
	s.signalStopPoll()
	if s.border != nil {
		s.border.Close()
	}
	s.cleanupLiveSession()
	s.closeWindow()
}

func (s *recordSession) closeWindow() {
	s.signalStopPoll()
	if s.border != nil {
		s.border.Close()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	w := s.win
	s.mu.Unlock()
	if w == nil && s.plugin != nil && s.plugin.session == s {
		s.plugin.session = nil
		s.plugin.sessionActive.Store(false)
	}
	if w != nil {
		w.Close()
	}
}

func (s *recordSession) toggleDrawer(target barDrawer) {
	s.mu.Lock()
	if s.drawer == target {
		s.drawer = drawerNone
	} else {
		s.drawer = target
	}
	s.mu.Unlock()
	s.syncWindowSize()
}

func (s *recordSession) reselectRegion() {
	plug := s.plugin
	s.cancel()
	if plug != nil {
		plug.StartRegionRecord()
	}
}

func (s *recordSession) view(c *ui.Context) {
	s.mu.Lock()
	st := s.state
	drawer := s.drawer
	mode := s.mode
	gamePicker := s.gamePickerMode
	rect := s.rect
	winTitle := s.targetTitle
	presetID := s.presetID
	sysAudio := s.systemAudio
	micAudio := s.micAudio
	gameOnly := s.gameProcessAudioOnly
	incCursor := s.includeCursor
	wins := append([]platform.CapturableWindow(nil), s.windows...)
	selIdx := s.selectedWinIdx
	d3dWarn := s.d3dExclusiveWarning
	stats := s.stats
	if st == recordStateRecording || st == recordStatePaused {
		if wallMs := s.wallElapsedMsLocked(time.Now()); wallMs > stats.ElapsedMs {
			stats.ElapsedMs = wallMs
		}
	}
	res := s.exportRes
	note := s.statusNote
	errText := s.errorText
	probing := s.engineProbing
	likely := s.engineLikely
	pendingStart := s.pendingStart
	downloading := s.engineDownloading
	backend := s.backend
	closed := s.closed
	s.mu.Unlock()

	if closed {
		return
	}

	pal := pureui.ApplyTheme(c)
	preset := engine.PresetByID(presetID)
	hasEngine := backend != nil || (probing && likely)

	if c.Shortcut(0, ui.KeyEscape) {
		if st == recordStateReady && drawer != drawerNone {
			s.mu.Lock()
			s.drawer = drawerNone
			s.mu.Unlock()
			s.syncWindowSize()
			return
		}
		if st == recordStateReady || st == recordStateDone || st == recordStateError {
			s.cancel()
			return
		}
	}
	if st == recordStateReady && drawer == drawerNone && hasEngine && c.Shortcut(0, ui.KeyEnter) {
		s.startRecording()
		return
	}
	if st == recordStateReady && mode == engine.SourceRegion && drawer == drawerNone {
		switch {
		case c.Shortcut(ui.Shift, ui.KeyLeft):
			s.nudgeRegion(-10, 0)
		case c.Shortcut(ui.Shift, ui.KeyRight):
			s.nudgeRegion(10, 0)
		case c.Shortcut(ui.Shift, ui.KeyUp):
			s.nudgeRegion(0, -10)
		case c.Shortcut(ui.Shift, ui.KeyDown):
			s.nudgeRegion(0, 10)
		case c.Shortcut(0, ui.KeyLeft):
			s.nudgeRegion(-2, 0)
		case c.Shortcut(0, ui.KeyRight):
			s.nudgeRegion(2, 0)
		case c.Shortcut(0, ui.KeyUp):
			s.nudgeRegion(0, -2)
		case c.Shortcut(0, ui.KeyDown):
			s.nudgeRegion(0, 2)
		}
	}

	shellRadius := float32(12)
	shellBg := pal.BgElevated
	if pal.Vibrant {
		shellRadius = 8
		shellBg = ui.Transparent
	}

	shell := ui.Column(c).Fill().Radius(shellRadius).Background(shellBg).
		Border(1, winUICardBorder(pal)).Clip()

	shell.Children(func() {
		switch st {
		case recordStateReady:
			ui.Column(c.Key("state-ready")).Fill().Transition(recordStateTransition).Children(func() {
				s.renderReadyDock(c, pal, mode, gamePicker, drawer, rect, winTitle, wins, selIdx, d3dWarn, preset, sysAudio, micAudio, gameOnly, incCursor, backend != nil, probing, likely, pendingStart, downloading, note)
			})
		case recordStateRecording, recordStatePaused:
			ui.Column(c.Key("state-live")).Fill().Transition(recordStateTransition).Children(func() {
				s.renderLiveBar(c, pal, preset, stats, st == recordStatePaused, backend != nil && backend.SupportsPause())
			})
		case recordStateConverting:
			ui.Column(c.Key("state-converting")).Fill().Transition(recordStateTransition).Children(func() {
				s.renderConvertingBar(c, pal, preset, note)
			})
		case recordStateDone:
			ui.Column(c.Key("state-done")).Fill().Transition(recordStateTransition).Children(func() {
				s.renderDoneBar(c, pal, res, note)
			})
		case recordStateError:
			ui.Column(c.Key("state-error")).Fill().Transition(recordStateTransition).Children(func() {
				s.renderErrorBar(c, pal, errText)
			})
		}
	})
}

func (s *recordSession) renderReadyDock(
	c *ui.Context,
	pal pureui.Palette,
	mode uint32,
	gamePicker bool,
	drawer barDrawer,
	rect core.RectI,
	winTitle string,
	wins []platform.CapturableWindow,
	selIdx int,
	d3dWarn bool,
	preset engine.Preset,
	sysAudio, micAudio, gameOnly, incCursor, backendReady, probing, likely, pendingStart, downloading bool,
	note string,
) {
	audioDisabled := preset.Format == "gif"
	hasEngine := backendReady || (probing && likely)

	// Top 56px Studio Dock Row (CleanShot / Win11 Snipping Tool style).
	ui.Row(c).FillWidth().Height(recordBarReadyHeightDIP).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		// Drag handle grip
		ui.Row(c).Padding(6, 2).Center().Shrink(0).DragWindow().
			Tooltip(i18n.S("拖动工具栏位置", "Drag floating bar")).Children(func() {
			ui.Icon(c, pureui.IconGripVertical).Size(14, 14).TextColor(pal.TextMuted)
		})

		// Target source chip (region / window / monitor)
		s.renderSourceChip(c, pal, mode, gamePicker, drawer == drawerWindows, rect, winTitle)

		ui.Box(c).Padding(2, 6).Radius(5).Background(pal.WarningSoft).Shrink(0).Children(func() {
			ui.Text(c, i18n.S("测试", "Beta")).FontSize(9.5).FontWeight(700).SingleLine().TextColor(pal.Warning)
		})

		barDivider(c, pal)

		// Inline media & cursor toggle cluster
		ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			sysIcon := pureui.IconVolume2
			if !sysAudio || audioDisabled {
				sysIcon = pureui.IconVolumeX
			}
			sysTip := i18n.S("系统声音 (已开启)", "System Audio (On)")
			if !sysAudio {
				sysTip = i18n.S("系统声音 (静音)", "System Audio (Muted)")
			}
			if audioDisabled {
				sysTip = i18n.S("动图预设不包含音轨", "GIF presets omit audio")
			}
			dockToggleBtn(c, sysIcon, i18n.S("系统声音", "System Audio"), sysTip, sysAudio && !audioDisabled, audioDisabled, pal, func() {
				s.mu.Lock()
				s.systemAudio = !s.systemAudio
				s.mu.Unlock()
				s.scheduleInvalidate()
			})

			micIcon := pureui.IconMic
			if !micAudio || audioDisabled {
				micIcon = pureui.IconMicOff
			}
			micTip := i18n.S("麦克风 (已开启)", "Microphone (On)")
			if !micAudio {
				micTip = i18n.S("麦克风 (关闭)", "Microphone (Off)")
			}
			if audioDisabled {
				micTip = i18n.S("动图预设不包含音轨", "GIF presets omit audio")
			}
			dockToggleBtn(c, micIcon, i18n.S("麦克风", "Microphone"), micTip, micAudio && !audioDisabled, audioDisabled, pal, func() {
				s.mu.Lock()
				s.micAudio = !s.micAudio
				s.mu.Unlock()
				s.scheduleInvalidate()
			})

			if mode == engine.SourceWindow {
				gameTip := i18n.S("仅录目标进程声音，过滤语音/音乐背景音 (Win11+)", "Isolate target game/window audio only (Win11+)")
				dockToggleBtn(c, pureui.IconGamepad, i18n.S("仅录游戏音", "Game Audio Only"), gameTip, gameOnly && !audioDisabled, audioDisabled, pal, func() {
					s.mu.Lock()
					s.gameProcessAudioOnly = !s.gameProcessAudioOnly
					s.mu.Unlock()
					s.scheduleInvalidate()
				})
			}

			curTip := i18n.S("录制包含鼠标指针 (已开启)", "Include Cursor (On)")
			if !incCursor {
				curTip = i18n.S("录制包含鼠标指针 (已隐藏)", "Include Cursor (Hidden)")
			}
			dockToggleBtn(c, pureui.IconMousePointer, i18n.S("录制鼠标", "Include Cursor"), curTip, incCursor, false, pal, func() {
				s.mu.Lock()
				s.includeCursor = !s.includeCursor
				s.mu.Unlock()
				s.scheduleInvalidate()
			})
		})

		barDivider(c, pal)

		// Preset selector dropdown trigger
		s.renderPresetChip(c, pal, preset, drawer == drawerPresets)

		// Flexible draggable spine
		ui.Box(c).Grow(1).MinWidth(2).FillHeight().DragWindow()

		// Primary Crimson Record CTA, Preparing CTA, or Download Engine CTA
		switch {
		case backendReady:
			s.renderRecordCTA(c, pal)
		case probing && likely:
			s.renderPreparingCTA(c, pal, pendingStart)
		default:
			s.renderGetEngineCTA(c, pal, downloading)
		}

		// Compact close button
		pureui.IconButton(c, pureui.IconClose, i18n.S("关闭", "Close"), i18n.S("取消录制 (Esc)", "Cancel (Esc)"), false, true, pal).
			Size(30, 30).Radius(8).Shrink(0).OnClick(s.cancel)
	})

	// Expandable preset/window drawers or compact status strip
	switch drawer {
	case drawerPresets:
		s.renderPresetDrawer(c, pal, preset)
	case drawerWindows:
		s.renderWindowDrawer(c, pal, wins, selIdx, d3dWarn)
	default:
		if !hasEngine || note != "" {
			s.renderAlertFooter(c, pal, hasEngine, downloading, note)
		}
	}
}

func (s *recordSession) renderSourceChip(
	c *ui.Context,
	pal pureui.Palette,
	mode uint32,
	gamePicker, active bool,
	rect core.RectI,
	winTitle string,
) {
	icon := pureui.IconCrop
	text := fmt.Sprintf("%d×%d", rect.W, rect.H)
	tip := i18n.S("可拖动青色边框调整位置与大小 · 点击重新框选", "Drag cyan frame border to move/resize · Click to reselect")
	switch {
	case mode == engine.SourceMonitor:
		icon = pureui.IconMonitor
		text = i18n.F("全屏 %d×%d", "Screen %d×%d", rect.W, rect.H)
		tip = i18n.S("当前显示器全屏录制目标", "Recording active display fullscreen")
	case mode == engine.SourceWindow:
		icon = pureui.IconAppWindow
		if gamePicker {
			icon = pureui.IconGamepad
		}
		if winTitle != "" {
			text = truncateRunes(winTitle, 11)
		} else {
			text = i18n.S("选择窗口", "Pick Window")
		}
		tip = i18n.S("切换锁定的目标窗口或游戏", "Switch locked target window or game")
	}

	b := ui.ButtonBase(c).Height(34).Padding(0, 9).Radius(8).Gap(6).AlignItems(ui.Center).
		MaxWidth(156).Shrink(1).MinWidth(80).
		Label(i18n.S("切换录制目标", "Switch Target")).Tooltip(tip).Transition(pureui.HoverTransition)
	bg := pal.ControlBg
	fg := pal.Text
	iconFg := pal.Accent
	switch {
	case active:
		bg = winUIActiveFill(pal)
		fg = pal.Accent
		b.Background(bg)
	case b.Pressed():
		bg = winUIActiveFill(pal)
		b.Background(bg).Border(1, winUICardBorder(pal))
	case b.Hovered():
		bg = pal.CardHover
		b.Background(bg).Border(1, winUICardBorder(pal))
	default:
		b.Background(bg).Border(1, winUICardBorder(pal))
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(14, 14).TextColor(iconFg).Shrink(0)
		ui.Text(c, text).FontSize(11.5).FontWeight(500).SingleLine().TextColor(fg).Shrink(1).MinWidth(0)
		if mode == engine.SourceWindow {
			chev := pureui.IconChevronDown
			if active {
				chev = pureui.IconChevronUp
			}
			ui.Icon(c, chev).Size(12, 12).TextColor(pal.TextMuted).Shrink(0)
		}
	})
	if mode == engine.SourceRegion {
		b.OnClick(s.reselectRegion)
	} else if mode == engine.SourceWindow {
		b.OnClick(func() {
			s.mu.Lock()
			empty := len(s.windows) == 0
			s.mu.Unlock()
			if empty {
				s.refreshWindowList()
			}
			s.toggleDrawer(drawerWindows)
		})
	}
}

func (s *recordSession) renderPresetChip(c *ui.Context, pal pureui.Palette, preset engine.Preset, active bool) {
	b := ui.ButtonBase(c).Height(34).Padding(0, 8).Radius(8).Gap(6).AlignItems(ui.Center).Shrink(0).
		Label(i18n.S("选择导出预设", "Select Export Preset")).
		Tooltip(i18n.S("点击切换微信压缩/动图/原画预设", "Switch WeChat MP4, GIF, or 60fps archive preset")).
		Transition(pureui.HoverTransition)

	bg := pal.ControlBg
	fg := pal.Text
	switch {
	case active:
		bg = winUIActiveFill(pal)
		fg = pal.Accent
		b.Background(bg)
	case b.Pressed():
		bg = winUIActiveFill(pal)
		b.Background(bg).Border(1, winUICardBorder(pal))
	case b.Hovered():
		bg = pal.CardHover
		b.Background(bg).Border(1, winUICardBorder(pal))
	default:
		b.Background(bg).Border(1, winUICardBorder(pal))
	}

	fmtLabel := "MP4"
	fmtFg, fmtBg := pal.Accent, pal.AccentSoft
	if preset.Format == "gif" {
		fmtLabel = "GIF"
		fmtFg, fmtBg = pal.KindRich, pal.KindRichSoft
	}
	chev := pureui.IconChevronDown
	if active {
		chev = pureui.IconChevronUp
	}

	b.Children(func() {
		ui.Box(c).Padding(1, 5).Radius(4).Background(fmtBg).Shrink(0).Children(func() {
			ui.Text(c, fmtLabel).FontSize(9.5).FontWeight(700).SingleLine().TextColor(fmtFg)
		})
		ui.Text(c, preset.ShortTitle()).FontSize(11.5).FontWeight(500).SingleLine().TextColor(fg)
		ui.Icon(c, chev).Size(12, 12).TextColor(pal.TextMuted).Shrink(0)
	})
	b.OnClick(func() {
		s.toggleDrawer(drawerPresets)
	})
}

func (s *recordSession) renderRecordCTA(c *ui.Context, pal pureui.Palette) {
	btn := ui.ButtonBase(c).Height(34).Padding(0, 14).Radius(17).Gap(7).Center().Shrink(0).
		Label(i18n.S("开始录制", "Start Recording")).
		Tooltip(i18n.S("开始录制 (Enter)", "Start recording (Enter)")).
		Shadow(0, 3, 12, 0, ui.RGBA(239, 68, 68, 0.36)).
		Transition(pureui.HoverTransition)

	switch {
	case btn.Pressed():
		btn.Background(ui.Hex("#B91C1C"))
	case btn.Hovered():
		btn.Gradient(ui.Hex("#F87171"), ui.Hex("#EF4444"), 135)
	default:
		btn.Gradient(ui.Hex("#EF4444"), ui.Hex("#DC2626"), 135)
	}
	btn.Children(func() {
		ui.Box(c).Size(13, 13).Radius(6.5).Background(ui.RGBA(255, 255, 255, 0.26)).Center().Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(ui.RGB(255, 255, 255))
		})
		ui.Text(c, i18n.S("录制", "Record")).FontSize(12).FontWeight(600).SingleLine().TextColor(ui.RGB(255, 255, 255))
	})
	btn.OnClick(s.startRecording)
}

func (s *recordSession) renderPreparingCTA(c *ui.Context, pal pureui.Palette, pendingStart bool) {
	lbl := i18n.S("准备中…", "Loading…")
	if pendingStart {
		lbl = i18n.S("即将开始…", "Starting…")
	}
	btn := ui.ButtonBase(c).Height(34).Padding(0, 14).Radius(17).Gap(7).Center().Shrink(0).
		Label(lbl).
		Tooltip(i18n.S("正在准备录屏引擎，点击后将在就绪时自动开始录制", "Initializing recorder engine; click to auto-start when ready")).
		Transition(pureui.HoverTransition)

	bg := pal.ControlBg
	fg := pal.TextSecondary
	dot := pal.Danger.Alpha(0.72)
	switch {
	case pendingStart:
		bg = pal.AccentSoft
		fg = pal.Accent
		dot = pal.Accent
		btn.Background(bg)
	case btn.Pressed():
		bg = winUIActiveFill(pal)
		fg = pal.Text
		btn.Background(bg).Border(1, winUICardBorder(pal))
	case btn.Hovered():
		bg = pal.CardHover
		fg = pal.Text
		btn.Background(bg).Border(1, winUICardBorder(pal))
	default:
		btn.Background(bg).Border(1, winUICardBorder(pal))
	}
	btn.Children(func() {
		ui.Box(c).Size(8, 8).Radius(4).Background(dot)
		ui.Text(c, lbl).FontSize(11.5).FontWeight(600).SingleLine().TextColor(fg)
	})
	btn.OnClick(func() {
		s.mu.Lock()
		if s.state == recordStateReady && !s.closed {
			s.pendingStart = true
		}
		s.mu.Unlock()
		s.scheduleInvalidate()
	})
}

func (s *recordSession) renderGetEngineCTA(c *ui.Context, pal pureui.Palette, downloading bool) {
	lbl := i18n.S("获取引擎", "Get Engine")
	if downloading {
		lbl = i18n.S("下载中…", "Downloading…")
	}
	btn := ui.ButtonBase(c).Height(34).Padding(0, 12).Radius(17).Gap(6).Center().Shrink(0).
		Disabled(downloading).
		Label(lbl).
		Tooltip(i18n.S("下载原生录屏引擎 (purerecord_engine.dll)", "Download native recorder engine (purerecord_engine.dll)")).
		Transition(pureui.HoverTransition)

	if downloading {
		btn.Background(pal.ControlBg).Border(1, winUICardBorder(pal))
	} else if btn.Pressed() {
		btn.Background(pal.AccentPressed)
	} else if btn.Hovered() {
		btn.Gradient(pal.AccentHover, pal.Accent, 135)
	} else {
		btn.Gradient(pal.Accent, pal.AccentEnd, 135)
	}
	fg := pal.AccentText
	if downloading {
		fg = pal.TextMuted
	}
	btn.Children(func() {
		ui.Icon(c, pureui.IconDownload).Size(13, 13).TextColor(fg)
		ui.Text(c, lbl).FontSize(11.5).FontWeight(600).SingleLine().TextColor(fg)
	})
	if !downloading {
		btn.OnClick(s.downloadNativeEngine)
	}
}

func (s *recordSession) renderPresetDrawer(c *ui.Context, pal pureui.Palette, curPreset engine.Preset) {
	ui.Column(c.Key("drawer-presets")).FillWidth().Transition(recordDrawerTransition).Children(func() {
		ui.Box(c).Height(1).FillWidth().Background(pal.Border)
		ui.Column(c).FillWidth().Padding(10, 12).Gap(5).Background(pal.BgInset).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, 2, 2, 2).Children(func() {
				ui.Text(c, i18n.S("微信与导出预设", "Export & WeChat Presets")).FontSize(11.5).FontWeight(600).SingleLine().TextColor(pal.Text)
				ui.Spacer(c)
				ui.Text(c, i18n.S("录完自动转码并复制直发", "Auto-convert & copy file on stop")).FontSize(10.5).SingleLine().TextColor(pal.TextMuted)
			})

			for _, p := range engine.AllPresets() {
				p := p
				pID := p.ID
				selected := curPreset.ID == pID

				fmtLabel := "MP4"
				fmtFg, fmtBg := pal.Accent, pal.AccentSoft
				if p.Format == "gif" {
					fmtLabel = "GIF"
					fmtFg, fmtBg = pal.KindRich, pal.KindRichSoft
				}

				row := ui.ButtonBase(c.Key("preset-"+pID)).FillWidth().Height(40).Padding(0, 10).Radius(8).Gap(10).AlignItems(ui.Center).
					Label(p.Title()).Transition(pureui.HoverTransition)
				switch {
				case selected:
					row.Background(winUIActiveFill(pal))
				case row.Pressed():
					row.Background(winUIActiveFill(pal))
				case row.Hovered():
					row.Background(pal.CardHover)
				default:
					row.Background(pal.CardBg).Border(1, winUICardBorder(pal))
				}

				row.Children(func() {
					ui.Box(c).Size(3, 18).Shrink(0).Center().Children(func() {
						if selected {
							ui.Box(c.Key("rec-preset-pill")).Size(3, 18).Radius(1.5).Background(pal.Accent).
								Transition(ui.ElementTransition{Match: recordPresetPill{}, Animation: &pureui.NavPillSpring})
						}
					})
					ui.Box(c).Width(36).Padding(2, 0).Radius(5).Center().Background(fmtBg).Shrink(0).Children(func() {
						ui.Text(c, fmtLabel).FontSize(10).FontWeight(700).SingleLine().TextColor(fmtFg)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, p.Title()).FontSize(11.5).FontWeight(600).SingleLine().TextColor(pal.Text)
						ui.Text(c, p.Summary()).FontSize(10).SingleLine().TextColor(pal.TextMuted)
					})
					if selected {
						ui.Icon(c, pureui.IconCheck).Size(14, 14).TextColor(pal.Accent).Shrink(0)
					}
				})
				row.OnClick(func() {
					s.mu.Lock()
					s.presetID = pID
					s.drawer = drawerNone
					s.mu.Unlock()
					s.syncWindowSize()
				})
			}
		})
	})
}

func (s *recordSession) renderWindowDrawer(
	c *ui.Context,
	pal pureui.Palette,
	wins []platform.CapturableWindow,
	selIdx int,
	d3dWarn bool,
) {
	ui.Column(c.Key("drawer-windows")).FillWidth().Transition(recordDrawerTransition).Children(func() {
		ui.Box(c).Height(1).FillWidth().Background(pal.Border)
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Background(pal.BgInset).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.S("选择目标窗口 / 游戏 (防遮挡独立采集)", "Select Target Window / Game (Occlusion-Free Capture)")).
					FontSize(11.5).FontWeight(600).SingleLine().TextColor(pal.Text).Grow(1).MinWidth(0)
				refBtn := ui.ButtonBase(c).Height(26).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(0).
					Label(i18n.S("刷新", "Refresh")).Transition(pureui.HoverTransition)
				bg := pal.ControlBg
				if refBtn.Pressed() {
					bg = winUIActiveFill(pal)
				} else if refBtn.Hovered() {
					bg = pal.CardHover
				}
				refBtn.Background(bg).Border(1, winUICardBorder(pal))
				refBtn.Children(func() {
					ui.Icon(c, pureui.IconRotateCcw).Size(11, 11).TextColor(pal.TextSecondary)
					ui.Text(c, i18n.S("刷新", "Refresh")).FontSize(10.5).FontWeight(500).SingleLine().TextColor(pal.TextSecondary)
				})
				refBtn.OnClick(s.refreshWindowList)
			})

			if len(wins) == 0 {
				ui.Box(c).FillWidth().Padding(12).Radius(8).Background(pal.CardBg).Border(1, winUICardBorder(pal)).Children(func() {
					ui.Text(c, i18n.S("未发现可见窗口，点击刷新或切回桌面窗口重试", "No capturable windows found. Switch to a window and click Refresh.")).
						FontSize(11).TextColor(pal.TextMuted)
				})
			} else {
				limit := min(4, len(wins))
				for i := 0; i < limit; i++ {
					w := wins[i]
					idx := i
					selected := idx == selIdx
					title := w.Title
					if w.ExeName != "" {
						title = fmt.Sprintf("[%s] %s", w.ExeName, w.Title)
					}
					title = truncateRunes(title, 42)
					dims := fmt.Sprintf("%dx%d", w.Bounds.W, w.Bounds.H)

					row := ui.ButtonBase(c.Key(fmt.Sprintf("win-%d", i))).FillWidth().Height(36).Padding(0, 10).Radius(8).Gap(8).AlignItems(ui.Center).
						Label(title).Transition(pureui.HoverTransition)
					switch {
					case selected:
						row.Background(winUIActiveFill(pal))
					case row.Pressed():
						row.Background(winUIActiveFill(pal))
					case row.Hovered():
						row.Background(pal.CardHover)
					default:
						row.Background(pal.CardBg).Border(1, winUICardBorder(pal))
					}

					row.Children(func() {
						ui.Box(c).Size(3, 16).Shrink(0).Center().Children(func() {
							if selected {
								ui.Box(c.Key("rec-win-pill")).Size(3, 16).Radius(1.5).Background(pal.Accent).
									Transition(ui.ElementTransition{Match: recordWindowPill{}, Animation: &pureui.NavPillSpring})
							}
						})
						ui.Icon(c, pureui.IconAppWindow).Size(14, 14).TextColor(pal.Accent).Shrink(0)
						ui.Text(c, title).FontSize(11.5).FontWeight(500).SingleLine().TextColor(pal.Text).Grow(1).MinWidth(0)
						ui.Box(c).Padding(2, 6).Radius(4).Background(pal.ControlBg).Shrink(0).Children(func() {
							ui.Text(c, dims).FontSize(10).FontWeight(500).SingleLine().TextColor(pal.TextMuted)
						})
						if selected {
							ui.Icon(c, pureui.IconCheck).Size(13, 13).TextColor(pal.Accent).Shrink(0)
						}
					})
					row.OnClick(func() {
						s.mu.Lock()
						s.selectWindowLocked(idx)
						rect := s.rect
						showBorder := s.cfg.ShowRecordingBorder
						s.drawer = drawerNone
						s.mu.Unlock()
						if s.border != nil && showBorder {
							s.border.Update(rect, borderReady)
						}
						s.syncWindowSize()
					})
				}
			}

			if d3dWarn {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Padding(4, 8).Radius(6).Background(pal.WarningSoft).Children(func() {
					ui.Icon(c, pureui.IconAlertCircle).Size(12, 12).TextColor(pal.Warning).Shrink(0)
					ui.Text(c, i18n.S("检测到独占全屏游戏，若画面黑屏建议切换“无边框窗口”", "Exclusive fullscreen detected; use Borderless Window if capture appears black")).
						FontSize(10).SingleLine().TextColor(pal.Warning).Grow(1).MinWidth(0)
				})
			}
		})
	})
}

func (s *recordSession) renderAlertFooter(c *ui.Context, pal pureui.Palette, hasEngine, downloading bool, note string) {
	ui.Column(c.Key("alert-footer")).FillWidth().Transition(recordDrawerTransition).Children(func() {
		ui.Box(c).Height(1).FillWidth().Background(pal.Border)
		bg := pal.BgInset
		fg := pal.TextSecondary
		msg := note
		icon := pureui.IconInfo
		iconCol := pal.Accent
		if !hasEngine {
			bg = pal.DangerSoft
			fg = pal.Text
			icon = pureui.IconAlertCircle
			iconCol = pal.Danger
			if msg == "" {
				msg = i18n.S("尚未安装录屏原生引擎，点击右侧「获取引擎」一键部署 (支持 WGC 抗遮挡 + 微信转码)", "Recorder engine missing. Click Get Engine for WGC capture + WeChat auto-convert.")
			}
		}
		if downloading {
			fg = pal.Accent
		}
		ui.Row(c).FillWidth().Height(40).Padding(0, 12).Gap(8).AlignItems(ui.Center).Background(bg).Children(func() {
			ui.Icon(c, icon).Size(14, 14).TextColor(iconCol).Shrink(0)
			ui.Text(c, msg).FontSize(10.5).SingleLine().TextColor(fg).Grow(1).MinWidth(0)
		})
	})
}

func (s *recordSession) renderLiveBar(
	c *ui.Context,
	pal pureui.Palette,
	preset engine.Preset,
	stats engine.LiveStats,
	paused bool,
	canPause bool,
) {
	sec := float64(stats.ElapsedMs) / 1000.0
	mm := int(sec) / 60
	ss := int(sec) % 60
	mbWritten := float64(stats.BytesWritten) / (1024 * 1024)

	ui.Row(c).FillWidth().Height(recordBarLiveHeightDIP-3).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
		// Drag handle grip
		ui.Row(c).Padding(6, 2).Center().Shrink(0).DragWindow().Children(func() {
			ui.Icon(c, pureui.IconGripVertical).Size(14, 14).TextColor(pal.TextMuted)
		})

		// Live pulse status dot or Paused indicator
		if paused {
			ui.Box(c).Size(16, 16).Radius(8).Background(pal.Warning.Alpha(0.24)).Center().Shrink(0).Children(func() {
				ui.Box(c).Size(7, 7).Radius(2).Background(pal.Warning)
			})
		} else {
			ui.Box(c).Size(16, 16).Radius(8).Background(pal.Danger.Alpha(0.24)).Center().Shrink(0).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(pal.Danger)
			})
		}

		// Monospace-like tabular elapsed timer
		ui.Text(c, fmt.Sprintf("%02d:%02d", mm, ss)).FontSize(17).FontWeight(700).SingleLine().TextColor(pal.Text).Shrink(0).
			ContentTransition(ui.ContentTransition{Numeric: true})

		barDivider(c, pal)

		// 2-line compact telemetry (preset + method badge / budget)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).DragWindow().Children(func() {
			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				statusWord := preset.ShortTitle()
				if paused {
					statusWord = i18n.S("已暂停 · ", "Paused · ") + preset.ShortTitle()
				}
				ui.Text(c, statusWord).FontSize(11).FontWeight(600).SingleLine().TextColor(pal.Text).Shrink(1).MinWidth(0)
				if stats.CaptureMethod != "" {
					ui.Box(c).Padding(1, 5).Radius(4).Background(pal.AccentSoft).Shrink(0).Children(func() {
						ui.Text(c, stats.CaptureMethod).FontSize(9).FontWeight(700).SingleLine().TextColor(pal.Accent)
					})
				}
			})
			var sub string
			if preset.MaxBytes > 0 {
				maxMB := float64(preset.MaxBytes) / (1024 * 1024)
				sub = fmt.Sprintf("%.1f / %.1f MB · %d f", mbWritten, maxMB, stats.FramesEncoded)
			} else {
				sub = fmt.Sprintf("%.1f MB · %d fps", mbWritten, preset.TargetFPS)
			}
			ui.Text(c, sub).FontSize(10).SingleLine().TextColor(pal.TextMuted)
		})

		// Controls: Pause/Resume, Crimson Stop Pill, Discard
		ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
			if canPause {
				pIcon := pureui.IconPause
				pLbl := i18n.S("暂停录制", "Pause")
				if paused {
					pIcon = pureui.IconPlay
					pLbl = i18n.S("继续录制", "Resume")
				}
				dockToggleBtn(c, pIcon, pLbl, pLbl, paused, false, pal, s.togglePause)
			}

			stopBtn := ui.ButtonBase(c).Height(32).Padding(0, 12).Radius(16).Gap(5).Center().Shrink(0).
				Label(i18n.S("停止并导出", "Stop & Export")).
				Tooltip(i18n.S("停止录制并按预设自动导出", "Stop recording and convert to WeChat preset")).
				Transition(pureui.HoverTransition)
			switch {
			case stopBtn.Pressed():
				stopBtn.Background(ui.Hex("#B91C1C"))
			case stopBtn.Hovered():
				stopBtn.Gradient(ui.Hex("#F87171"), ui.Hex("#EF4444"), 135)
			default:
				stopBtn.Gradient(ui.Hex("#EF4444"), ui.Hex("#DC2626"), 135)
			}
			stopBtn.Children(func() {
				ui.Icon(c, pureui.IconStop).Size(10, 10).TextColor(ui.RGB(255, 255, 255))
				ui.Text(c, i18n.S("停止", "Stop")).FontSize(11.5).FontWeight(600).SingleLine().TextColor(ui.RGB(255, 255, 255))
			})
			stopBtn.OnClick(s.stopAndExport)

			pureui.IconButton(c, pureui.IconTrash, i18n.S("放弃录制", "Discard"), i18n.S("放弃本次录制并删除临时文件", "Discard recording"), false, true, pal).
				Size(30, 30).Radius(8).Shrink(0).OnClick(s.cancel)
		})
	})

	// Bottom 3px edge progress / WeChat quota bar
	ratio := float32(0)
	if preset.MaxBytes > 0 && stats.BytesWritten > 0 {
		ratio = minf(1, float32(stats.BytesWritten)/float32(preset.MaxBytes))
	}
	barCol := pal.Accent
	switch {
	case ratio > 0.95:
		barCol = pal.Danger
	case ratio > 0.78:
		barCol = pal.Warning
	case paused:
		barCol = pal.Warning
	}
	barBox := ui.Box(c).FillWidth().Height(3).Background(pal.Border)
	animRatio := barBox.AnimateTo("quota-ratio", ratio, ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut})
	barBox.Draw(func(p *ui.Painter, r ui.Rect) {
		if animRatio > 0.001 {
			w := maxf(8, r.W*animRatio)
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, barCol, 0)
		}
	})
}

func (s *recordSession) renderConvertingBar(c *ui.Context, pal pureui.Palette, preset engine.Preset, note string) {
	ui.Row(c).FillWidth().Height(recordBarConvertingHeightDIP-3).Padding(0, 14).Gap(10).AlignItems(ui.Center).DragWindow().Children(func() {
		ui.Box(c).Size(32, 32).Radius(9).Background(pal.AccentSoft).Center().Shrink(0).Children(func() {
			ui.Icon(c, pureui.IconFilm).Size(16, 16).TextColor(pal.Accent)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, i18n.F("正在智能转换「%s」…", "Converting to %s…", preset.Title())).
				FontSize(12.5).FontWeight(600).SingleLine().TextColor(pal.Text)
			msg := note
			if msg == "" {
				msg = i18n.S("正在匹配分辨率与码率，完成后自动复制到剪贴板…", "Optimizing resolution and bitrate for instant WeChat paste…")
			}
			ui.Text(c, msg).FontSize(11).SingleLine().TextColor(pal.TextMuted)
		})
		fmtTag := "MP4"
		if preset.Format == "gif" {
			fmtTag = "GIF"
		}
		pureui.PillBadge(c, fmtTag, pal.Accent, pal.AccentSoft)
	})

	ui.Box(c).FillWidth().Height(3).Background(pal.Border).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * 0.68, H: r.H}, pal.Accent, 0)
	})
}

func (s *recordSession) renderDoneBar(c *ui.Context, pal pureui.Palette, res *engine.ExportResult, note string) {
	if res == nil {
		return
	}
	mb := float64(res.SizeBytes) / (1024 * 1024)
	banner := i18n.F("微信直发就绪 · %.1f MB · 已复制 (Ctrl+V)", "WeChat Ready · %.1f MB · Copied (Ctrl+V)", mb)
	if !res.CopiedToClipboard {
		banner = i18n.F("导出完成 · %.1f MB", "Export Ready · %.1f MB", mb)
	}
	sub := fmt.Sprintf("%s · %d×%d", filepath.Base(res.OutputPath), res.Width, res.Height)

	// Top result header row (draggable)
	ui.Row(c).FillWidth().Padding(11, 12).Gap(10).AlignItems(ui.Center).DragWindow().Children(func() {
		ui.Box(c).Size(32, 32).Radius(9).Background(pal.SuccessSoft).Center().Shrink(0).Children(func() {
			ui.Icon(c, pureui.IconCheck).Size(16, 16).TextColor(pal.Success)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, banner).FontSize(12).FontWeight(600).SingleLine().TextColor(pal.Success)
			ui.Text(c, sub).FontSize(11).SingleLine().TextColor(pal.TextMuted)
		})
		barActionBtn(c, pureui.IconVideoRec, i18n.S("再录一条", "Record Again"), i18n.S("使用当前参数再录一条", "Record another clip with the same setup"), false, pal, func() {
			s.mu.Lock()
			s.state = recordStateReady
			s.drawer = drawerNone
			s.exportRes = nil
			s.statusNote = ""
			s.stats = engine.LiveStats{}
			s.recStartedAt = time.Time{}
			s.recPausedAt = time.Time{}
			s.recPausedDur = 0
			mode := s.mode
			rect := s.rect
			showBorder := s.cfg.ShowRecordingBorder && mode != engine.SourceMonitor
			s.mu.Unlock()
			if s.border != nil {
				if mode == engine.SourceRegion {
					s.border.UpdateInteractive(rect, borderReady, true)
				} else if showBorder {
					s.border.Update(rect, borderReady)
				}
			}
			s.syncWindowSize()
		})
		pureui.IconButton(c, pureui.IconClose, i18n.S("关闭", "Close"), i18n.S("关闭 (Esc)", "Close (Esc)"), false, false, pal).
			Size(28, 28).Radius(8).Shrink(0).OnClick(s.cancel)
	})

	ui.Box(c).Height(1).FillWidth().Background(pal.Border)

	// Bottom Studio quick-action footer strip
	ui.Row(c).FillWidth().Grow(1).Padding(0, 12).Gap(6).AlignItems(ui.Center).Background(pal.BgInset).Children(func() {
		barActionBtn(c, pureui.IconCopy, i18n.S("复制文件", "Copy File"), "", res.CopiedToClipboard, pal, func() {
			if err := s.copyOutputToClipboard(res.OutputPath); err == nil {
				s.mu.Lock()
				s.statusNote = i18n.S("已复制，去微信直接 Ctrl+V 发送", "Copied! Paste in WeChat with Ctrl+V")
				s.mu.Unlock()
				s.scheduleInvalidate()
			}
		})
		if res.PresetID != config.RecordPresetWeChatVideo24M {
			barActionBtn(c, nil, i18n.S("转微信 ≤24M", "WeChat 24M"), "", false, pal, func() {
				s.convertCurrentToPreset(config.RecordPresetWeChatVideo24M)
			})
		}
		if res.PresetID != config.RecordPresetWeChatGIF1M {
			barActionBtn(c, nil, i18n.S("转微信动图", "WeChat GIF"), "", false, pal, func() {
				s.convertCurrentToPreset(config.RecordPresetWeChatGIF1M)
			})
		}
		if s.plugin != nil && !s.plugin.headless() {
			barActionBtn(c, pureui.IconFolder, i18n.S("打开目录", "Open Folder"), "", false, pal, func() {
				_ = mygo.Shell.OpenPath(filepath.Dir(res.OutputPath))
			})
		}
		ui.Spacer(c)
		if note != "" {
			ui.Text(c, note).FontSize(10.5).SingleLine().TextColor(pal.Warning).Shrink(1).MinWidth(0)
		}
	})
}

func (s *recordSession) renderErrorBar(c *ui.Context, pal pureui.Palette, errText string) {
	ui.Row(c).Fill().Padding(12, 14).Gap(10).AlignItems(ui.Center).DragWindow().Children(func() {
		ui.Box(c).Size(32, 32).Radius(9).Background(pal.DangerSoft).Center().Shrink(0).Children(func() {
			ui.Icon(c, pureui.IconAlertCircle).Size(16, 16).TextColor(pal.Danger)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, i18n.S("录屏 / 转码失败", "Recording / Export Failed")).FontSize(12).FontWeight(600).SingleLine().TextColor(pal.Danger)
			ui.Text(c, errText).FontSize(11).SingleLine().TextColor(pal.TextSecondary)
		})
		barActionBtn(c, pureui.IconRotateCcw, i18n.S("重试", "Retry"), "", true, pal, func() {
			s.mu.Lock()
			s.state = recordStateReady
			s.drawer = drawerNone
			s.errorText = ""
			s.stats = engine.LiveStats{}
			s.recStartedAt = time.Time{}
			s.recPausedAt = time.Time{}
			s.recPausedDur = 0
			mode := s.mode
			rect := s.rect
			showBorder := s.cfg.ShowRecordingBorder && mode != engine.SourceMonitor
			s.mu.Unlock()
			if s.border != nil {
				if mode == engine.SourceRegion {
					s.border.UpdateInteractive(rect, borderReady, true)
				} else if showBorder {
					s.border.Update(rect, borderReady)
				}
			}
			s.syncWindowSize()
		})
		pureui.IconButton(c, pureui.IconClose, i18n.S("关闭", "Close"), "", false, true, pal).
			Size(28, 28).Radius(8).Shrink(0).OnClick(s.cancel)
	})
}

func dockToggleBtn(
	c *ui.Context,
	icon *ui.SVG,
	label, tooltip string,
	active, disabled bool,
	pal pureui.Palette,
	fn func(),
) {
	b := ui.ButtonBase(c).Size(32, 32).Radius(8).Center().Shrink(0).
		Disabled(disabled).Label(label).Transition(pureui.HoverTransition)
	if tooltip != "" {
		b.Tooltip(tooltip)
	}
	bg := pal.ControlBg
	fg := pal.TextSecondary
	switch {
	case disabled:
		bg = ui.Transparent
		fg = pal.TextMuted.Alpha(0.45)
		b.Background(bg)
	case active:
		bg = pal.AccentSoft
		fg = pal.Accent
		if b.Pressed() {
			bg = pal.Accent.Alpha(0.24)
		} else if b.Hovered() {
			bg = pal.Accent.Alpha(0.20)
		}
		b.Background(bg)
	case b.Pressed():
		bg = winUIActiveFill(pal)
		fg = pal.Text
		b.Background(bg).Border(1, winUICardBorder(pal))
	case b.Hovered():
		bg = pal.CardHover
		fg = pal.Text
		b.Background(bg).Border(1, winUICardBorder(pal))
	default:
		b.Background(bg).Border(1, winUICardBorder(pal))
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	if !disabled && fn != nil {
		b.OnClick(fn)
	}
}

func barActionBtn(
	c *ui.Context,
	icon *ui.SVG,
	label, tooltip string,
	active bool,
	pal pureui.Palette,
	fn func(),
) {
	b := ui.ButtonBase(c).Height(28).Padding(0, 10).Radius(7).Gap(5).Center().Shrink(0).
		Label(label).Transition(pureui.HoverTransition)
	if tooltip != "" {
		b.Tooltip(tooltip)
	}
	bg := pal.ControlBg
	fg := pal.TextSecondary
	switch {
	case active:
		bg = pal.AccentSoft
		fg = pal.Accent
		b.Background(bg)
	case b.Pressed():
		bg = winUIActiveFill(pal)
		fg = pal.Text
		b.Background(bg).Border(1, winUICardBorder(pal))
	case b.Hovered():
		bg = pal.CardHover
		fg = pal.Text
		b.Background(bg).Border(1, winUICardBorder(pal))
	default:
		b.Background(bg).Border(1, winUICardBorder(pal))
	}
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(12, 12).TextColor(fg)
		}
		ui.Text(c, label).FontSize(11).FontWeight(500).SingleLine().TextColor(fg)
	})
	if fn != nil {
		b.OnClick(fn)
	}
}

func barDivider(c *ui.Context, pal pureui.Palette) {
	ui.Box(c).Width(1).Height(20).Background(winUICardBorder(pal)).Shrink(0)
}

func winUICardBorder(pal pureui.Palette) ui.Color {
	if pal.Dark {
		if pal.Vibrant {
			return ui.RGBA(0, 0, 0, 0.22)
		}
		return ui.RGBA(0, 0, 0, 0.36)
	}
	return ui.RGBA(0, 0, 0, 0.06)
}

func winUIActiveFill(pal pureui.Palette) ui.Color {
	if pal.Dark {
		return ui.RGBA(255, 255, 255, 0.06)
	}
	if pal.Vibrant {
		return ui.RGBA(0, 0, 0, 0.045)
	}
	return ui.RGBA(0, 0, 0, 0.055)
}

func truncateRunes(s string, maxLen int) string {
	rs := []rune(s)
	if len(rs) <= maxLen || maxLen < 3 {
		return s
	}
	return string(rs[:maxLen-1]) + "…"
}
