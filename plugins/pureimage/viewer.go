package pureimage

import (
	_ "embed"
	"fmt"
	"image"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit"
	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
	pureui "pureutils/pkg/purekit/ui"
)

const hudDelay = 2600 * time.Millisecond

//go:embed icon.png
var viewerIconPNG []byte

// Callbacks connects the FreeImage viewer module back to the PureUtils host.
type Callbacks struct {
	OnPrefsChange     func(config.PureImageConfig)
	OnPinImage        func(image.Image)
	OnOCRImage        func(image.Image)
	OnCopyText        func(string)
	OnCopyImage       func(png []byte)
	OnOpenSettings    func()
	OnNotify          func(purekit.Notification)
	OnAllClosed       func()
	KeepWindowOnClose func() bool
	ShouldIgnoreSpace func() bool
	Logf              func(format string, args ...any)
	LogInfof          func(format string, args ...any)
	CanPin            func() bool
	CanOCR            func() bool
	Headless          bool
}

type preloadEntry struct {
	bmp       *ui.Bitmap
	raw       image.Image
	sw        int
	sh        int
	ex        ExifData
	alpha     bool
	sizeBytes int64
	modTime   time.Time
}

type pendingDirScan struct {
	scanID    int64
	dir       string
	targetAbs string
	recursive bool
	sortMode  string
	sortDesc  bool
}

// Viewer implements the modular FreeImage MyGo image viewer and Explorer space preview.
type Viewer struct {
	win        *mygo.Window
	winVisible bool

	prefs config.PureImageConfig
	cb    Callbacks

	items       []string
	idx         int
	dir         string
	path        string
	displayName string

	bmp        *ui.Bitmap
	currentImg image.Image
	baseImg    image.Image // used for in-memory OpenImage transforms
	previewW   int
	srcW       int
	srcH       int
	hasAlpha   bool
	full       bool
	fullLoad   bool
	loading    bool

	sizeBytes int64
	modTime   time.Time
	exif      ExifData

	zoom float32
	fit  bool
	off  ui.Point

	viewW float32
	viewH float32

	seq     atomic.Int64
	scanSeq atomic.Int64

	frameCursor    ui.Point
	frameCursorOK  bool
	frameMouseDown bool

	slideshow bool
	slideStop chan struct{}

	fullscreen  bool
	alwaysOnTop bool
	info        string

	userRotate int
	flipH      bool
	flipV      bool

	checkerBmp *ui.Bitmap
	checkerW   int
	checkerH   int

	hudVisible   bool
	hudTimer     *time.Timer
	lastActivity time.Time
	lastPointer  ui.Point
	pointerKnown bool

	settingsOpen   bool
	sortOpen       bool
	menuOpenedAt   time.Time
	settingsAnchor ui.Rect
	sortAnchor     ui.Rect
	menuSub        string
	menuSubY       float32

	animFrames  []*ui.Bitmap
	animDelays  []time.Duration
	animIdx     int
	animStop    chan struct{}
	animPlaying bool
	animPaused  bool

	preloadMu sync.Mutex
	preload   map[string]preloadEntry

	toast     string
	toastTill time.Time

	openStartedAt    time.Time
	pendingDirScan   *pendingDirScan
	pendingShowSeq   int64
	pendingShowTimer *time.Timer
	revealCloaked    bool
	revealPending    bool
	revealGen        int64
	revealTimer      *time.Timer

	space      *spaceHookManager
	previewWin *mygo.Window

	panning         bool
	panMoved        bool
	panStartPointer ui.Point
	panStartOff     ui.Point
	panStartZoom    float32

	wheelNavAccum float32
	wheelNavAt    time.Time

	toolbarRect ui.Rect

	closed        atomic.Bool
	shuttingDown  atomic.Bool
	idleReleasing atomic.Bool

	idleReleaseMu    sync.Mutex
	idleReleaseTimer *time.Timer
}

// New creates a FreeImage Viewer module instance.
func New(prefs config.PureImageConfig, cb Callbacks) *Viewer {
	v := &Viewer{
		prefs:      normalizeViewerPrefs(prefs),
		cb:         cb,
		hudVisible: true,
	}
	v.space = newSpaceHookManager(cb.Headless, cb.ShouldIgnoreSpace, cb.Logf)
	return v
}

func (v *Viewer) canPin() bool {
	return v.cb.CanPin != nil && v.cb.CanPin() && v.cb.OnPinImage != nil
}

func (v *Viewer) canOCR() bool {
	return v.cb.CanOCR != nil && v.cb.CanOCR() && v.cb.OnOCRImage != nil
}

func normalizeViewerPrefs(p config.PureImageConfig) config.PureImageConfig {
	p.Normalize()
	return p
}

// Open opens path (file or directory) or focuses the viewer window when path is empty.
func (v *Viewer) Open(path string) {
	if v.closed.Load() {
		return
	}
	v.cancelIdleRelease()
	v.idleReleasing.Store(false)
	if v.space != nil {
		v.space.Hide()
	}
	reusingHidden := !v.cb.Headless && v.win != nil && !v.win.IsDestroyed() && !v.winVisible
	v.cancelPendingShow()
	if strings.TrimSpace(path) != "" {
		v.OpenPath(path)
	} else if v.path == "" && v.currentImg == nil {
		v.info = tr(v.prefs.Language, "open")
	}
	if !v.cb.Headless {
		if reusingHidden && v.loading && v.bmp == nil {
			v.schedulePendingShow(v.seq.Load(), 120*time.Millisecond)
			return
		}
		v.ensureWindow()
	}
}

// OpenImage displays an in-memory image (e.g. from PureClip history or pin) in the viewer.
func (v *Viewer) OpenImage(title string, img image.Image) {
	if v.closed.Load() || img == nil {
		return
	}
	v.cancelIdleRelease()
	v.idleReleasing.Store(false)
	v.cancelPendingShow()
	v.scanSeq.Add(1)
	v.pendingDirScan = nil
	v.stopAnimation()
	if v.bmp != nil {
		v.bmp.ReleasePixels()
		v.bmp = nil
	}
	v.clearPreload()
	v.items = nil
	v.idx = 0
	v.dir = ""
	v.path = ""
	if strings.TrimSpace(title) == "" {
		title = "PureImage"
	}
	v.displayName = title
	v.userRotate = 0
	v.flipH = false
	v.flipV = false
	v.animPaused = false
	v.baseImg = img
	v.currentImg = img
	v.bmp = ui.NewBitmap(img)
	b := img.Bounds()
	v.srcW, v.srcH = b.Dx(), b.Dy()
	v.previewW = v.srcW
	v.full = true
	v.fullLoad = false
	v.loading = false
	v.sizeBytes = 0
	v.modTime = time.Time{}
	v.exif = ExifData{Orientation: 1}
	v.fit = true
	v.zoom = 0
	v.off = ui.Point{}
	v.resetPan()
	v.wheelNavAccum = 0
	v.updateInfo()

	if !v.cb.Headless {
		v.ensureWindow()
		if v.win != nil {
			v.win.SetTitle("PureImage — " + title)
			v.win.Invalidate()
		}
	}
}

// ShowWindow brings an existing viewer window to front or opens an empty one.
func (v *Viewer) ShowWindow() {
	if v.closed.Load() || v.cb.Headless {
		return
	}
	v.ensureWindow()
}

// IsOpen reports whether the main viewer window is currently open.
func (v *Viewer) IsOpen() bool {
	return v.win != nil && v.winVisible
}

func (v *Viewer) cancelPendingShow() {
	v.pendingShowSeq = 0
	if v.pendingShowTimer != nil {
		v.pendingShowTimer.Stop()
		v.pendingShowTimer = nil
	}
}

func (v *Viewer) schedulePendingShow(seq int64, delay time.Duration) {
	v.cancelPendingShow()
	v.pendingShowSeq = seq
	v.pendingShowTimer = time.AfterFunc(delay, func() {
		if v.closed.Load() || v.cb.Headless {
			return
		}
		mygo.RunOnMain(func() {
			if v.closed.Load() || v.pendingShowSeq != seq {
				return
			}
			v.cancelPendingShow()
			v.ensureWindow()
		})
	})
}

func (v *Viewer) cancelCloakedReveal() {
	v.revealGen++
	v.revealPending = false
	wasCloaked := v.revealCloaked
	v.revealCloaked = false
	if v.revealTimer != nil {
		v.revealTimer.Stop()
		v.revealTimer = nil
	}
	if wasCloaked && !v.cb.Headless && v.win != nil && !v.win.IsDestroyed() {
		setWindowCloak(v.win.NativeHandle(), false)
	}
}

func (v *Viewer) beginCloakedReveal(hwnd uintptr) {
	v.revealGen++
	gen := v.revealGen
	if v.revealTimer != nil {
		v.revealTimer.Stop()
		v.revealTimer = nil
	}
	if hwnd != 0 && setWindowCloak(hwnd, true) {
		v.revealCloaked = true
		v.revealPending = true
		v.revealTimer = time.AfterFunc(250*time.Millisecond, func() {
			if v.closed.Load() || v.cb.Headless {
				return
			}
			mygo.RunOnMain(func() {
				v.finishCloakedReveal(gen)
			})
		})
		return
	}
	v.revealCloaked = false
	v.revealPending = false
}

func (v *Viewer) finishCloakedReveal(gen int64) {
	if gen != v.revealGen || !v.revealCloaked {
		return
	}
	v.revealPending = false
	v.revealCloaked = false
	if v.revealTimer != nil {
		v.revealTimer.Stop()
		v.revealTimer = nil
	}
	if v.win != nil && !v.win.IsDestroyed() {
		hwnd := v.win.NativeHandle()
		flushWindowGDI()
		setWindowCloak(hwnd, false)
		if v.winVisible {
			v.win.Focus()
			focusViewerWindow(hwnd)
		}
	}
}

func (v *Viewer) clearStaleVisual() {
	v.stopAnimation()
	if v.bmp != nil {
		v.bmp.ReleasePixels()
		v.bmp = nil
	}
	v.currentImg = nil
	v.baseImg = nil
	v.srcW = 0
	v.srcH = 0
	v.previewW = 0
	v.hasAlpha = false
}

func (v *Viewer) ensureWindow() {
	if v.cb.Headless || v.closed.Load() {
		return
	}
	v.cancelIdleRelease()
	v.idleReleasing.Store(false)
	if v.win != nil && !v.win.IsDestroyed() {
		wasHidden := !v.winVisible
		if v.path != "" {
			v.win.SetTitle("PureImage — " + filepath.Base(v.path))
		} else if v.displayName != "" {
			v.win.SetTitle("PureImage — " + v.displayName)
		} else {
			v.win.SetTitle("PureImage")
		}
		v.winVisible = true
		if wasHidden {
			// Keep the previously rendered HWND pixels cloaked by DWM until the new frame presents.
			v.beginCloakedReveal(v.win.NativeHandle())
			v.win.Show()
			v.showHUD()
			v.win.Invalidate()
			return
		}
		v.win.Show()
		v.win.Focus()
		focusViewerWindow(v.win.NativeHandle())
		v.showHUD()
		v.win.Invalidate()
		return
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     "PureImage",
		Width:     1280,
		Height:    800,
		MinWidth:  640,
		MinHeight: 460,
		Hidden:    true,
		StateKey:  "viewer",
		Content:   ui.View(v.View),
	})
	applyViewerTaskbarIdentity(win.NativeHandle(), viewerIconPNG)
	_ = win.SetIcon(viewerIconPNG)
	v.win = win
	v.winVisible = true
	applyDarkTitleBar(win.NativeHandle())

	if v.path != "" {
		win.SetTitle("PureImage — " + filepath.Base(v.path))
	} else if v.displayName != "" {
		win.SetTitle("PureImage — " + v.displayName)
	}

	win.OnFileDrop(func(e *mygo.FileDropEvent) {
		if len(e.Paths) == 0 {
			return
		}
		v.OpenPath(e.Paths[0])
		v.showHUD()
	})
	win.OnFocus(func() { v.showHUD() })
	win.OnClose(func(e *mygo.CloseEvent) {
		if !v.shuttingDown.Load() && !v.idleReleasing.Load() && v.cb.KeepWindowOnClose != nil && v.cb.KeepWindowOnClose() {
			e.PreventDefault()
			v.hideWindow()
		}
	})
	win.OnClosed(func() {
		v.cancelIdleRelease()
		v.idleReleasing.Store(false)
		v.resetPan()
		v.stopAnimation()
		v.stopSlideshow()
		if v.hudTimer != nil {
			v.hudTimer.Stop()
			v.hudTimer = nil
		}
		v.clearPreload()
		v.releaseChecker()
		v.alwaysOnTop = false
		v.fullscreen = false
		v.winVisible = false
		v.win = nil
		if v.previewWin != nil {
			pw := v.previewWin
			v.previewWin = nil
			pw.Close()
		}
		if v.cb.OnAllClosed != nil {
			v.cb.OnAllClosed()
		}
	})

	win.Show()
	win.Focus()
	focusViewerWindow(win.NativeHandle())
	v.showHUD()
}

func (v *Viewer) hideWindow() {
	v.winVisible = false
	v.cancelPendingShow()
	v.scanSeq.Add(1)
	v.seq.Add(1)
	v.pendingDirScan = nil
	v.stopAnimation()
	v.stopSlideshow()
	if v.hudTimer != nil {
		v.hudTimer.Stop()
	}
	v.clearPreload()
	v.releaseChecker()
	if v.bmp != nil {
		v.bmp.ReleasePixels()
		v.bmp = nil
	}
	v.currentImg = nil
	v.baseImg = nil
	v.srcW = 0
	v.srcH = 0
	v.previewW = 0
	v.hasAlpha = false
	v.path = ""
	v.displayName = ""
	v.items = nil
	v.idx = 0
	v.loading = false
	v.full = false
	v.fullLoad = false
	v.settingsOpen = false
	v.sortOpen = false
	v.menuSub = ""
	v.openStartedAt = time.Time{}
	v.resetPan()
	v.wheelNavAccum = 0
	if v.previewWin != nil {
		pw := v.previewWin
		v.previewWin = nil
		pw.Close()
	}
	if v.win != nil && !v.win.IsDestroyed() {
		if v.fullscreen {
			v.fullscreen = false
			v.win.SetFullScreen(false)
		}
		if v.alwaysOnTop {
			v.alwaysOnTop = false
			v.win.SetAlwaysOnTop(false)
		}
		v.win.Hide()
	}
	v.cancelCloakedReveal()
	v.scheduleIdleRelease()
	ScheduleCodecsIdleUnload(60 * time.Second)
	if v.cb.OnAllClosed != nil {
		v.cb.OnAllClosed()
	}
}

func (v *Viewer) cancelIdleRelease() {
	v.idleReleaseMu.Lock()
	if v.idleReleaseTimer != nil {
		v.idleReleaseTimer.Stop()
		v.idleReleaseTimer = nil
	}
	v.idleReleaseMu.Unlock()
}

func (v *Viewer) scheduleIdleRelease() {
	if v.cb.Headless || v.closed.Load() {
		return
	}
	v.idleReleaseMu.Lock()
	if v.idleReleaseTimer != nil {
		v.idleReleaseTimer.Stop()
	}
	v.idleReleaseTimer = time.AfterFunc(120*time.Second, func() {
		if v.cb.Headless || v.closed.Load() {
			return
		}
		mygo.RunOnMain(func() {
			if v.cb.Headless || v.closed.Load() || v.win == nil || v.win.IsDestroyed() || v.winVisible {
				return
			}
			v.idleReleasing.Store(true)
			v.win.Close()
		})
	})
	v.idleReleaseMu.Unlock()
}

// SetSpacePreview installs or uninstalls Explorer Space-bar quick preview hooks.
func (v *Viewer) SetSpacePreview(on bool) {
	v.prefs.SpacePreview = on
	if on {
		v.space.Install()
	} else {
		v.space.Uninstall()
		if v.previewWin != nil {
			pw := v.previewWin
			v.previewWin = nil
			pw.Close()
		}
	}
}

// SpacePreviewActive reports whether Explorer Space preview hooks are currently installed.
func (v *Viewer) SpacePreviewActive() bool {
	return v.space != nil && v.space.IsEnabled()
}

// ToggleQuickPreview toggles the floating preview window for the currently loaded image.
func (v *Viewer) ToggleQuickPreview() {
	if v.cb.Headless {
		return
	}
	if v.previewWin != nil {
		pw := v.previewWin
		v.previewWin = nil
		pw.Close()
		return
	}
	w, h := 720, 540
	if v.srcW > 0 && v.srcH > 0 {
		if float64(v.srcW)/float64(v.srcH) >= float64(w)/float64(h) {
			h = max(240, int(float64(w)*float64(v.srcH)/float64(v.srcW)))
		} else {
			w = max(240, int(float64(h)*float64(v.srcW)/float64(v.srcH)))
		}
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:        i18n.S("PureImage 预览", "PureImage Preview"),
		Width:        w,
		Height:       h,
		Frameless:    true,
		AlwaysOnTop:  true,
		SkipTaskbar:  true,
		CornerRadius: 10,
		Content:      ui.View(v.previewView),
	})
	_ = win.SetIcon(viewerIconPNG)
	win.OnClosed(func() {
		if v.previewWin == win {
			v.previewWin = nil
		}
	})
	v.previewWin = win
	win.ShowInactive()
}

// QuickPreviewPath toggles or shows the floating space-style preview window for path.
func (v *Viewer) QuickPreviewPath(path string) {
	path = strings.TrimSpace(path)
	if v == nil || v.closed.Load() {
		return
	}
	if path == "" || v.space == nil {
		v.ToggleQuickPreview()
		return
	}
	if v.space.active.Load() && v.space.curPath != "" &&
		strings.EqualFold(filepath.Clean(v.space.curPath), filepath.Clean(path)) {
		v.space.Hide()
		return
	}
	v.space.Show(path)
}

func (v *Viewer) previewView(c *ui.Context) {
	c.SetTheme(ui.DarkTheme())
	t := c.Theme()
	if c.Shortcut(0, ui.KeyEscape) {
		v.ToggleQuickPreview()
		return
	}
	ui.Box(c).Fill().Background(ui.Hex("#16181D")).Border(1, ui.RGBA(255, 255, 255, 0.14)).Radius(10).Clip().Children(func() {
		if v.bmp == nil {
			ui.Text(c, tr(v.prefs.Language, "open")).FontSize(14).TextColor(t.TextMuted).Center()
			return
		}
		ui.Image(c, v.bmp).Fit(ui.Contain).Fill()
	})
	title := v.displayLabel()
	if title != "" {
		ui.Overlay(c, func() {
			ui.Box(c).
				Absolute().Left(12).Top(12).
				Padding(6, 10).
				Background(ui.RGBA(18, 20, 26, 0.84)).
				Border(1, ui.RGBA(255, 255, 255, 0.14)).
				Radius(6).
				Children(func() {
					ui.Text(c, title+" · "+fmt.Sprintf("%d×%d", v.srcW, v.srcH)+tr(v.prefs.Language, "previewLevel")).
						FontSize(12).
						TextColor(ui.RGB(243, 244, 246))
				})
		})
	}
}

// ApplySettings synchronizes updated PureImageConfig from the PureUtils host Settings UI.
func (v *Viewer) ApplySettings(next config.PureImageConfig) {
	before := v.prefs
	v.prefs = normalizeViewerPrefs(next)
	v.applyPrefsDiff(before, false)
}

func (v *Viewer) applyPrefsDiff(before config.PureImageConfig, notifyHost bool) {
	if before.Language != v.prefs.Language {
		v.updateInfo()
	}
	if before.Recursive != v.prefs.Recursive || before.Sort != v.prefs.Sort || before.SortDesc != v.prefs.SortDesc {
		if v.dir != "" {
			v.rescan()
		}
	}
	if before.Checkerboard != v.prefs.Checkerboard && !v.prefs.Checkerboard {
		v.releaseChecker()
	}
	if before.SlideshowSeconds != v.prefs.SlideshowSeconds && v.slideshow {
		v.stopSlideshow()
		v.startSlideshow()
	}
	if before.PreloadCount != v.prefs.PreloadCount {
		v.clearPreload()
		v.preloadNext()
	}
	if before.SpacePreview != v.prefs.SpacePreview && !v.cb.Headless {
		v.SetSpacePreview(v.prefs.SpacePreview)
	}
	if notifyHost && v.cb.OnPrefsChange != nil {
		v.cb.OnPrefsChange(v.prefs)
	}
	if v.win != nil {
		v.win.Invalidate()
	}
}

// Shutdown releases hooks, timers, background goroutines, bitmaps, and windows.
func (v *Viewer) Shutdown() {
	if !v.closed.CompareAndSwap(false, true) {
		return
	}
	v.shuttingDown.Store(true)
	v.winVisible = false
	v.cancelIdleRelease()
	v.idleReleasing.Store(false)
	v.cancelPendingShow()
	v.cancelCloakedReveal()
	v.scanSeq.Add(1)
	if v.space != nil {
		v.space.Shutdown()
	}
	v.stopAnimation()
	v.stopSlideshow()
	if v.hudTimer != nil {
		v.hudTimer.Stop()
		v.hudTimer = nil
	}
	v.clearPreload()
	v.releaseChecker()
	if v.previewWin != nil {
		v.previewWin.Close()
		v.previewWin = nil
	}
	if v.win != nil {
		v.win.Close()
		v.win = nil
	}
	UnloadCodecs()
}

func (v *Viewer) releaseChecker() {
	if v.checkerBmp != nil {
		v.checkerBmp.ReleasePixels()
		v.checkerBmp = nil
		v.checkerW, v.checkerH = 0, 0
	}
}

// ---------- directory / navigation ----------

// ScanDir collects image paths in dir using the viewer's current recursive & sort settings.
func (v *Viewer) ScanDir(dir string) []string {
	return scanDirWithOpts(dir, v.prefs.Recursive, v.prefs.Sort, v.prefs.SortDesc)
}

func scanDirWithOpts(dir string, recursive bool, sortMode string, sortDesc bool) []string {
	type fileEntry struct {
		path string
		mod  time.Time
		size int64
	}
	needMeta := sortMode == "modified" || sortMode == "size"
	var files []fileEntry
	addEntry := func(path string, d os.DirEntry) {
		if !IsImagePath(path) {
			return
		}
		entry := fileEntry{path: path}
		if needMeta && d != nil {
			info, err := d.Info()
			if err != nil || info.IsDir() {
				return
			}
			entry.mod = info.ModTime()
			entry.size = info.Size()
		}
		files = append(files, entry)
	}

	if recursive {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			addEntry(path, d)
			return nil
		})
	} else {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if !e.IsDir() {
				addEntry(filepath.Join(dir, e.Name()), e)
			}
		}
	}

	switch sortMode {
	case "modified":
		sort.SliceStable(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	case "size":
		sort.SliceStable(files, func(i, j int) bool { return files[i].size < files[j].size })
	case "random":
		rand.Shuffle(len(files), func(i, j int) { files[i], files[j] = files[j], files[i] })
	default:
		sort.SliceStable(files, func(i, j int) bool {
			return NaturalLess(filepath.Base(files[i].path), filepath.Base(files[j].path))
		})
	}
	if sortDesc && sortMode != "random" {
		for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
			files[i], files[j] = files[j], files[i]
		}
	}

	out := make([]string, len(files))
	for i := range files {
		out[i] = files[i].path
	}
	return out
}

func indexOfCleanPath(items []string, target string) int {
	cleanTarget := filepath.Clean(target)
	for i, p := range items {
		if strings.EqualFold(filepath.Clean(p), cleanTarget) {
			return i
		}
	}
	return -1
}

// OpenPath loads a file or scans a directory and displays the selected image.
func (v *Viewer) OpenPath(path string) {
	v.openStartedAt = time.Now()
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	scanID := v.scanSeq.Add(1)
	v.pendingDirScan = nil
	sameOpen := v.path != "" && strings.EqualFold(filepath.Clean(v.path), filepath.Clean(abs))
	if !sameOpen {
		v.clearStaleVisual()
	}

	// Fast non-blocking path for GUI file opens: avoid synchronous os.Stat, IsAPNGPath,
	// and directory scans on the UI thread before decoding the clicked image.
	if !v.cb.Headless && IsImagePath(abs) {
		v.dir = filepath.Dir(abs)
		v.items = []string{abs}
		v.idx = 0
		v.pendingDirScan = &pendingDirScan{
			scanID:    scanID,
			dir:       v.dir,
			targetAbs: abs,
			recursive: v.prefs.Recursive,
			sortMode:  v.prefs.Sort,
			sortDesc:  v.prefs.SortDesc,
		}
		v.loadCurrent()
		return
	}

	st, err := os.Stat(abs)
	if err != nil {
		v.info = tr(v.prefs.Language, "cannotDecode") + " " + filepath.Base(abs)
		return
	}

	if st.IsDir() {
		v.dir = abs
	} else {
		v.dir = filepath.Dir(abs)
	}

	items := v.ScanDir(v.dir)
	v.items = items
	v.idx = 0
	if !st.IsDir() {
		if found := indexOfCleanPath(items, abs); found >= 0 {
			v.idx = found
		}
	}
	if len(items) == 0 {
		v.path = ""
		v.displayName = ""
		v.bmp = nil
		v.currentImg = nil
		v.baseImg = nil
		v.info = tr(v.prefs.Language, "noImages")
		if v.win != nil {
			v.win.Invalidate()
		}
		return
	}
	v.loadCurrent()
}

func (v *Viewer) startPendingDirScan() {
	p := v.pendingDirScan
	if p == nil || v.cb.Headless || v.closed.Load() {
		v.pendingDirScan = nil
		return
	}
	v.pendingDirScan = nil
	if v.scanSeq.Load() != p.scanID {
		return
	}
	go func() {
		items := scanDirWithOpts(p.dir, p.recursive, p.sortMode, p.sortDesc)
		if v.closed.Load() || v.scanSeq.Load() != p.scanID {
			return
		}
		mygo.RunOnMain(func() {
			v.applyDirScan(p.scanID, p.targetAbs, items)
		})
	}()
}

func (v *Viewer) applyDirScan(scanID int64, targetAbs string, items []string) {
	if v.closed.Load() || v.scanSeq.Load() != scanID {
		return
	}
	found := indexOfCleanPath(items, targetAbs)
	if found < 0 {
		items = append([]string{targetAbs}, items...)
		found = 0
	}
	v.items = items
	v.idx = found
	v.updateInfo()
	v.preloadNext()
	if v.win != nil {
		v.win.Invalidate()
	}
}

func (v *Viewer) rescan() {
	if v.dir == "" {
		return
	}
	v.scanSeq.Add(1)
	v.pendingDirScan = nil
	old := v.path
	items := v.ScanDir(v.dir)
	v.items = items
	v.idx = 0
	if found := indexOfCleanPath(items, old); found >= 0 {
		v.idx = found
	}
	if len(items) == 0 {
		v.path = ""
		v.bmp = nil
		v.currentImg = nil
		v.info = tr(v.prefs.Language, "noImages")
	} else {
		v.loadCurrent()
	}
	if v.win != nil {
		v.win.Invalidate()
	}
}

func (v *Viewer) loadCurrent() {
	if v.idx < 0 || v.idx >= len(v.items) {
		return
	}
	path := v.items[v.idx]
	v.path = path
	v.displayName = filepath.Base(path)
	v.baseImg = nil
	v.stopAnimation()
	v.userRotate = 0
	v.flipH = false
	v.flipV = false
	v.animPaused = false
	v.full = false
	v.fullLoad = false
	v.exif = ExifData{}
	v.sizeBytes = 0
	v.modTime = time.Time{}

	if v.cb.Headless {
		if st, err := os.Stat(path); err == nil {
			v.sizeBytes = st.Size()
			v.modTime = st.ModTime()
		}
		seq := v.seq.Add(1)
		v.loading = true
		v.hudVisible = true
		v.updateInfo()
		if IsAnimatedExt(path) || IsAPNGPath(path) {
			frames, firstImg, delays, sw, sh, ex, alpha, err := decodeAnimationEx(path, animationDim, 0, false, false)
			v.applyAnimation(path, seq, frames, firstImg, delays, sw, sh, ex, alpha, err)
			return
		}
		if e := v.takePreload(path); e != nil {
			v.applyPreview(path, seq, e.bmp, e.raw, e.sw, e.sh, e.ex, e.alpha, nil)
			return
		}
		bmp, raw, sw, sh, ex, alpha, err := decodePreviewEx(path, viewerPreviewDim(), 0, false, false)
		v.applyPreview(path, seq, bmp, raw, sw, sh, ex, alpha, err)
		return
	}

	seq := v.seq.Add(1)
	v.loading = true
	v.hudVisible = true
	v.updateInfo()
	if v.win != nil {
		v.win.SetTitle("PureImage — " + filepath.Base(path))
		v.win.Invalidate()
	}

	if !IsAnimatedExt(path) {
		if e := v.takePreload(path); e != nil {
			if e.sizeBytes > 0 {
				v.sizeBytes = e.sizeBytes
				v.modTime = e.modTime
			}
			v.applyPreview(path, seq, e.bmp, e.raw, e.sw, e.sh, e.ex, e.alpha, nil)
			return
		}
	}

	targetDim := viewerPreviewDim()
	go func() {
		st, statErr := os.Stat(path)
		if statErr != nil || st.IsDir() {
			if statErr == nil {
				statErr = fmt.Errorf("path is directory")
			}
			mygo.RunOnMain(func() {
				v.applyPreviewWithStat(path, seq, 0, time.Time{}, nil, nil, 0, 0, ExifData{}, false, statErr)
			})
			return
		}
		sz, mt := st.Size(), st.ModTime()
		if IsAnimatedExt(path) || IsAPNGPath(path) {
			frames, firstImg, delays, sw, sh, ex, alpha, err := decodeAnimationEx(path, animationDim, 0, false, false)
			if v.closed.Load() {
				for _, f := range frames {
					f.ReleasePixels()
				}
				return
			}
			mygo.RunOnMain(func() {
				v.applyAnimationWithStat(path, seq, sz, mt, frames, firstImg, delays, sw, sh, ex, alpha, err)
			})
			return
		}
		bmp, raw, sw, sh, ex, alpha, err := decodePreviewEx(path, targetDim, 0, false, false)
		if v.closed.Load() {
			if bmp != nil {
				bmp.ReleasePixels()
			}
			return
		}
		mygo.RunOnMain(func() {
			v.applyPreviewWithStat(path, seq, sz, mt, bmp, raw, sw, sh, ex, alpha, err)
		})
	}()
}

func (v *Viewer) applyPreviewWithStat(path string, seq int64, sizeBytes int64, modTime time.Time, bmp *ui.Bitmap, raw image.Image, sw, sh int, ex ExifData, alpha bool, err error) {
	if v.seq.Load() == seq && sizeBytes > 0 {
		v.sizeBytes = sizeBytes
		v.modTime = modTime
	}
	v.applyPreview(path, seq, bmp, raw, sw, sh, ex, alpha, err)
}

func (v *Viewer) applyAnimationWithStat(path string, seq int64, sizeBytes int64, modTime time.Time, frames []*ui.Bitmap, firstImg image.Image, delays []time.Duration, sw, sh int, ex ExifData, alpha bool, err error) {
	if v.seq.Load() == seq && sizeBytes > 0 {
		v.sizeBytes = sizeBytes
		v.modTime = modTime
	}
	v.applyAnimation(path, seq, frames, firstImg, delays, sw, sh, ex, alpha, err)
}

func (v *Viewer) logOpenTiming(path string, sw, sh, pw, ph int) {
	if v.openStartedAt.IsZero() {
		return
	}
	elapsed := time.Since(v.openStartedAt)
	v.openStartedAt = time.Time{}
	logFn := v.cb.LogInfof
	if logFn == nil {
		logFn = v.cb.Logf
	}
	if logFn != nil {
		logFn("pureimage open %s (%dx%d -> %dx%d) took %v", filepath.Base(path), sw, sh, pw, ph, elapsed.Round(time.Millisecond))
	}
}

func (v *Viewer) applyPreview(path string, seq int64, bmp *ui.Bitmap, raw image.Image, sw, sh int, ex ExifData, alpha bool, err error) {
	if v.seq.Load() != seq {
		if bmp != nil {
			bmp.ReleasePixels()
		}
		return
	}
	v.stopAnimation()
	v.loading = false
	if err != nil || bmp == nil {
		if v.bmp != nil {
			v.bmp.ReleasePixels()
			v.bmp = nil
		}
		v.currentImg = nil
		v.info = tr(v.prefs.Language, "cannotDecode") + " " + filepath.Base(path)
		if v.win != nil {
			v.win.Invalidate()
		}
		v.openStartedAt = time.Time{}
		if v.pendingShowSeq == seq {
			v.cancelPendingShow()
			if !v.cb.Headless {
				v.ensureWindow()
			}
		}
		v.startPendingDirScan()
		return
	}
	oldBmp := v.bmp
	v.bmp = bmp
	if oldBmp != nil && oldBmp != bmp {
		oldBmp.ReleasePixels()
	}
	v.currentImg = raw
	v.srcW = sw
	v.srcH = sh
	v.exif = ex
	v.hasAlpha = alpha
	pw, ph := bmp.Size()
	v.previewW = pw
	v.fit = true
	v.zoom = 0
	v.off = ui.Point{}
	v.resetPan()
	v.hudVisible = true
	v.updateInfo()
	if v.win != nil {
		v.win.Invalidate()
	}
	if v.previewWin != nil {
		v.previewWin.Invalidate()
	}
	v.logOpenTiming(path, sw, sh, pw, ph)
	if v.pendingShowSeq == seq {
		v.cancelPendingShow()
		if !v.cb.Headless {
			v.ensureWindow()
		}
	}
	if !v.cb.Headless {
		v.startPendingDirScan()
		v.preloadNext()
	}
}

func (v *Viewer) applyAnimation(path string, seq int64, frames []*ui.Bitmap, firstImg image.Image, delays []time.Duration, sw, sh int, ex ExifData, alpha bool, err error) {
	if v.seq.Load() != seq {
		for _, f := range frames {
			f.ReleasePixels()
		}
		return
	}
	v.stopAnimation()
	v.loading = false
	if err != nil || len(frames) == 0 {
		if v.bmp != nil {
			v.bmp.ReleasePixels()
			v.bmp = nil
		}
		v.currentImg = nil
		v.info = tr(v.prefs.Language, "cannotDecode") + " " + filepath.Base(path)
		if v.win != nil {
			v.win.Invalidate()
		}
		v.openStartedAt = time.Time{}
		if v.pendingShowSeq == seq {
			v.cancelPendingShow()
			if !v.cb.Headless {
				v.ensureWindow()
			}
		}
		v.startPendingDirScan()
		return
	}
	oldBmp := v.bmp
	v.animFrames = frames
	v.animDelays = delays
	v.animIdx = 0
	v.bmp = frames[0]
	if oldBmp != nil && oldBmp != frames[0] {
		oldBmp.ReleasePixels()
	}
	v.currentImg = firstImg
	v.srcW = sw
	v.srcH = sh
	v.exif = ex
	v.hasAlpha = alpha
	pw, ph := frames[0].Size()
	v.previewW = pw
	v.fit = true
	v.zoom = 0
	v.off = ui.Point{}
	v.resetPan()
	v.hudVisible = true
	if !v.cb.Headless {
		v.startAnimation()
	} else if len(frames) > 1 {
		v.animPlaying = true
	}
	v.updateInfo()
	if v.win != nil {
		v.win.Invalidate()
	}
	if v.previewWin != nil {
		v.previewWin.Invalidate()
	}
	v.logOpenTiming(path, sw, sh, pw, ph)
	if v.pendingShowSeq == seq {
		v.cancelPendingShow()
		if !v.cb.Headless {
			v.ensureWindow()
		}
	}
	if !v.cb.Headless {
		v.startPendingDirScan()
	}
}

func (v *Viewer) stopAnimation() {
	if v.animStop != nil {
		close(v.animStop)
		v.animStop = nil
	}
	for _, f := range v.animFrames {
		f.ReleasePixels()
	}
	if len(v.animFrames) > 0 {
		v.bmp = nil
	}
	v.animFrames = nil
	v.animDelays = nil
	v.animIdx = 0
	v.animPlaying = false
}

func (v *Viewer) startAnimation() {
	if len(v.animFrames) < 2 || v.cb.Headless {
		return
	}
	stop := make(chan struct{})
	v.animStop = stop
	frames := v.animFrames
	delays := v.animDelays
	v.animPlaying = true
	go func() {
		for {
			d := 100 * time.Millisecond
			if len(delays) > 0 {
				d = delays[v.animIdx%len(delays)]
				if d <= 0 {
					d = 100 * time.Millisecond
				}
			}
			select {
			case <-stop:
				return
			case <-time.After(d):
			}
			if v.closed.Load() {
				return
			}
			mygo.RunOnMain(func() {
				if v.animStop != stop {
					return
				}
				v.animIdx = (v.animIdx + 1) % len(frames)
				v.bmp = frames[v.animIdx]
				if v.win != nil {
					v.win.Invalidate()
				}
			})
		}
	}()
}

func (v *Viewer) preloadNext() {
	n := v.prefs.PreloadCount
	if n <= 0 || len(v.items) <= 1 || v.cb.Headless {
		return
	}
	base := v.idx
	path := v.path
	seq := v.seq.Load()
	seen := map[string]bool{path: true}
	var targets []string
	for i := 1; i <= n; i++ {
		p := v.items[(base+i)%len(v.items)]
		if seen[p] || IsAnimatedExt(p) {
			continue
		}
		seen[p] = true
		v.preloadMu.Lock()
		_, exists := v.preload[p]
		v.preloadMu.Unlock()
		if !exists {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		return
	}
	targetDim := viewerPreviewDim()
	go func() {
		time.Sleep(150 * time.Millisecond)
		for _, p := range targets {
			if v.closed.Load() || v.seq.Load() != seq {
				return
			}
			var sz int64
			var mt time.Time
			if st, statErr := os.Stat(p); statErr == nil {
				sz, mt = st.Size(), st.ModTime()
			}
			bmp, raw, sw, sh, ex, alpha, err := DecodePreview(p, targetDim, 0, false)
			if err != nil || bmp == nil {
				continue
			}
			v.preloadMu.Lock()
			if v.closed.Load() {
				v.preloadMu.Unlock()
				bmp.ReleasePixels()
				return
			}
			if v.preload == nil {
				v.preload = map[string]preloadEntry{}
			}
			if _, ok := v.preload[p]; ok {
				v.preloadMu.Unlock()
				bmp.ReleasePixels()
				continue
			}
			v.preload[p] = preloadEntry{bmp: bmp, raw: raw, sw: sw, sh: sh, ex: ex, alpha: alpha, sizeBytes: sz, modTime: mt}
			for len(v.preload) > v.prefs.PreloadCount {
				for k, e := range v.preload {
					if k == p {
						continue
					}
					delete(v.preload, k)
					e.bmp.ReleasePixels()
					break
				}
			}
			v.preloadMu.Unlock()
		}
	}()
}

func (v *Viewer) takePreload(path string) *preloadEntry {
	v.preloadMu.Lock()
	defer v.preloadMu.Unlock()
	if v.preload == nil {
		return nil
	}
	e, ok := v.preload[path]
	if !ok {
		return nil
	}
	delete(v.preload, path)
	return &e
}

func (v *Viewer) clearPreload() {
	v.preloadMu.Lock()
	defer v.preloadMu.Unlock()
	for k, e := range v.preload {
		e.bmp.ReleasePixels()
		delete(v.preload, k)
	}
}

func (v *Viewer) prev() {
	v.startPendingDirScan()
	if len(v.items) == 0 {
		return
	}
	v.idx = (v.idx - 1 + len(v.items)) % len(v.items)
	v.loadCurrent()
	v.showHUD()
}

func (v *Viewer) next() {
	v.startPendingDirScan()
	if len(v.items) == 0 {
		return
	}
	v.idx = (v.idx + 1) % len(v.items)
	v.loadCurrent()
	v.showHUD()
}

func (v *Viewer) maybeLoadFull(z float32) {
	if v.cb.Headless || v.path == "" || v.animPlaying || v.bmp == nil || v.full || v.fullLoad || v.srcW <= 0 || v.srcH <= 0 {
		return
	}
	if v.previewW >= v.srcW {
		v.full = true
		return
	}
	if z <= 1.25 && v.fit {
		return
	}
	v.fullLoad = true
	path := v.path
	seq := v.seq.Load()
	rot := v.userRotate
	flip := v.flipH
	flipV := v.flipV
	go func() {
		bmp, raw, sw, sh, ex, alpha, err := decodeFullEx(path, rot, flip, flipV)
		if v.closed.Load() {
			if bmp != nil {
				bmp.ReleasePixels()
			}
			return
		}
		mygo.RunOnMain(func() {
			if v.seq.Load() != seq || v.path != path {
				if bmp != nil {
					bmp.ReleasePixels()
				}
				return
			}
			v.fullLoad = false
			if err != nil || bmp == nil {
				return
			}
			old := v.bmp
			v.bmp = bmp
			v.currentImg = raw
			v.srcW = sw
			v.srcH = sh
			v.exif = ex
			v.hasAlpha = alpha
			v.previewW = sw
			v.full = true
			if old != nil && old != bmp {
				old.ReleasePixels()
			}
			v.updateInfo()
			if v.win != nil {
				v.win.Invalidate()
			}
			if v.previewWin != nil {
				v.previewWin.Invalidate()
			}
		})
	}()
}

// ---------- view transform ----------

func (v *Viewer) displayDims() (int, int) {
	return v.srcW, v.srcH
}

func (v *Viewer) fitScale() float32 {
	if v.srcW <= 0 || v.srcH <= 0 || v.viewW <= 0 || v.viewH <= 0 {
		return 1
	}
	dw, dh := v.displayDims()
	s := v.viewW / float32(dw)
	if h := v.viewH / float32(dh); h < s {
		s = h
	}
	return s
}

func (v *Viewer) currentZoom() float32 {
	if v.fit || v.zoom <= 0 {
		return v.fitScale()
	}
	return v.zoom
}

func (v *Viewer) resetPan() {
	v.panning = false
	v.panMoved = false
}

func (v *Viewer) fitView() {
	v.fit = true
	v.zoom = 0
	v.off = ui.Point{}
	v.resetPan()
	v.showHUD()
}

func (v *Viewer) actual() {
	v.fit = false
	v.zoom = 1
	v.off = ui.Point{}
	v.resetPan()
	v.showHUD()
}

const (
	viewerZoomStep          = float32(1.10)
	viewerZoomSnapTolerance = float32(0.04)
	viewerFitSnapRatio      = float32(0.035)
)

func (v *Viewer) zoomBy(f float32) {
	v.zoomAt(v.viewW/2, v.viewH/2, f)
}

func snapViewerZoom(old, nz float32) float32 {
	if (old > 1.0 && nz <= 1.0) || (old < 1.0 && nz >= 1.0) || float32(math.Abs(float64(nz-1.0))) <= viewerZoomSnapTolerance {
		return 1.0
	}
	return nz
}

func (v *Viewer) clampZoomOffset(z float32, zoomingOut bool) {
	if v.srcW <= 0 || v.srcH <= 0 || v.viewW <= 0 || v.viewH <= 0 {
		return
	}
	dw, dh := v.displayDims()
	scaledW, scaledH := float32(dw)*z, float32(dh)*z
	if scaledW <= v.viewW {
		if zoomingOut {
			v.off.X = 0
		}
	} else {
		maxX := (scaledW - v.viewW) / 2
		v.off.X = max(-maxX, min(maxX, v.off.X))
	}
	if scaledH <= v.viewH {
		if zoomingOut {
			v.off.Y = 0
		}
	} else {
		maxY := (scaledH - v.viewH) / 2
		v.off.Y = max(-maxY, min(maxY, v.off.Y))
	}
}

func (v *Viewer) clampDragOffset(z float32) {
	if v.srcW <= 0 || v.srcH <= 0 || v.viewW <= 0 || v.viewH <= 0 {
		return
	}
	dw, dh := v.displayDims()
	scaledW, scaledH := float32(dw)*z, float32(dh)*z
	const minVisible = float32(48)
	var maxX, maxY float32
	if scaledW <= v.viewW {
		maxX = max(0, (v.viewW+scaledW)/2-min(minVisible, scaledW))
	} else {
		maxX = (scaledW - v.viewW) / 2
	}
	if scaledH <= v.viewH {
		maxY = max(0, (v.viewH+scaledH)/2-min(minVisible, scaledH))
	} else {
		maxY = (scaledH - v.viewH) / 2
	}
	v.off.X = max(-maxX, min(maxX, v.off.X))
	v.off.Y = max(-maxY, min(maxY, v.off.Y))
}

func (v *Viewer) zoomAt(x, y, f float32) {
	if v.bmp == nil || v.srcW <= 0 || v.srcH <= 0 || f <= 0 {
		return
	}
	old := v.currentZoom()
	if old <= 0 {
		return
	}
	nz := max(0.05, min(32, old*f))
	if nz == old {
		return
	}
	fit := v.fitScale()
	nz = snapViewerZoom(old, nz)
	// One-shot snap back to fitView() when crossing or landing near fitScale()
	// (distinct from 100%), restoring adaptive resizing and exact centering.
	if fit > 0.05 && float32(math.Abs(float64(fit-1.0))) > viewerZoomSnapTolerance &&
		((old > fit && nz <= fit) || (old < fit && nz >= fit) || float32(math.Abs(float64(nz-fit)))/fit <= viewerFitSnapRatio) {
		v.fitView()
		return
	}
	cx := v.viewW/2 + v.off.X
	cy := v.viewH/2 + v.off.Y
	px := (x - cx) / old
	py := (y - cy) / old
	v.fit = false
	v.zoom = nz
	v.off.X = x - px*nz - v.viewW/2
	v.off.Y = y - py*nz - v.viewH/2
	v.clampZoomOffset(nz, nz < old)
	v.showHUD()
}

func (v *Viewer) toggleDoubleClickZoom(x, y float32) {
	if v.bmp == nil || v.srcW <= 0 || v.srcH <= 0 {
		return
	}
	if !v.fit {
		v.fitView()
		return
	}
	fit := v.fitScale()
	if fit <= 0 {
		return
	}
	target := float32(1.0)
	if math.Abs(float64(fit-1.0)) < 0.08 {
		target = 2.0
	}
	v.zoomAt(x, y, target/fit)
}

func (v *Viewer) handleWheelEvent(x, y float32, ev ui.InputEvent) bool {
	if v.bmp == nil || v.settingsOpen || v.sortOpen {
		return false
	}
	switch ev.Kind {
	case ui.InputZoom:
		if ev.Scale <= 0 || ev.Scale == 1 {
			return false
		}
		v.lastPointer = ui.Point{X: x, Y: y}
		v.pointerKnown = true
		v.zoomAt(x, y, ev.Scale)
		return true
	case ui.InputScroll:
		if ev.DY == 0 {
			return false
		}
		notch := wheelNotchDIPs()
		if notch <= 0 {
			notch = 99
		}
		notches := -ev.DY / notch
		if notches > 8 {
			notches = 8
		} else if notches < -8 {
			notches = -8
		}
		v.lastPointer = ui.Point{X: x, Y: y}
		v.pointerKnown = true
		ctrl := ev.Mods&(ui.Ctrl|ui.Cmd) != 0
		if v.prefs.WheelZoom || ctrl {
			factor := float32(math.Pow(float64(viewerZoomStep), float64(notches)))
			v.zoomAt(x, y, factor)
			return true
		}
		v.resetPan()
		if !ev.Precise {
			v.wheelNavAccum = 0
			if ev.DY < 0 {
				v.prev()
			} else {
				v.next()
			}
			return true
		}
		now := ev.Time
		if now.IsZero() {
			now = time.Now()
		}
		if now.Sub(v.wheelNavAt) > 400*time.Millisecond ||
			(v.wheelNavAccum > 0 && notches < 0) ||
			(v.wheelNavAccum < 0 && notches > 0) {
			v.wheelNavAccum = 0
		}
		v.wheelNavAt = now
		v.wheelNavAccum += notches
		if v.wheelNavAccum >= 1 {
			v.prev()
			v.wheelNavAccum = 0
		} else if v.wheelNavAccum <= -1 {
			v.next()
			v.wheelNavAccum = 0
		}
		return true
	}
	return false
}

func (v *Viewer) handleCanvasInput(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputScroll, ui.InputZoom:
		return v.handleWheelEvent(ev.X, ev.Y, ev)
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		if v.settingsOpen || v.sortOpen {
			v.closeMenus()
			return true
		}
		if v.bmp == nil {
			return false
		}
		if ev.Clicks >= 2 {
			v.resetPan()
			v.toggleDoubleClickZoom(ev.X, ev.Y)
			return true
		}
		v.panning = true
		v.panMoved = false
		v.panStartPointer = ui.Point{X: ev.X, Y: ev.Y}
		v.panStartOff = v.off
		v.panStartZoom = v.currentZoom()
		return true
	case ui.InputPointerMove:
		if !v.panning {
			return false
		}
		dx, dy := ev.X-v.panStartPointer.X, ev.Y-v.panStartPointer.Y
		if !v.panMoved && (math.Abs(float64(dx)) > 2 || math.Abs(float64(dy)) > 2) {
			v.panMoved = true
			v.fit = false
			v.zoom = v.panStartZoom
		}
		if v.panMoved {
			v.off = ui.Point{X: v.panStartOff.X + dx, Y: v.panStartOff.Y + dy}
			v.clampDragOffset(v.currentZoom())
		}
		return true
	case ui.InputPointerUp:
		if ev.Button == 0 && v.panning {
			v.resetPan()
			return true
		}
		return false
	}
	return false
}

func (v *Viewer) handleToolbarInput(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputScroll && ev.Kind != ui.InputZoom {
		return false
	}
	x, y := v.viewW/2, v.viewH/2
	if v.toolbarRect.W > 0 {
		x = v.toolbarRect.X + ev.X
		y = v.toolbarRect.Y + ev.Y
	}
	return v.handleWheelEvent(x, y, ev)
}

func (v *Viewer) rotate() {
	v.userRotate = (v.userRotate + 90) % 360
	v.fit = true
	v.zoom = 0
	v.off = ui.Point{}
	v.resetPan()
	v.reloadTransformed()
	v.showHUD()
}

func (v *Viewer) flip() {
	v.flipH = !v.flipH
	v.fit = true
	v.zoom = 0
	v.off = ui.Point{}
	v.resetPan()
	v.reloadTransformed()
	v.showHUD()
}

func (v *Viewer) reloadTransformed() {
	if v.path == "" {
		if v.baseImg == nil {
			return
		}
		img := TransformImageEx(v.baseImg, 1, v.userRotate, v.flipH, v.flipV)
		b := img.Bounds()
		v.currentImg = img
		v.bmp = ui.NewBitmap(img)
		v.srcW, v.srcH = b.Dx(), b.Dy()
		v.previewW = v.srcW
		v.updateInfo()
		if v.win != nil {
			v.win.Invalidate()
		}
		return
	}
	seq := v.seq.Add(1)
	v.loading = true
	v.full = false
	v.fullLoad = false
	v.updateInfo()
	path := v.path
	rot := v.userRotate
	flip := v.flipH
	flipV := v.flipV
	if v.cb.Headless {
		if IsAnimatedExt(path) || IsAPNGPath(path) {
			v.stopAnimation()
			frames, firstImg, delays, sw, sh, ex, alpha, err := decodeAnimationEx(path, animationDim, rot, flip, flipV)
			v.applyAnimation(path, seq, frames, firstImg, delays, sw, sh, ex, alpha, err)
			return
		}
		bmp, raw, sw, sh, ex, alpha, err := decodePreviewEx(path, viewerPreviewDim(), rot, flip, flipV)
		v.applyPreview(path, seq, bmp, raw, sw, sh, ex, alpha, err)
		return
	}
	targetDim := viewerPreviewDim()
	go func() {
		if IsAnimatedExt(path) || IsAPNGPath(path) {
			frames, firstImg, delays, sw, sh, ex, alpha, err := decodeAnimationEx(path, animationDim, rot, flip, flipV)
			mygo.RunOnMain(func() {
				v.applyAnimation(path, seq, frames, firstImg, delays, sw, sh, ex, alpha, err)
			})
			return
		}
		bmp, raw, sw, sh, ex, alpha, err := decodePreviewEx(path, targetDim, rot, flip, flipV)
		mygo.RunOnMain(func() {
			v.applyPreview(path, seq, bmp, raw, sw, sh, ex, alpha, err)
		})
	}()
}

func (v *Viewer) toggleFullscreen() {
	v.fullscreen = !v.fullscreen
	if v.win != nil {
		v.win.SetFullScreen(v.fullscreen)
	}
	v.showHUD()
}

func (v *Viewer) stopSlideshow() {
	v.slideshow = false
	if v.slideStop != nil {
		close(v.slideStop)
		v.slideStop = nil
	}
}

func (v *Viewer) startSlideshow() {
	if v.slideshow {
		return
	}
	v.slideshow = true
	if v.cb.Headless {
		return
	}
	stop := make(chan struct{})
	v.slideStop = stop
	interval := time.Duration(v.prefs.SlideshowSeconds) * time.Second
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if v.closed.Load() {
					return
				}
				mygo.RunOnMain(func() {
					if v.slideshow {
						v.next()
					}
				})
			}
		}
	}()
}

func (v *Viewer) toggleSlideshow() {
	if v.slideshow {
		v.stopSlideshow()
		return
	}
	v.startSlideshow()
	v.showHUD()
}

func (v *Viewer) displayLabel() string {
	if v.path != "" {
		return filepath.Base(v.path)
	}
	return v.displayName
}

func (v *Viewer) updateInfo() {
	lang := v.prefs.Language
	if v.path == "" && v.currentImg == nil {
		if v.info == "" {
			v.info = tr(lang, "open")
		}
		return
	}
	z := int(v.currentZoom()*100 + 0.5)
	if v.path == "" {
		v.info = fmt.Sprintf("%s · %d×%d · %d%%", v.displayLabel(), v.srcW, v.srcH, z)
		return
	}
	idx := fmt.Sprintf("%d/%d", v.idx+1, len(v.items))
	v.info = fmt.Sprintf("%s · %s · %d×%d · %s · %d%%",
		filepath.Base(v.path), idx, v.srcW, v.srcH, FormatBytes(v.sizeBytes), z)
	if v.animPlaying {
		v.info += " · " + tr(lang, "animation")
	}
}

func (v *Viewer) detailsLines() []string {
	lang := v.prefs.Language
	if v.path == "" && v.currentImg == nil {
		return nil
	}
	if v.path == "" {
		return []string{fmt.Sprintf("%s · %d×%d", v.displayLabel(), v.srcW, v.srcH)}
	}
	lines := []string{
		fmt.Sprintf("%d×%d · %s · %s %s",
			v.srcW, v.srcH, FormatBytes(v.sizeBytes), tr(lang, "modified"), v.modTime.Format("2006-01-02 15:04")),
	}
	if c := v.exif.Camera(); c != "" {
		lines = append(lines, fmt.Sprintf("%s: %s", tr(lang, "camera"), c))
	}
	if v.exif.Taken != "" {
		lines = append(lines, fmt.Sprintf("%s: %s", tr(lang, "taken"), v.exif.Taken))
	} else if v.exif.DateTime != "" {
		lines = append(lines, fmt.Sprintf("%s: %s", tr(lang, "taken"), v.exif.DateTime))
	}
	if e := v.exif.ExposureText(); e != "" {
		lines = append(lines, fmt.Sprintf("%s: %s", tr(lang, "exposure"), e))
	}
	return lines
}

// ---------- UI ----------

// View renders the FreeImage viewer UI inside c. Exported for testing and embedding.
func (v *Viewer) View(c *ui.Context) {
	if v.closed.Load() {
		return
	}
	c.SetTheme(ui.DarkTheme())
	v.viewW, v.viewH = c.Size()

	v.frameCursorOK = false
	v.frameMouseDown = false
	if !v.cb.Headless && v.win != nil {
		if x, y, ok := cursorClient(v.win.NativeHandle()); ok {
			v.frameCursor = ui.Point{X: x, Y: y}
			v.frameCursorOK = true
			v.frameMouseDown = mouseDown()
		}
	}

	v.handleKeys(c)

	if (v.settingsOpen || v.sortOpen) && !v.cb.Headless && v.win != nil && v.frameMouseDown && time.Since(v.menuOpenedAt) > 150*time.Millisecond {
		if v.frameCursorOK && !v.menuContains(v.frameCursor.X, v.frameCursor.Y) {
			v.closeMenus()
		}
	}

	if v.bmp != nil {
		z := v.currentZoom()
		v.maybeLoadFull(z)
		v.updateInfo()
	}

	root := ui.Box(c.Key("viewer-root")).Fill().Background(ui.Hex("#16181D")).Center().Clip().
		ContextMenu(v.buildContextMenu).
		HandleInput(v.handleCanvasInput)
	if v.panning && v.panMoved {
		root = root.Cursor(ui.CursorGrabbing)
	}
	if v.bmp != nil && v.prefs.Checkerboard && v.hasAlpha {
		root = root.Draw(func(p *ui.Painter, r ui.Rect) {
			dw, dh := v.displayDims()
			z := v.currentZoom()
			iw, ih := float32(dw)*z, float32(dh)*z
			x0 := (r.W-iw)/2 + v.off.X
			y0 := (r.H-ih)/2 + v.off.Y
			w, h := int(iw), int(ih)
			if w <= 0 || h <= 0 {
				return
			}
			cw, ch := min(w, int(v.viewW)), min(h, int(v.viewH))
			if cw <= 0 || ch <= 0 {
				return
			}
			if v.checkerBmp == nil || v.checkerW != cw || v.checkerH != ch {
				if v.checkerBmp != nil {
					v.checkerBmp.ReleasePixels()
				}
				v.checkerBmp = checkerBitmap(cw, ch)
				v.checkerW, v.checkerH = cw, ch
			}
			p.Image(v.checkerBmp, ui.Rect{X: x0, Y: y0, W: iw, H: ih}, ui.FillBox)
		})
	}
	root.Children(func() {
		if v.bmp == nil {
			if v.loading {
				v.drawLoading(c)
			} else {
				v.drawEmpty(c)
			}
			return
		}
		v.drawImage(c, v.currentZoom())
	})

	if x, y, ok := root.PointerPosition(); ok {
		if !v.pointerKnown || math.Abs(float64(x-v.lastPointer.X)) > 2 || math.Abs(float64(y-v.lastPointer.Y)) > 2 {
			if !v.hudVisible {
				v.showHUD()
			} else if time.Since(v.lastActivity) >= 250*time.Millisecond {
				v.lastActivity = time.Now()
				v.resetHUDTimer()
			}
		}
		v.lastPointer = ui.Point{X: x, Y: y}
		v.pointerKnown = true
	}

	if v.bmp != nil && v.hudVisible && !v.settingsOpen && !v.sortOpen {
		v.drawHUD(c)
		v.drawToolbar(c)
	}
	if v.settingsOpen {
		v.drawSettings(c)
	}
	if v.sortOpen {
		v.drawSort(c)
	}
	v.drawToast(c)
	if !v.cb.Headless && v.revealPending {
		v.revealPending = false
		gen := v.revealGen
		// Dispatch off-thread so finishCloakedReveal runs strictly after WM_PAINT finishes presenting this frame.
		go func() {
			if v.closed.Load() {
				return
			}
			mygo.RunOnMain(func() {
				v.finishCloakedReveal(gen)
			})
		}()
	}
}

func checkerBitmap(w, h int) *ui.Bitmap {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return ui.NewBitmap(img)
	}
	const cell = 20
	stride := w * 4
	evenRow := make([]byte, stride)
	oddRow := make([]byte, stride)
	for x := 0; x < w; x++ {
		on := (x/cell)%2 == 0
		evV, odV := uint8(44), uint8(34)
		if on {
			evV, odV = 34, 44
		}
		o := x * 4
		evenRow[o], evenRow[o+1], evenRow[o+2], evenRow[o+3] = evV, evV, evV, 255
		oddRow[o], oddRow[o+1], oddRow[o+2], oddRow[o+3] = odV, odV, odV, 255
	}
	for y := 0; y < h; y++ {
		src := evenRow
		if (y/cell)%2 != 0 {
			src = oddRow
		}
		copy(img.Pix[y*img.Stride:y*img.Stride+stride], src)
	}
	return ui.NewBitmap(img)
}

func (v *Viewer) drawImage(c *ui.Context, z float32) {
	iw, ih := float32(v.srcW)*z, float32(v.srcH)*z
	ui.Image(c, v.bmp).
		Absolute().
		Left((v.viewW-iw)/2 + v.off.X).
		Top((v.viewH-ih)/2 + v.off.Y).
		Size(iw, ih).
		PassThrough()
}

func (v *Viewer) drawLoading(c *ui.Context) {
	label := i18n.S("正在加载...", "Loading...")
	if name := v.displayLabel(); name != "" {
		label = name + " · " + label
	}
	ui.Column(c).Fill().Center().Children(func() {
		ui.Text(c, label).FontSize(13).TextColor(ui.RGB(156, 163, 175))
	})
}

func (v *Viewer) drawEmpty(c *ui.Context) {
	lang := v.prefs.Language
	ui.Column(c).Fill().Center().Gap(12).Children(func() {
		ui.Box(c).Size(56, 56).Radius(28).
			Background(ui.RGBA(59, 130, 246, 0.16)).
			Border(1, ui.RGBA(96, 165, 250, 0.42)).
			Center().Children(func() {
			ui.Icon(c, iconOpenFile).Size(26, 26).TextColor(ui.Hex("#60A5FA"))
		})
		ui.Text(c, "PureImage").FontSize(30).FontWeight(700).TextColor(ui.Hex("#F3F4F6"))
		ui.Text(c, tr(lang, "emptyHint")).FontSize(13).TextColor(ui.Hex("#8B92A5"))
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			v.emptyButton(c, "emptyOpen", iconOpenFile, tr(lang, "open"), v.openDialog)
			v.emptyIconButton(c, "emptyFolder", iconFolder, tr(lang, "openFolder"), v.openFolderDialog)
			v.emptyIconButton(c, "emptySettings", iconSettings, tr(lang, "settings"), func() {
				v.settingsOpen = true
				v.menuOpenedAt = time.Now()
				v.menuSub = ""
			})
		})
		ui.Text(c, tr(lang, "shortcutHint")).FontSize(11).TextColor(ui.Hex("#6B7280"))
	})
}

func (v *Viewer) emptyButton(c *ui.Context, key string, icon *ui.SVG, label string, fn func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Height(32).
		Padding(0, 14).
		Gap(6).
		Radius(8).
		AlignItems(ui.Center).
		Background(ui.Hex("#1E222B")).
		Label(label)
	if v.elemHovered(btn) {
		btn.Background(ui.Hex("#282D39"))
	}
	if v.elemPressed(btn, v.elemHovered(btn)) {
		btn.Background(ui.Hex("#323846"))
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(14, 14).TextColor(ui.Hex("#F3F4F6"))
		}
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(ui.Hex("#F3F4F6"))
	})
	if btn.Clicked() {
		fn()
	}
}

func (v *Viewer) emptyIconButton(c *ui.Context, key string, icon *ui.SVG, label string, fn func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Size(32, 32).
		Radius(8).
		Center().
		Background(ui.Hex("#1E222B")).
		Label(label).
		Tooltip(label)
	if v.elemHovered(btn) {
		btn.Background(ui.Hex("#282D39"))
	}
	if v.elemPressed(btn, v.elemHovered(btn)) {
		btn.Background(ui.Hex("#323846"))
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(ui.Hex("#F3F4F6"))
	})
	if btn.Clicked() {
		fn()
	}
}

func (v *Viewer) drawHUD(c *ui.Context) {
	ui.Overlay(c, func() {
		ui.Box(c).
			Absolute().Left(12).Top(12).
			Padding(6, 10).
			Material(pureui.HudGlass(ui.RGBA(18, 20, 26, 0.84))).
			Border(1, ui.RGBA(255, 255, 255, 0.14)).
			Radius(6).
			IgnoreInput(true).
			Children(func() {
				ui.Text(c, v.info).FontSize(12).TextColor(ui.RGB(245, 247, 250))
			})
		if v.prefs.ShowDetails {
			lines := v.detailsLines()
			if len(lines) > 0 {
				ui.Column(c).
					Absolute().Left(12).Top(46).
					Padding(8, 10).
					MaxWidth(480).
					Material(pureui.HudGlass(ui.RGBA(18, 20, 26, 0.84))).
					Border(1, ui.RGBA(255, 255, 255, 0.14)).
					Radius(6).
					Gap(2).
					IgnoreInput(true).
					Children(func() {
						for _, line := range lines {
							ui.Text(c, line).
								FontSize(12).
								LineHeight(1.45).
								TextColor(ui.RGB(196, 201, 212))
						}
					})
			}
		}
	})
}

func (v *Viewer) pointerIn(btn ui.Element) bool {
	if !v.frameCursorOK || v.cb.Headless {
		return false
	}
	r := btn.Bounds()
	return v.frameCursor.X >= r.X && v.frameCursor.X <= r.X+r.W &&
		v.frameCursor.Y >= r.Y && v.frameCursor.Y <= r.Y+r.H
}

func (v *Viewer) elemHovered(btn ui.Element) bool {
	return btn.Hovered() || v.pointerIn(btn)
}

func (v *Viewer) elemPressed(btn ui.Element, hovered bool) bool {
	if v.cb.Headless {
		return btn.Pressed()
	}
	return btn.Pressed() || (hovered && v.frameMouseDown)
}

func (v *Viewer) toolButton(c *ui.Context, key string, icon *ui.SVG, tip string, active, disabled bool, fn func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).
		Size(28, 28).
		Radius(7).
		Center().
		Label(tip).
		Tooltip(tip).
		Disabled(disabled)
	fg := ui.RGB(245, 247, 250)
	bg := ui.Transparent
	switch {
	case disabled:
		fg = ui.RGBA(168, 176, 192, 0.45)
	case active:
		bg = ui.Hex("#3B82F6")
		fg = ui.Hex("#FFFFFF")
	default:
		hovered := v.elemHovered(btn)
		if v.elemPressed(btn, hovered) {
			bg = ui.RGBA(255, 255, 255, 0.18)
		} else if hovered {
			bg = ui.RGBA(255, 255, 255, 0.12)
		}
	}
	btn.Background(bg)
	btn.Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(fg)
	})
	if !disabled && btn.Clicked() {
		v.showHUD()
		fn()
	}
	return btn
}

func (v *Viewer) toolbarSep(c *ui.Context) {
	ui.Box(c).Width(1).Height(18).Margin(4, 2).Background(ui.RGBA(255, 255, 255, 0.16))
}

func (v *Viewer) drawToolbar(c *ui.Context) {
	lang := v.prefs.Language
	hasFile := v.path != ""
	ui.Overlay(c, func() {
		ui.Row(c).
			Absolute().Bottom(20).Left(0).Right(0).
			Justify(ui.Center).
			PassThrough().
			Children(func() {
				tbRow := ui.Row(c).
					Padding(6).
					Material(pureui.HudGlass(ui.RGBA(18, 20, 26, 0.86))).
					Radius(12).
					Border(1, ui.RGBA(255, 255, 255, 0.14)).
					Gap(2).
					AlignItems(ui.Center).
					HandleInput(v.handleToolbarInput)
				if !pureui.UseReducedEffects() {
					tbRow.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.40))
				}
				tbRow.Children(func() {
						v.toolButton(c, "prev", iconPrev, tr(lang, "prev"), false, len(v.items) < 2, v.prev)
						v.toolButton(c, "next", iconNext, tr(lang, "next"), false, len(v.items) < 2, v.next)
						v.toolbarSep(c)
						v.toolButton(c, "rotate", iconRotate, tr(lang, "rotate"), false, false, v.rotate)
						v.toolButton(c, "flip", iconFlip, tr(lang, "flip"), false, false, v.flip)
						v.toolButton(c, "fit", iconFit, tr(lang, "fit"), v.fit, false, v.fitView)
						v.toolButton(c, "zoomOut", iconZoomOut, tr(lang, "zoomOut"), false, false, func() {
							v.zoomBy(1 / viewerZoomStep)
						})
						v.toolButton(c, "zoomIn", iconZoomIn, tr(lang, "zoomIn"), false, false, func() {
							v.zoomBy(viewerZoomStep)
						})
						playIcon := iconPlay
						if v.slideshow {
							playIcon = iconPause
						}
						v.toolButton(c, "slideshow", playIcon, tr(lang, "slideshow"), v.slideshow, len(v.items) < 2, v.toggleSlideshow)
						v.toolButton(c, "details", iconInfo, tr(lang, "details"), v.prefs.ShowDetails, false, func() {
							before := v.prefs
							v.prefs.ShowDetails = !v.prefs.ShowDetails
							v.applyPrefsDiff(before, true)
						})
						if v.canPin() {
							v.toolButton(c, "pin", iconPin, tr(lang, "pinToScreen"), false, false, v.pinCurrent)
						}
						if v.canOCR() {
							v.toolButton(c, "ocr", pureui.IconScanText, tr(lang, "extractText"), false, false, v.ocrCurrent)
						}
						v.toolButton(c, "delete", iconTrash, tr(lang, "delete"), false, !hasFile, v.deleteCurrent)
						v.toolbarSep(c)
						v.toolButton(c, "openFile", iconOpenFile, tr(lang, "open"), false, false, v.openDialog)
						v.toolButton(c, "openFolder", iconFolder, tr(lang, "openFolder"), false, false, v.openFolderDialog)
						sortBtn := v.toolButton(c, "sort", iconSort, tr(lang, "sort"), v.sortOpen, false, func() {
							v.sortOpen = !v.sortOpen
							v.settingsOpen = false
							v.menuSub = ""
							if v.sortOpen {
								v.menuOpenedAt = time.Now()
							}
						})
						v.sortAnchor = sortBtn.Bounds()
						settingsBtn := v.toolButton(c, "settings", iconSettings, tr(lang, "settings"), v.settingsOpen, false, func() {
							v.settingsOpen = !v.settingsOpen
							v.sortOpen = false
							v.menuSub = ""
							if v.settingsOpen {
								v.menuOpenedAt = time.Now()
							}
						})
						v.settingsAnchor = settingsBtn.Bounds()
					})
				v.toolbarRect = tbRow.Bounds()
			})
	})
}

func (v *Viewer) closeMenus() {
	v.settingsOpen = false
	v.sortOpen = false
	v.menuSub = ""
	v.menuOpenedAt = time.Time{}
	v.showHUD()
}

const (
	settingsMenuW float32 = 292
	settingsMenuH float32 = 316
	sortMenuW     float32 = 172
	sortMenuH     float32 = 232
)

func (v *Viewer) menuContains(x, y float32) bool {
	if v.settingsOpen {
		sx, sy := v.menuPosition(v.settingsAnchor, settingsMenuW, settingsMenuH, v.viewW/2+150)
		if x >= sx && x <= sx+settingsMenuW && y >= sy && y <= sy+settingsMenuH {
			return true
		}
		if v.menuSub != "" {
			w := float32(150)
			h := float32(116)
			mx := sx + settingsMenuW + 4
			if mx+w > v.viewW-8 {
				mx = sx - w - 4
			}
			my := v.menuSubY
			if my <= 0 {
				my = sy + 4
			}
			if my+h > v.viewH-8 {
				my = v.viewH - h - 8
			}
			if x >= mx && x <= mx+w && y >= my && y <= my+h {
				return true
			}
		}
	}
	if v.sortOpen {
		sx, sy := v.menuPosition(v.sortAnchor, sortMenuW, sortMenuH, v.viewW/2+80)
		if x >= sx && x <= sx+sortMenuW && y >= sy && y <= sy+sortMenuH {
			return true
		}
	}
	return false
}

func (v *Viewer) menuPosition(anchor ui.Rect, w, h, fallbackX float32) (float32, float32) {
	cx := anchor.X + anchor.W/2
	if anchor.W <= 0 {
		cx = fallbackX
	}
	x := cx - w/2
	if x < 8 {
		x = 8
	}
	if x+w > v.viewW-8 {
		x = v.viewW - w - 8
	}
	y := anchor.Y - h - 8
	if anchor.H <= 0 {
		y = v.viewH - 76 - h
	}
	if y < 8 {
		y = 8
	}
	if y+h > v.viewH-8 {
		y = v.viewH - h - 8
	}
	return x, y
}

func (v *Viewer) menuPanel(c *ui.Context, x, y, w float32, fn func()) {
	col := ui.Column(c).
		Absolute().Left(x).Top(y).
		Width(w).
		Padding(5).
		Background(ui.Hex("#1B1E25")).
		Radius(10).
		Border(1, ui.Hex("#3B4152")).
		Gap(1)
	if !pureui.UseReducedEffects() {
		col.Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.55))
	}
	col.Children(fn)
}

func (v *Viewer) menuSep(c *ui.Context) {
	ui.Box(c).Height(1).Margin(4, 3).Background(ui.Hex("#2A2E39"))
}

func (v *Viewer) menuRow(c *ui.Context, label string, checked, disabled, sub bool, action func(y float32)) {
	fg := ui.Hex("#F3F4F6")
	if disabled {
		fg = ui.Hex("#6B7280")
	}
	btn := ui.ButtonBase(c).
		Padding(0).
		Radius(6).
		Border(0, ui.Transparent).
		Background(ui.Transparent).
		Label(label).
		Disabled(disabled)
	btn.Children(func() {
		ui.Row(c).FillWidth().Height(26).Padding(8, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			if checked {
				ui.Icon(c, iconCheck).Size(12, 12).TextColor(ui.Hex("#60A5FA"))
			} else {
				ui.Box(c).Size(12, 12)
			}
			ui.Text(c, label).FontSize(12).SingleLine().TextColor(fg).Grow(1)
			if sub {
				ui.Icon(c, iconChevron).Size(12, 12).TextColor(ui.Hex("#8B92A5"))
			}
		})
	})
	bg := ui.Transparent
	hovered := v.elemHovered(btn)
	if !disabled && hovered {
		bg = ui.Hex("#232732")
	}
	if !disabled && v.elemPressed(btn, hovered) {
		bg = ui.Hex("#2A303E")
	}
	btn.Background(bg)
	if !disabled && btn.Clicked() {
		action(btn.Bounds().Y)
	}
}

func (v *Viewer) drawSettings(c *ui.Context) {
	before := v.prefs
	lang := v.prefs.Language
	sx, sy := v.menuPosition(v.settingsAnchor, settingsMenuW, settingsMenuH, v.viewW/2+150)
	v.menuPanel(c, sx, sy, settingsMenuW, func() {
		v.menuRow(c, tr(lang, "recursive"), v.prefs.Recursive, false, false, func(float32) {
			v.prefs.Recursive = !v.prefs.Recursive
			v.closeMenus()
		})
		v.menuRow(c, tr(lang, "wheelZoom"), v.prefs.WheelZoom, false, false, func(float32) {
			v.prefs.WheelZoom = !v.prefs.WheelZoom
			v.closeMenus()
		})
		v.menuRow(c, tr(lang, "checkerboard"), v.prefs.Checkerboard, false, false, func(float32) {
			v.prefs.Checkerboard = !v.prefs.Checkerboard
			v.closeMenus()
		})
		v.menuRow(c, tr(lang, "showDetails"), v.prefs.ShowDetails, false, false, func(float32) {
			v.prefs.ShowDetails = !v.prefs.ShowDetails
			v.closeMenus()
		})
		v.menuSep(c)
		v.menuRow(c, tr(lang, "spacePreview"), v.prefs.SpacePreview, false, false, func(float32) {
			v.prefs.SpacePreview = !v.prefs.SpacePreview
			v.closeMenus()
		})
		v.menuSep(c)
		v.menuRow(c, tr(lang, "fileAssoc"), FileAssocRegistered(), false, false, func(float32) {
			v.addFileAssoc()
			v.closeMenus()
		})
		v.menuRow(c, tr(lang, "defaultApps"), false, false, false, func(float32) {
			if !v.cb.Headless {
				if !FileAssocRegistered() {
					_ = RegisterFileAssoc()
				}
				_ = mygo.Shell.OpenExternal(DefaultAppsURI)
			}
			v.closeMenus()
		})
		v.menuSep(c)
		v.menuRow(c, tr(lang, "reveal")+" (E)", false, v.path == "", false, func(float32) {
			v.reveal()
			v.closeMenus()
		})
		v.menuRow(c, tr(lang, "copyPath")+" (Ctrl+Shift+C)", false, v.path == "", false, func(float32) {
			v.copyPath()
			v.closeMenus()
		})
		v.menuSep(c)
		v.menuRow(c, tr(lang, "slideshowInterval"), false, false, true, func(y float32) {
			v.menuSub = "slideshow"
			v.menuSubY = y
		})
		v.menuRow(c, tr(lang, "preload"), false, false, true, func(y float32) {
			v.menuSub = "preload"
			v.menuSubY = y
		})
	})
	if v.menuSub != "" {
		v.drawSubmenu(c, sx, sy)
	}
	if v.prefs != before {
		v.applyPrefsDiff(before, true)
	}
}

func (v *Viewer) drawSubmenu(c *ui.Context, sx, sy float32) {
	lang := v.prefs.Language
	w := float32(150)
	h := float32(116)
	x := sx + settingsMenuW + 4
	if x+w > v.viewW-8 {
		x = sx - w - 4
	}
	y := v.menuSubY
	if y <= 0 {
		y = sy + 4
	}
	if y+h > v.viewH-8 {
		y = v.viewH - h - 8
	}
	if y < 8 {
		y = 8
	}
	before := v.prefs
	v.menuPanel(c, x, y, w, func() {
		switch v.menuSub {
		case "slideshow":
			for _, n := range []int{2, 4, 6, 10} {
				n := n
				label := i18n.F("%d 秒", "%ds", n)
				v.menuRow(c, label, v.prefs.SlideshowSeconds == n, false, false, func(float32) {
					v.prefs.SlideshowSeconds = n
					v.closeMenus()
				})
			}
		case "preload":
			labels := []string{tr(lang, "preloadOff"), tr(lang, "preloadOne"), tr(lang, "preloadTwo"), tr(lang, "preloadThree")}
			for n, label := range labels {
				n := n
				v.menuRow(c, label, v.prefs.PreloadCount == n, false, false, func(float32) {
					v.prefs.PreloadCount = n
					v.closeMenus()
				})
			}
		}
	})
	if v.prefs != before {
		v.applyPrefsDiff(before, true)
	}
}

func (v *Viewer) setSort(kind string, desc bool) {
	before := v.prefs
	v.prefs.Sort = kind
	v.prefs.SortDesc = desc
	v.applyPrefsDiff(before, true)
	v.closeMenus()
}

func (v *Viewer) drawSort(c *ui.Context) {
	lang := v.prefs.Language
	sx, sy := v.menuPosition(v.sortAnchor, sortMenuW, sortMenuH, v.viewW/2+80)
	v.menuPanel(c, sx, sy, sortMenuW, func() {
		v.menuRow(c, tr(lang, "sortNameAsc"), v.prefs.Sort == "name" && !v.prefs.SortDesc, false, false, func(float32) {
			v.setSort("name", false)
		})
		v.menuRow(c, tr(lang, "sortNameDesc"), v.prefs.Sort == "name" && v.prefs.SortDesc, false, false, func(float32) {
			v.setSort("name", true)
		})
		v.menuSep(c)
		v.menuRow(c, tr(lang, "sortModifiedAsc"), v.prefs.Sort == "modified" && !v.prefs.SortDesc, false, false, func(float32) {
			v.setSort("modified", false)
		})
		v.menuRow(c, tr(lang, "sortModifiedDesc"), v.prefs.Sort == "modified" && v.prefs.SortDesc, false, false, func(float32) {
			v.setSort("modified", true)
		})
		v.menuSep(c)
		v.menuRow(c, tr(lang, "sortSizeAsc"), v.prefs.Sort == "size" && !v.prefs.SortDesc, false, false, func(float32) {
			v.setSort("size", false)
		})
		v.menuRow(c, tr(lang, "sortSizeDesc"), v.prefs.Sort == "size" && v.prefs.SortDesc, false, false, func(float32) {
			v.setSort("size", true)
		})
		v.menuSep(c)
		v.menuRow(c, tr(lang, "sortRandom"), v.prefs.Sort == "random", false, false, func(float32) {
			v.setSort("random", false)
		})
		v.menuRow(c, tr(lang, "sortReshuffle"), false, false, false, func(float32) {
			before := v.prefs
			v.prefs.Sort = "random"
			v.prefs.SortDesc = false
			v.rescan()
			v.applyPrefsDiff(before, true)
			v.closeMenus()
		})
	})
}

func (v *Viewer) drawToast(c *ui.Context) {
	if v.toast == "" || time.Now().After(v.toastTill) {
		return
	}
	ui.Overlay(c, func() {
		ui.Row(c).
			Absolute().Bottom(76).Left(0).Right(0).
			Justify(ui.Center).
			IgnoreInput(true).
			Children(func() {
				ui.Text(c, v.toast).
					Padding(8, 14).
					Background(ui.RGBA(27, 30, 37, 0.94)).
					Radius(8).
					Border(1, ui.Hex("#3B4152")).
					FontSize(12).
					TextColor(ui.Hex("#F3F4F6"))
			})
	})
}

func (v *Viewer) showToast(msg string) {
	v.toast = msg
	v.toastTill = time.Now().Add(2 * time.Second)
	if v.win != nil {
		v.win.Invalidate()
	}
}

func (v *Viewer) resetHUDTimer() {
	if v.cb.Headless || v.win == nil {
		return
	}
	if v.hudTimer != nil {
		v.hudTimer.Reset(hudDelay)
		return
	}
	v.hudTimer = time.AfterFunc(hudDelay, func() {
		if v.closed.Load() || v.cb.Headless {
			return
		}
		mygo.RunOnMain(func() {
			if !v.winVisible || time.Since(v.lastActivity) < hudDelay || v.settingsOpen || v.sortOpen {
				return
			}
			v.hudVisible = false
			if v.win != nil {
				v.win.Invalidate()
			}
		})
	})
}

func (v *Viewer) showHUD() {
	v.hudVisible = true
	v.lastActivity = time.Now()
	if v.cb.Headless || v.win == nil {
		return
	}
	v.resetHUDTimer()
	v.win.Invalidate()
}

// ---------- actions ----------

func (v *Viewer) handleKeys(c *ui.Context) {
	if c.Shortcut(0, ui.KeyLeft) {
		v.prev()
	}
	if c.Shortcut(0, ui.KeyRight) {
		v.next()
	}
	if c.Shortcut(0, ui.KeyHome) {
		v.first()
	}
	if c.Shortcut(0, ui.KeyEnd) {
		v.last()
	}
	if c.Shortcut(0, ui.KeySpace) && v.isAnimated() {
		v.toggleAnimPlay()
	}
	if c.Shortcut(0, ui.KeyPeriod) && v.isAnimated() {
		v.stepAnimFrame()
	}
	if c.Shortcut(0, ui.KeyEqual) || c.Shortcut(ui.Shift, ui.KeyEqual) {
		v.zoomBy(viewerZoomStep)
	}
	if c.Shortcut(0, ui.KeyMinus) {
		v.zoomBy(1 / viewerZoomStep)
	}
	if c.Shortcut(0, ui.Key0) || c.Shortcut(0, ui.KeyD) {
		v.fitView()
	}
	if c.Shortcut(0, ui.Key1) {
		v.actual()
	}
	if c.Shortcut(ui.Shift, ui.KeyR) {
		v.rotateCCW()
	} else if c.Shortcut(0, ui.KeyR) {
		v.rotate()
	}
	if c.Shortcut(0, ui.KeyH) {
		v.flip()
	}
	if c.Shortcut(0, ui.KeyV) {
		v.flipVertical()
	}
	if c.Shortcut(0, ui.KeyI) {
		before := v.prefs
		v.prefs.ShowDetails = !v.prefs.ShowDetails
		v.applyPrefsDiff(before, true)
	}
	if c.Shortcut(0, ui.KeyT) {
		v.toggleAlwaysOnTop()
	}
	if c.Shortcut(0, ui.KeyS) {
		v.toggleSlideshow()
	}
	if v.canPin() && c.Shortcut(0, ui.KeyP) {
		v.pinCurrent()
	}
	if v.canOCR() && c.Shortcut(0, ui.KeyO) {
		v.ocrCurrent()
	}
	if c.Shortcut(0, ui.KeyF11) || c.Shortcut(0, ui.KeyF) {
		v.toggleFullscreen()
	}
	if c.Shortcut(0, ui.KeyE) {
		v.reveal()
	}
	if c.Shortcut(ui.Alt, ui.KeyEnter) {
		v.showProperties()
	}
	if c.Shortcut(0, ui.KeyDelete) {
		v.deleteCurrent()
	}
	if c.Shortcut(ui.Ctrl, ui.KeyO) {
		v.openDialog()
	}
	if c.Shortcut(ui.Ctrl, ui.KeyS) {
		v.saveAs()
	}
	if c.Shortcut(ui.Ctrl|ui.Shift, ui.KeyC) {
		v.copyPath()
	} else if c.Shortcut(ui.Ctrl, ui.KeyC) {
		v.copyImage()
	}
	if c.Shortcut(ui.Ctrl, ui.KeyComma) {
		v.settingsOpen = !v.settingsOpen
		v.sortOpen = false
		v.menuSub = ""
		if v.settingsOpen {
			v.menuOpenedAt = time.Now()
		}
		v.showHUD()
	}
	if c.Shortcut(0, ui.KeyEscape) {
		if v.settingsOpen || v.sortOpen {
			v.closeMenus()
		} else if v.fullscreen {
			v.toggleFullscreen()
		} else if v.previewWin != nil {
			v.ToggleQuickPreview()
		} else if v.win != nil {
			v.win.Close()
		}
	}
}

func (v *Viewer) pinCurrent() {
	if !v.canPin() || v.bmp == nil {
		return
	}
	v.resolveFullImage(func(img image.Image) {
		if v.cb.OnPinImage != nil {
			v.cb.OnPinImage(img)
			v.showToast(tr(v.prefs.Language, "pinned"))
		}
	})
}

func (v *Viewer) ocrCurrent() {
	if !v.canOCR() || v.bmp == nil {
		return
	}
	v.resolveFullImage(func(img image.Image) {
		if v.cb.OnOCRImage != nil {
			v.cb.OnOCRImage(img)
			v.showToast(tr(v.prefs.Language, "ocrStarted"))
		}
	})
}

func (v *Viewer) addFileAssoc() {
	if v.cb.Headless {
		return
	}
	if err := RegisterFileAssoc(); err != nil {
		v.showToast(tr(v.prefs.Language, "fileAssocFailed") + ": " + err.Error())
		return
	}
	v.showToast(tr(v.prefs.Language, "fileAssocDone"))
}

func (v *Viewer) openDialog() {
	if v.cb.Headless {
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: v.win,
		Title:  tr(v.prefs.Language, "open"),
		Filters: []mygo.FileFilter{{
			Name:       i18n.S("图片文件", "Images"),
			Extensions: ImageExtList,
		}},
	})
	if err != nil || len(paths) == 0 {
		return
	}
	v.OpenPath(paths[0])
	v.showHUD()
}

func (v *Viewer) openFolderDialog() {
	if v.cb.Headless {
		return
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:    v.win,
		Title:     tr(v.prefs.Language, "openFolder"),
		Directory: true,
	})
	if err != nil || len(paths) == 0 {
		return
	}
	v.OpenPath(paths[0])
	v.showHUD()
}

func (v *Viewer) copyPath() {
	if v.path == "" {
		return
	}
	v.copyText(v.path, "copied")
}

func (v *Viewer) reveal() {
	if v.path == "" || v.cb.Headless {
		return
	}
	mygo.Shell.ShowItemInFolder(v.path)
}

func (v *Viewer) deleteCurrent() {
	if v.path == "" || v.cb.Headless {
		return
	}
	lang := v.prefs.Language
	res, _ := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:             v.win,
		Type:               mygo.MessageQuestion,
		Title:              tr(lang, "delete"),
		Message:            filepath.Base(v.path),
		Buttons:            []string{tr(lang, "delete"), tr(lang, "close")},
		CancelButton:       1,
		DestructiveButtons: []int{0},
	})
	if res.Button != 0 {
		return
	}
	if err := mygo.Shell.TrashItem(v.path); err != nil {
		v.showToast(err.Error())
		return
	}
	v.showToast(tr(lang, "deleted"))
	if len(v.items) <= 1 {
		v.scanSeq.Add(1)
		v.items = nil
		v.path = ""
		v.bmp = nil
		v.currentImg = nil
		v.info = tr(lang, "noImages")
		if v.win != nil {
			v.win.Invalidate()
		}
		return
	}
	v.items = append(v.items[:v.idx], v.items[v.idx+1:]...)
	if v.idx >= len(v.items) {
		v.idx = 0
	}
	v.loadCurrent()
}
