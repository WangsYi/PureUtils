package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
)

const (
	CaptureActionCopy        = "copy"
	CaptureActionSave        = "save"
	CaptureActionCopyAndSave = "copy_and_save"
	CaptureActionPin         = "pin"
	MaxRecentArchives        = 12

	RecordPresetWeChatVideo24M = "wechat_video_24m"
	RecordPresetWeChatVideo95M = "wechat_video_95m"
	RecordPresetWeChatGIF1M    = "wechat_gif_1m"
	RecordPresetWeChatGIF5M    = "wechat_gif_5m"
	RecordPresetArchive60FPS   = "archive_60fps"

	UpdateChannelStable = "stable"
	UpdateChannelBeta   = "beta"

	OCREngineAuto     = "auto"
	OCREngineWindows  = "windows"
	OCREngineEnhanced = "enhanced"
	OCRActionWindow   = "window"
	OCRActionCopy     = "copy"

	CurrentOnboardingVersion = 1
)

// DefaultUpdateChannel returns UpdateChannelBeta when running a prerelease build,
// or UpdateChannelStable otherwise.
func DefaultUpdateChannel() string {
	if core.IsPrereleaseVersion(core.AppVersion) {
		return UpdateChannelBeta
	}
	return UpdateChannelStable
}

// HotkeyConfig holds global shortcuts configured by the user.
type HotkeyConfig struct {
	CaptureRegion   string            `json:"captureRegion"`
	CaptureMonitor  string            `json:"captureMonitor"`
	CaptureScroll   string            `json:"captureScroll,omitempty"`
	CaptureOCR      string            `json:"captureOcr,omitempty"`
	RecordRegion    string            `json:"recordRegion,omitempty"`
	RecordWindow    string            `json:"recordWindow,omitempty"`
	RecordScreen    string            `json:"recordScreen,omitempty"`
	PinClipboard    string            `json:"pinClipboard"`
	ShowHistory     string            `json:"showHistory"`
	TogglePins      string            `json:"togglePins"`
	OpenViewer      string            `json:"openViewer,omitempty"`
	OpenVideo       string            `json:"openVideo,omitempty"`
	OpenMonitor     string            `json:"openMonitor,omitempty"`
	ToggleGameHUD   string            `json:"toggleGameHud,omitempty"`
	OpenZip         string            `json:"openZip,omitempty"`
	OpenFind        string            `json:"openFind"`
	OpenTune        string            `json:"openTune,omitempty"`
	OpenEdit        string            `json:"openEdit,omitempty"`
	Launcher        string            `json:"launcher,omitempty"`
	TakeoverWinKeys bool              `json:"takeoverWinKeys"`
	Plugins         map[string]string `json:"plugins,omitempty"`
}

// AppearanceConfig holds host-wide theme, language, and preview layout preferences.
type AppearanceConfig struct {
	Theme         string  `json:"theme"`
	Language      string  `json:"language,omitempty"` // "auto" | "zh-CN" | "en-US"
	PreviewHeight float64 `json:"previewHeight"`
}

// AdvancedConfig holds global timing, startup, and logging controls.
type AdvancedConfig struct {
	SelfWriteSuppressMs  int  `json:"selfWriteSuppressMs"`
	DebounceMs           int  `json:"debounceMs"`
	RunOnStartup         bool `json:"runOnStartup"`
	RunElevatedOnStartup bool `json:"runElevatedOnStartup"`
	VerboseLogging       bool `json:"verboseLogging"`
	OnboardingVersion    int  `json:"onboardingVersion,omitempty"`
}

// LauncherConfig controls the global Alt+Space plugin launcher.
type LauncherConfig struct {
	Enabled    bool   `json:"enabled"`
	Shortcut   string `json:"shortcut"`
	MaxResults int    `json:"maxResults"`
}

// UpdateConfig controls automatic update checking, release channel, and download mirrors.
type UpdateConfig struct {
	AutoCheck          bool   `json:"autoCheck"`
	AutoDownload       bool   `json:"autoDownload"`
	CheckIntervalHours int    `json:"checkIntervalHours"`
	Channel            string `json:"channel,omitempty"` // "stable" | "beta"
	DownloadSource     string `json:"downloadSource"`    // "auto" | "ghproxy" | "ghfast" | "github"
	SkippedVersion     string `json:"skippedVersion,omitempty"`
}

// HostConfig holds host-level configuration persisted outside plugins.<id>.
type HostConfig struct {
	SchemaVersion   int              `json:"schemaVersion"`
	Hotkeys         HotkeyConfig     `json:"hotkeys"`
	Appearance      AppearanceConfig `json:"appearance"`
	Advanced        AdvancedConfig   `json:"advanced"`
	Launcher        LauncherConfig   `json:"launcher"`
	Update          UpdateConfig     `json:"update"`
	DisabledModules []core.ModuleID  `json:"disabledModules,omitempty"`
}

// DefaultHostConfig returns default host configuration.
func DefaultHostConfig() HostConfig {
	return HostConfig{
		SchemaVersion: CurrentSchemaVersion,
		Hotkeys: HotkeyConfig{
			CaptureRegion:   "F1",
			CaptureMonitor:  "Ctrl+F1",
			PinClipboard:    "Alt+F3",
			ShowHistory:     "Ctrl+Shift+V",
			TogglePins:      "Ctrl+Alt+X",
			OpenFind:        "Alt+F",
			Launcher:        "Alt+Space",
			TakeoverWinKeys: true,
		},
		Appearance: AppearanceConfig{
			Theme:         "system",
			Language:      i18n.PrefAuto,
			PreviewHeight: 96,
		},
		Advanced: AdvancedConfig{
			SelfWriteSuppressMs: 400,
			DebounceMs:          160,
		},
		Launcher: LauncherConfig{
			Enabled:    true,
			Shortcut:   "Alt+Space",
			MaxResults: 12,
		},
		Update: UpdateConfig{
			AutoCheck:          true,
			AutoDownload:       false,
			CheckIntervalHours: 24,
			Channel:            DefaultUpdateChannel(),
			DownloadSource:     "auto",
		},
	}
}

// Normalize clamps host fields and fills missing defaults.
func (h *HostConfig) Normalize() {
	d := DefaultHostConfig()
	if h.SchemaVersion <= 0 {
		h.SchemaVersion = CurrentSchemaVersion
	}
	if h.Hotkeys.CaptureRegion == "" {
		h.Hotkeys.CaptureRegion = d.Hotkeys.CaptureRegion
	}
	if h.Hotkeys.CaptureMonitor == "" {
		h.Hotkeys.CaptureMonitor = d.Hotkeys.CaptureMonitor
	}
	if h.Hotkeys.PinClipboard == "" {
		h.Hotkeys.PinClipboard = d.Hotkeys.PinClipboard
	}
	if h.Hotkeys.ShowHistory == "" {
		h.Hotkeys.ShowHistory = d.Hotkeys.ShowHistory
	}
	if h.Hotkeys.TogglePins == "" {
		h.Hotkeys.TogglePins = d.Hotkeys.TogglePins
	}
	if h.Hotkeys.Launcher == "" && h.Launcher.Shortcut != "" {
		h.Hotkeys.Launcher = h.Launcher.Shortcut
	}
	if h.Launcher.Shortcut == "" && h.Hotkeys.Launcher != "" {
		h.Launcher.Shortcut = h.Hotkeys.Launcher
	}
	if h.Hotkeys.Launcher == "" {
		h.Hotkeys.Launcher = d.Hotkeys.Launcher
	}
	if h.Launcher.Shortcut == "" {
		h.Launcher.Shortcut = d.Launcher.Shortcut
	}
	if h.Launcher.MaxResults <= 0 {
		h.Launcher.MaxResults = d.Launcher.MaxResults
	}
	if h.Launcher.MaxResults > 50 {
		h.Launcher.MaxResults = 50
	}
	if h.Appearance.Theme == "" {
		h.Appearance.Theme = d.Appearance.Theme
	}
	h.Appearance.Language = i18n.NormalizePref(h.Appearance.Language)
	if h.Appearance.PreviewHeight < 32 {
		h.Appearance.PreviewHeight = 32
	}
	if h.Appearance.PreviewHeight > 400 {
		h.Appearance.PreviewHeight = 400
	}
	if h.Advanced.SelfWriteSuppressMs < 0 {
		h.Advanced.SelfWriteSuppressMs = 0
	}
	if h.Advanced.SelfWriteSuppressMs > 5000 {
		h.Advanced.SelfWriteSuppressMs = 5000
	}
	if h.Advanced.DebounceMs < 0 {
		h.Advanced.DebounceMs = 0
	}
	if h.Advanced.DebounceMs > 2000 {
		h.Advanced.DebounceMs = 2000
	}
	if h.Advanced.OnboardingVersion < 0 {
		h.Advanced.OnboardingVersion = 0
	}
	if h.Update.CheckIntervalHours <= 0 {
		h.Update.CheckIntervalHours = d.Update.CheckIntervalHours
	}
	if h.Update.CheckIntervalHours < 1 {
		h.Update.CheckIntervalHours = 1
	}
	if h.Update.CheckIntervalHours > 168 {
		h.Update.CheckIntervalHours = 168
	}
	switch strings.ToLower(strings.TrimSpace(h.Update.Channel)) {
	case UpdateChannelStable, UpdateChannelBeta:
		h.Update.Channel = strings.ToLower(strings.TrimSpace(h.Update.Channel))
	default:
		h.Update.Channel = DefaultUpdateChannel()
	}
	switch strings.ToLower(strings.TrimSpace(h.Update.DownloadSource)) {
	case "ghproxy", "ghfast", "github", "auto":
		h.Update.DownloadSource = strings.ToLower(strings.TrimSpace(h.Update.DownloadSource))
	default:
		h.Update.DownloadSource = d.Update.DownloadSource
	}
	h.Update.SkippedVersion = strings.TrimSpace(h.Update.SkippedVersion)
	h.DisabledModules = normalizeDisabledModules(h.DisabledModules)
}

// IsModuleDisabled reports whether id has been disabled in settings.json.
func (h HostConfig) IsModuleDisabled(id core.ModuleID) bool {
	target := core.ModuleID(strings.ToLower(strings.TrimSpace(string(id))))
	if target == "" {
		return false
	}
	for _, item := range h.DisabledModules {
		if core.ModuleID(strings.ToLower(strings.TrimSpace(string(item)))) == target {
			return true
		}
	}
	return false
}

// SetModuleDisabled adds or removes id from DisabledModules in canonical order.
func (h *HostConfig) SetModuleDisabled(id core.ModuleID, disabled bool) {
	target := core.ModuleID(strings.ToLower(strings.TrimSpace(string(id))))
	if target == "" {
		return
	}
	filtered := make([]core.ModuleID, 0, len(h.DisabledModules)+1)
	for _, item := range h.DisabledModules {
		norm := core.ModuleID(strings.ToLower(strings.TrimSpace(string(item))))
		if norm != "" && norm != target {
			filtered = append(filtered, norm)
		}
	}
	if disabled {
		filtered = append(filtered, target)
	}
	h.DisabledModules = normalizeDisabledModules(filtered)
}

func normalizeDisabledModules(list []core.ModuleID) []core.ModuleID {
	if len(list) == 0 {
		return nil
	}
	seen := make(map[core.ModuleID]bool, len(list))
	out := make([]core.ModuleID, 0, len(list))
	for _, raw := range list {
		id := core.ModuleID(strings.ToLower(strings.TrimSpace(string(raw))))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}

// Clone returns a deep copy of HostConfig.
func (h HostConfig) Clone() HostConfig {
	out := h
	if h.Hotkeys.Plugins != nil {
		out.Hotkeys.Plugins = make(map[string]string, len(h.Hotkeys.Plugins))
		maps.Copy(out.Hotkeys.Plugins, h.Hotkeys.Plugins)
	}
	if h.DisabledModules != nil {
		out.DisabledModules = append([]core.ModuleID(nil), h.DisabledModules...)
	}
	return out
}

// ThemeSource returns "light", "dark", or "system".
func (h HostConfig) ThemeSource() string {
	switch strings.ToLower(h.Appearance.Theme) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	default:
		return "system"
	}
}

// CaptureConfig controls PureShot screen capture.
type CaptureConfig struct {
	DefaultAction   string `json:"defaultAction,omitempty"`
	CopyToClipboard bool   `json:"copyToClipboard"`
	AutoSave        bool   `json:"autoSave"`
	SaveFolder      string `json:"saveFolder"`
	FileNamePattern string `json:"fileNamePattern"`
	IncludeCursor   bool   `json:"includeCursor"`
	SnapToWindows   bool   `json:"snapToWindows"`
	ShowMagnifier   bool   `json:"showMagnifier"`
	ShowRuler       bool   `json:"showRuler"`
}

// PinConfig controls PureShot floating pin windows.
type PinConfig struct {
	AlwaysOnTop     bool      `json:"alwaysOnTop"`
	Opacity         float64   `json:"opacity"`
	BorderThickness int       `json:"borderThickness"`
	BorderColor     core.ARGB `json:"borderColorArgb"`
}

// ScrollConfig controls PureShot scrolling long-screenshot capture.
type ScrollConfig struct {
	AutoScroll  bool `json:"autoScroll"`
	MaxHeightPx int  `json:"maxHeightPx"`
	StepNotches int  `json:"stepNotches"`
	StepDelayMs int  `json:"stepDelayMs"`
}

// OCRConfig controls PureShot optical character recognition.
type OCRConfig struct {
	Engine          string `json:"engine,omitempty"`          // "auto" | "windows" | "enhanced"
	WindowsLanguage string `json:"windowsLanguage,omitempty"` // "" = UserProfileLanguages, else BCP-47 tag
	AfterRecognize  string `json:"afterRecognize,omitempty"`  // "window" | "copy"
	MergeLines      bool   `json:"mergeLines"`
}

// PureRecordConfig is the plugin-scoped configuration for PureRecord (`plugins.purerecord`).
type PureRecordConfig struct {
	DefaultPreset        string `json:"defaultPreset"`
	SaveFolder           string `json:"saveFolder"`
	FileNamePattern      string `json:"fileNamePattern"`
	RecordSystemAudio    bool   `json:"recordSystemAudio"`
	RecordMicAudio       bool   `json:"recordMicAudio"`
	GameProcessAudioOnly bool   `json:"gameProcessAudioOnly"`
	IncludeCursor        bool   `json:"includeCursor"`
	ShowRecordingBorder  bool   `json:"showRecordingBorder"`
	AutoCopyFile         bool   `json:"autoCopyFile"`
	AutoConvertWeChat    bool   `json:"autoConvertWeChat"`
	PreferHardwareEnc    bool   `json:"preferHardwareEnc"`
	ExternalFFmpegPath   string `json:"externalFfmpegPath,omitempty"`
}

// PureShotConfig is the plugin-scoped configuration for PureShot (`plugins.pureshot`).
type PureShotConfig struct {
	Capture CaptureConfig `json:"capture"`
	Pins    PinConfig     `json:"pins"`
	Scroll  ScrollConfig  `json:"scroll"`
	OCR     OCRConfig     `json:"ocr"`
}

// DefaultSaveFolder returns Pictures\PureUtils or "shots".
func DefaultSaveFolder() string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		return filepath.Join(home, "Pictures", "PureUtils")
	}
	return "shots"
}

// DefaultRecordFolder returns Videos\PureUtils or "recordings".
func DefaultRecordFolder() string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		return filepath.Join(home, "Videos", "PureUtils")
	}
	return "recordings"
}

// DefaultPureShotConfig returns default settings for PureShot.
func DefaultPureShotConfig() PureShotConfig {
	return PureShotConfig{
		Capture: CaptureConfig{
			DefaultAction:   CaptureActionCopy,
			CopyToClipboard: true,
			SaveFolder:      DefaultSaveFolder(),
			FileNamePattern: core.DefaultCaptureFileName,
			SnapToWindows:   true,
			ShowMagnifier:   true,
			ShowRuler:       true,
		},
		Pins: PinConfig{
			AlwaysOnTop:     true,
			Opacity:         1,
			BorderThickness: core.DefaultPinBorderWidth,
			BorderColor:     core.DefaultPinBorderColor,
		},
		Scroll: ScrollConfig{
			AutoScroll:  true,
			MaxHeightPx: 16000,
			StepNotches: 4,
			StepDelayMs: 340,
		},
		OCR: OCRConfig{
			Engine:         OCREngineAuto,
			AfterRecognize: OCRActionWindow,
		},
	}
}

// DefaultPureRecordConfig returns default settings for PureRecord.
func DefaultPureRecordConfig() PureRecordConfig {
	return PureRecordConfig{
		DefaultPreset:        RecordPresetWeChatVideo24M,
		SaveFolder:           DefaultRecordFolder(),
		FileNamePattern:      "PureRecord_%yyyyMMdd_%HHmmss",
		RecordSystemAudio:    true,
		RecordMicAudio:       false,
		GameProcessAudioOnly: true,
		IncludeCursor:        true,
		ShowRecordingBorder:  true,
		AutoCopyFile:         true,
		AutoConvertWeChat:    true,
		PreferHardwareEnc:    true,
	}
}

// Normalize enforces valid ranges and fills missing defaults.
func (c *PureShotConfig) Normalize() {
	d := DefaultPureShotConfig()
	switch c.Capture.DefaultAction {
	case CaptureActionCopy, CaptureActionSave, CaptureActionCopyAndSave, CaptureActionPin:
	default:
		switch {
		case c.Capture.AutoSave && c.Capture.CopyToClipboard:
			c.Capture.DefaultAction = CaptureActionCopyAndSave
		case c.Capture.AutoSave:
			c.Capture.DefaultAction = CaptureActionSave
		default:
			c.Capture.DefaultAction = CaptureActionCopy
		}
	}
	if c.Capture.SaveFolder == "" {
		c.Capture.SaveFolder = d.Capture.SaveFolder
	}
	if c.Capture.FileNamePattern == "" {
		c.Capture.FileNamePattern = d.Capture.FileNamePattern
	}
	if c.Pins.Opacity <= 0 {
		c.Pins.Opacity = d.Pins.Opacity
	}
	if c.Pins.Opacity > 1 {
		c.Pins.Opacity = 1
	}
	if c.Pins.BorderThickness < 0 {
		c.Pins.BorderThickness = 0
	}
	if c.Pins.BorderColor == 0 {
		c.Pins.BorderColor = d.Pins.BorderColor
	}
	if c.Scroll.MaxHeightPx == 0 && c.Scroll.StepNotches == 0 && c.Scroll.StepDelayMs == 0 {
		c.Scroll = d.Scroll
	}
	if c.Scroll.MaxHeightPx <= 0 {
		c.Scroll.MaxHeightPx = d.Scroll.MaxHeightPx
	} else {
		c.Scroll.MaxHeightPx = clampCfgInt(c.Scroll.MaxHeightPx, 2000, 40000)
	}
	if c.Scroll.StepNotches <= 0 {
		c.Scroll.StepNotches = d.Scroll.StepNotches
	} else {
		c.Scroll.StepNotches = clampCfgInt(c.Scroll.StepNotches, 1, 12)
	}
	if c.Scroll.StepDelayMs <= 0 {
		c.Scroll.StepDelayMs = d.Scroll.StepDelayMs
	} else {
		c.Scroll.StepDelayMs = clampCfgInt(c.Scroll.StepDelayMs, 120, 1500)
	}
	switch strings.ToLower(strings.TrimSpace(c.OCR.Engine)) {
	case OCREngineAuto, OCREngineWindows, OCREngineEnhanced:
		c.OCR.Engine = strings.ToLower(strings.TrimSpace(c.OCR.Engine))
	default:
		c.OCR.Engine = OCREngineAuto
	}
	switch strings.ToLower(strings.TrimSpace(c.OCR.AfterRecognize)) {
	case OCRActionWindow, OCRActionCopy:
		c.OCR.AfterRecognize = strings.ToLower(strings.TrimSpace(c.OCR.AfterRecognize))
	default:
		c.OCR.AfterRecognize = OCRActionWindow
	}
	c.OCR.WindowsLanguage = strings.TrimSpace(c.OCR.WindowsLanguage)
}

// Normalize enforces valid choices and fills missing defaults on PureRecordConfig.
func (c *PureRecordConfig) Normalize() {
	d := DefaultPureRecordConfig()
	if c.DefaultPreset == "" && c.SaveFolder == "" && c.FileNamePattern == "" {
		*c = d
		return
	}
	switch strings.TrimSpace(c.DefaultPreset) {
	case RecordPresetWeChatVideo24M, RecordPresetWeChatVideo95M, RecordPresetWeChatGIF1M, RecordPresetWeChatGIF5M, RecordPresetArchive60FPS:
		c.DefaultPreset = strings.TrimSpace(c.DefaultPreset)
	default:
		c.DefaultPreset = d.DefaultPreset
	}
	if strings.TrimSpace(c.SaveFolder) == "" {
		c.SaveFolder = d.SaveFolder
	} else {
		c.SaveFolder = strings.TrimSpace(c.SaveFolder)
	}
	if strings.TrimSpace(c.FileNamePattern) == "" {
		c.FileNamePattern = d.FileNamePattern
	} else {
		c.FileNamePattern = strings.TrimSpace(c.FileNamePattern)
	}
	c.ExternalFFmpegPath = strings.TrimSpace(c.ExternalFFmpegPath)
}

func clampCfgInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// HistoryConfig controls PureClip clipboard history capture and retention.
type HistoryConfig struct {
	Enabled          bool     `json:"enabled"`
	MaxEntries       int      `json:"maxEntries"`
	MaxAgeDays       int      `json:"maxAgeDays"`
	MaxInlineChars   int      `json:"maxInlineChars"`
	CaptureImages    bool     `json:"captureImages"`
	CaptureFiles     bool     `json:"captureFiles"`
	IgnoredProcesses []string `json:"ignoredProcesses"`
	ListLimit        int      `json:"listLimit"`
	PasteOnEnter     bool     `json:"pasteOnEnter"`
}

// PureClipConfig is the plugin-scoped configuration for PureClip (`plugins.pureclip`).
type PureClipConfig struct {
	History             HistoryConfig `json:"history"`
	PreviewHeight       float64       `json:"previewHeight"`
	SelfWriteSuppressMs int           `json:"selfWriteSuppressMs"`
	DebounceMs          int           `json:"debounceMs"`
}

// DefaultPureClipConfig returns default settings for PureClip.
func DefaultPureClipConfig() PureClipConfig {
	return PureClipConfig{
		History: HistoryConfig{
			Enabled:          true,
			MaxEntries:       500,
			MaxAgeDays:       30,
			MaxInlineChars:   65536,
			CaptureImages:    true,
			CaptureFiles:     true,
			IgnoredProcesses: []string{"keepass", "1password", "bitwarden"},
			ListLimit:        200,
			PasteOnEnter:     true,
		},
		PreviewHeight:       96,
		SelfWriteSuppressMs: 400,
		DebounceMs:          160,
	}
}

// Normalize enforces valid bounds on PureClipConfig.
func (c *PureClipConfig) Normalize() {
	d := DefaultPureClipConfig()
	if c.History.MaxEntries <= 0 {
		c.History.MaxEntries = d.History.MaxEntries
	}
	if c.History.MaxEntries > 100000 {
		c.History.MaxEntries = 100000
	}
	if c.History.MaxAgeDays < 0 {
		c.History.MaxAgeDays = 0
	}
	if c.History.MaxAgeDays > 3650 {
		c.History.MaxAgeDays = 3650
	}
	if c.History.MaxInlineChars <= 0 {
		c.History.MaxInlineChars = d.History.MaxInlineChars
	}
	if c.History.ListLimit <= 0 {
		c.History.ListLimit = d.History.ListLimit
	}
	if c.History.ListLimit > 2000 {
		c.History.ListLimit = 2000
	}
	if c.History.IgnoredProcesses == nil {
		c.History.IgnoredProcesses = append([]string(nil), d.History.IgnoredProcesses...)
	}
	if c.PreviewHeight < 32 {
		c.PreviewHeight = 32
	}
	if c.PreviewHeight > 400 {
		c.PreviewHeight = 400
	}
	if c.SelfWriteSuppressMs < 0 {
		c.SelfWriteSuppressMs = 0
	}
	if c.SelfWriteSuppressMs > 5000 {
		c.SelfWriteSuppressMs = 5000
	}
	if c.DebounceMs < 0 {
		c.DebounceMs = 0
	}
	if c.DebounceMs > 2000 {
		c.DebounceMs = 2000
	}
}

// PureImageConfig is the plugin-scoped configuration for PureImage (`plugins.pureimage`).
type PureImageConfig struct {
	Recursive        bool   `json:"recursive"`
	WheelZoom        bool   `json:"wheelZoom"`
	Checkerboard     bool   `json:"checkerboard"`
	ShowDetails      bool   `json:"showDetails"`
	SpacePreview     bool   `json:"spacePreview"`
	SlideshowSeconds int    `json:"slideshowSeconds"`
	PreloadCount     int    `json:"preloadCount"`
	Sort             string `json:"sort"`
	SortDesc         bool   `json:"sortDesc"`
	Language         string `json:"language"`
	SaveFolder       string `json:"saveFolder,omitempty"`
}

// DefaultPureImageConfig returns default settings for PureImage.
func DefaultPureImageConfig() PureImageConfig {
	return PureImageConfig{
		WheelZoom:        true,
		Checkerboard:     true,
		SlideshowSeconds: 4,
		Sort:             "name",
		Language:         "zh-CN",
	}
}

// Normalize enforces valid bounds on PureImageConfig.
func (c *PureImageConfig) Normalize() {
	d := DefaultPureImageConfig()
	if c.SlideshowSeconds < 1 || c.SlideshowSeconds > 60 {
		c.SlideshowSeconds = d.SlideshowSeconds
	}
	if c.PreloadCount < 0 || c.PreloadCount > 3 {
		c.PreloadCount = d.PreloadCount
	}
	switch c.Sort {
	case "name", "modified", "size", "random":
	default:
		c.Sort = d.Sort
	}
	switch c.Language {
	case "zh-CN", "en-US", "system":
	default:
		c.Language = d.Language
	}
	c.SaveFolder = strings.TrimSpace(c.SaveFolder)
}

// PureZipConfig is the plugin-scoped configuration for PureZip (`plugins.purezip`).
type PureZipConfig struct {
	DefaultFormat          string   `json:"defaultFormat"`
	Level                  int      `json:"level"`
	Encryption             string   `json:"encryption"`
	OverwriteMode          string   `json:"overwriteMode"`
	NameEncoding           string   `json:"nameEncoding"`
	OpenFolderAfterExtract bool     `json:"openFolderAfterExtract"`
	CloseAfterExtract      bool     `json:"closeAfterExtract"`
	ImagePreview           bool     `json:"imagePreview"`
	DefaultExtractFolder   string   `json:"defaultExtractFolder,omitempty"`
	RecentArchives         []string `json:"recentArchives"`
}

// DefaultPureZipConfig returns default settings for PureZip.
func DefaultPureZipConfig() PureZipConfig {
	return PureZipConfig{
		DefaultFormat:          "zip",
		Level:                  6,
		Encryption:             "aes256",
		OverwriteMode:          "ask",
		NameEncoding:           "auto",
		OpenFolderAfterExtract: true,
		ImagePreview:           true,
		RecentArchives:         []string{},
	}
}

// AddRecentArchive moves path to the front of RecentArchives, bounded by MaxRecentArchives.
func (c *PureZipConfig) AddRecentArchive(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	out := []string{path}
	for _, p := range c.RecentArchives {
		if !strings.EqualFold(p, path) && len(out) < MaxRecentArchives {
			out = append(out, p)
		}
	}
	c.RecentArchives = out
}

// Normalize enforces valid bounds on PureZipConfig.
func (c *PureZipConfig) Normalize() {
	d := DefaultPureZipConfig()
	switch c.DefaultFormat {
	case "zip", "7z", "tar", "tar.gz", "tar.xz", "tar.zst", "tar.bz2":
	default:
		c.DefaultFormat = d.DefaultFormat
	}
	if c.Level < 0 || c.Level > 9 {
		c.Level = d.Level
	}
	switch c.Encryption {
	case "aes256", "zipcrypto":
	default:
		c.Encryption = d.Encryption
	}
	switch c.OverwriteMode {
	case "ask", "overwrite", "skip", "rename", "newer":
	default:
		c.OverwriteMode = d.OverwriteMode
	}
	switch c.NameEncoding {
	case "auto", "UTF-8", "GBK", "BIG5", "SHIFT_JIS", "CP437":
	default:
		c.NameEncoding = d.NameEncoding
	}
	if c.RecentArchives == nil {
		c.RecentArchives = []string{}
	}
	if len(c.RecentArchives) > MaxRecentArchives {
		c.RecentArchives = c.RecentArchives[:MaxRecentArchives]
	}
	c.DefaultExtractFolder = strings.TrimSpace(c.DefaultExtractFolder)
}

func LoadPureShot(sec Section) PureShotConfig {
	cfg := DefaultPureShotConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureShot(sec Section, cfg PureShotConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

func LoadPureRecord(sec Section) PureRecordConfig {
	cfg := DefaultPureRecordConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureRecord(sec Section, cfg PureRecordConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

func LoadPureClip(sec Section) PureClipConfig {
	cfg := DefaultPureClipConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureClip(sec Section, cfg PureClipConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

func LoadPureImage(sec Section) PureImageConfig {
	cfg := DefaultPureImageConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureImage(sec Section, cfg PureImageConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

func LoadPureZip(sec Section) PureZipConfig {
	cfg := DefaultPureZipConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureZip(sec Section, cfg PureZipConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

// PureVideoConfig is the plugin-scoped configuration for PureVideo (`plugins.purevideo`).
type PureVideoConfig struct {
	Engine          string  `json:"engine"`          // "mpv" (default and sole backend)
	DownloadSource  string  `json:"downloadSource"`  // "auto" | "ghproxy" | "ghfast" | "sourceforge" | "github"
	CustomMirrorURL string  `json:"customMirrorUrl"`
	Volume          int     `json:"volume"`          // 0..100
	Muted           bool    `json:"muted"`
	Loop            bool    `json:"loop"`
	AutoPlay        bool    `json:"autoPlay"`
	RememberVolume  bool    `json:"rememberVolume"`
	DefaultSpeed    float64 `json:"defaultSpeed"`    // 0.25..4.0
	Sort             string  `json:"sort"`            // "name" | "modified" | "size"
	SortDesc         bool    `json:"sortDesc"`
	ScreenshotFolder string  `json:"screenshotFolder,omitempty"`
}

// DefaultPureVideoConfig returns default settings for PureVideo.
func DefaultPureVideoConfig() PureVideoConfig {
	return PureVideoConfig{
		Engine:         "mpv",
		DownloadSource: "auto",
		Volume:         80,
		AutoPlay:       true,
		RememberVolume: true,
		DefaultSpeed:   1.0,
		Sort:           "name",
	}
}

// Normalize enforces valid bounds and choices on PureVideoConfig.
func (c *PureVideoConfig) Normalize() {
	d := DefaultPureVideoConfig()
	c.Engine = "mpv"
	switch strings.ToLower(strings.TrimSpace(c.DownloadSource)) {
	case "ghproxy", "ghfast", "sourceforge", "github", "auto":
		c.DownloadSource = strings.ToLower(strings.TrimSpace(c.DownloadSource))
	default:
		c.DownloadSource = d.DownloadSource
	}
	c.CustomMirrorURL = strings.TrimSpace(c.CustomMirrorURL)
	if c.Volume < 0 {
		c.Volume = 0
	}
	if c.Volume > 100 {
		c.Volume = 100
	}
	if c.DefaultSpeed <= 0 {
		c.DefaultSpeed = d.DefaultSpeed
	}
	if c.DefaultSpeed < 0.25 {
		c.DefaultSpeed = 0.25
	}
	if c.DefaultSpeed > 4.0 {
		c.DefaultSpeed = 4.0
	}
	switch strings.ToLower(strings.TrimSpace(c.Sort)) {
	case "modified", "size", "name":
		c.Sort = strings.ToLower(strings.TrimSpace(c.Sort))
	default:
		c.Sort = d.Sort
	}
	c.ScreenshotFolder = strings.TrimSpace(c.ScreenshotFolder)
}

func LoadPureVideo(sec Section) PureVideoConfig {
	cfg := DefaultPureVideoConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureVideo(sec Section, cfg PureVideoConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

// PureMonitorConfig is the plugin-scoped configuration for PureMonitor (`plugins.puremonitor`).
type PureMonitorConfig struct {
	Enabled            bool    `json:"enabled"`
	ShowTaskbar        bool    `json:"showTaskbar"`
	ShowFloating       bool    `json:"showFloating"`
	RefreshIntervalMs  int     `json:"refreshIntervalMs"`
	Theme              string  `json:"theme"`
	FontSize           int     `json:"fontSize"`
	UnitSpeed          string  `json:"unitSpeed"`
	TempUnit           string  `json:"tempUnit"`
	SelectedNetAdapter string  `json:"selectedNetAdapter"`
	WarnCPUPct         int     `json:"warnCpuPct"`
	WarnRAMPct         int     `json:"warnRamPct"`
	WarnTempC          int     `json:"warnTempC"`

	TaskbarMode             string   `json:"taskbarMode"`
	TaskbarAlign            string   `json:"taskbarAlign"`
	TaskbarOffsetX          int      `json:"taskbarOffsetX"`
	TaskbarLayout           string   `json:"taskbarLayout"`
	TaskbarHideOnFullscreen bool     `json:"taskbarHideOnFullscreen"`
	TaskbarMetrics          []string `json:"taskbarMetrics"`

	FloatX                int      `json:"floatX"`
	FloatY                int      `json:"floatY"`
	FloatAutoDock         bool     `json:"floatAutoDock"`
	FloatCollapsed        bool     `json:"floatCollapsed"`
	FloatLocked           bool     `json:"floatLocked"`
	FloatClickThrough     bool     `json:"floatClickThrough"`
	FloatHideOnFullscreen bool     `json:"floatHideOnFullscreen"`
	FloatOpacity          float64  `json:"floatOpacity"`
	FloatHoverDetail      bool     `json:"floatHoverDetail"`
	FloatMetrics          []string `json:"floatMetrics"`
	FloatCollapsedMetrics []string `json:"floatCollapsedMetrics"`

	GameFPSEnabled        bool     `json:"gameFpsEnabled"`
	GameAutoDetect        bool     `json:"gameAutoDetect"`
	GameHUDPosition       string   `json:"gameHudPosition"`
	GameHUDStyle          string   `json:"gameHudStyle"`
	GameHUDOpacity        float64  `json:"gameHudOpacity"`
	GameHUDMetrics        []string `json:"gameHudMetrics"`
	GameFPSPermissionMode string   `json:"gameFpsPermissionMode"`
	GameWhitelist         []string `json:"gameWhitelist"`
	GameBlacklist         []string `json:"gameBlacklist"`

	PawnIOEnabled         bool   `json:"pawnIoEnabled"`
	SensorDownloadSource  string `json:"sensorDownloadSource"`
	SensorCustomMirrorURL string `json:"sensorCustomMirrorUrl"`
}

// DefaultPureMonitorConfig returns default settings for PureMonitor.
func DefaultPureMonitorConfig() PureMonitorConfig {
	return PureMonitorConfig{
		Enabled:                 true,
		ShowTaskbar:             true,
		ShowFloating:            false,
		RefreshIntervalMs:       1000,
		Theme:                   "system",
		FontSize:                11,
		UnitSpeed:               "auto",
		TempUnit:                "C",
		SelectedNetAdapter:      "auto",
		WarnCPUPct:              85,
		WarnRAMPct:              85,
		WarnTempC:               80,
		TaskbarMode:             "auto",
		TaskbarAlign:            "right",
		TaskbarOffsetX:          0,
		TaskbarLayout:           "compact_2row",
		TaskbarHideOnFullscreen: true,
		TaskbarMetrics:          []string{"cpu", "ram", "net_down", "net_up"},
		FloatX:                  -1,
		FloatY:                  -1,
		FloatAutoDock:           true,
		FloatCollapsed:          false,
		FloatLocked:             false,
		FloatClickThrough:       false,
		FloatHideOnFullscreen:   true,
		FloatOpacity:            0.90,
		FloatHoverDetail:        true,
		FloatMetrics:            []string{"cpu", "cpu_temp", "ram", "gpu", "gpu_temp", "net_down", "net_up"},
		FloatCollapsedMetrics:   []string{"cpu", "ram"},
		GameFPSEnabled:          true,
		GameAutoDetect:          true,
		GameHUDPosition:         "top_left",
		GameHUDStyle:            "detailed",
		GameHUDOpacity:          0.82,
		GameHUDMetrics:          []string{"fps", "fps_1low", "frametime", "gpu", "gpu_temp", "cpu", "cpu_temp", "ram"},
		GameFPSPermissionMode:   "auto",
		PawnIOEnabled:           true,
		SensorDownloadSource:    "auto",
	}
}

// Clone returns a deep copy of PureMonitorConfig without shared slice backing arrays.
func (c PureMonitorConfig) Clone() PureMonitorConfig {
	out := c
	out.TaskbarMetrics = append([]string(nil), c.TaskbarMetrics...)
	out.FloatMetrics = append([]string(nil), c.FloatMetrics...)
	out.FloatCollapsedMetrics = append([]string(nil), c.FloatCollapsedMetrics...)
	out.GameHUDMetrics = append([]string(nil), c.GameHUDMetrics...)
	out.GameWhitelist = append([]string(nil), c.GameWhitelist...)
	out.GameBlacklist = append([]string(nil), c.GameBlacklist...)
	return out
}

// Equal reports whether c and other have identical scalar and slice values.
func (c PureMonitorConfig) Equal(other PureMonitorConfig) bool {
	return c.Enabled == other.Enabled &&
		c.ShowTaskbar == other.ShowTaskbar &&
		c.ShowFloating == other.ShowFloating &&
		c.RefreshIntervalMs == other.RefreshIntervalMs &&
		c.Theme == other.Theme &&
		c.FontSize == other.FontSize &&
		c.UnitSpeed == other.UnitSpeed &&
		c.TempUnit == other.TempUnit &&
		c.SelectedNetAdapter == other.SelectedNetAdapter &&
		c.WarnCPUPct == other.WarnCPUPct &&
		c.WarnRAMPct == other.WarnRAMPct &&
		c.WarnTempC == other.WarnTempC &&
		c.TaskbarMode == other.TaskbarMode &&
		c.TaskbarAlign == other.TaskbarAlign &&
		c.TaskbarOffsetX == other.TaskbarOffsetX &&
		c.TaskbarLayout == other.TaskbarLayout &&
		c.TaskbarHideOnFullscreen == other.TaskbarHideOnFullscreen &&
		slices.Equal(c.TaskbarMetrics, other.TaskbarMetrics) &&
		c.FloatX == other.FloatX &&
		c.FloatY == other.FloatY &&
		c.FloatAutoDock == other.FloatAutoDock &&
		c.FloatCollapsed == other.FloatCollapsed &&
		c.FloatLocked == other.FloatLocked &&
		c.FloatClickThrough == other.FloatClickThrough &&
		c.FloatHideOnFullscreen == other.FloatHideOnFullscreen &&
		c.FloatOpacity == other.FloatOpacity &&
		c.FloatHoverDetail == other.FloatHoverDetail &&
		slices.Equal(c.FloatMetrics, other.FloatMetrics) &&
		slices.Equal(c.FloatCollapsedMetrics, other.FloatCollapsedMetrics) &&
		c.GameFPSEnabled == other.GameFPSEnabled &&
		c.GameAutoDetect == other.GameAutoDetect &&
		c.GameHUDPosition == other.GameHUDPosition &&
		c.GameHUDStyle == other.GameHUDStyle &&
		c.GameHUDOpacity == other.GameHUDOpacity &&
		slices.Equal(c.GameHUDMetrics, other.GameHUDMetrics) &&
		c.GameFPSPermissionMode == other.GameFPSPermissionMode &&
		slices.Equal(c.GameWhitelist, other.GameWhitelist) &&
		slices.Equal(c.GameBlacklist, other.GameBlacklist) &&
		c.PawnIOEnabled == other.PawnIOEnabled &&
		c.SensorDownloadSource == other.SensorDownloadSource &&
		c.SensorCustomMirrorURL == other.SensorCustomMirrorURL
}

func normalizeStringList(items []string, fallback []string, lower bool) []string {
	seen := make(map[string]bool, len(items))
	var out []string
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if lower {
			s = strings.ToLower(s)
		}
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 && len(fallback) > 0 {
		out = append([]string(nil), fallback...)
	}
	return out
}

// Normalize enforces valid bounds and choices on PureMonitorConfig.
func (c *PureMonitorConfig) Normalize() {
	d := DefaultPureMonitorConfig()
	if c.RefreshIntervalMs <= 0 {
		c.RefreshIntervalMs = d.RefreshIntervalMs
	}
	if c.RefreshIntervalMs < 500 {
		c.RefreshIntervalMs = 500
	}
	if c.RefreshIntervalMs > 3000 {
		c.RefreshIntervalMs = 3000
	}
	switch strings.ToLower(strings.TrimSpace(c.Theme)) {
	case "light", "dark", "system":
		c.Theme = strings.ToLower(strings.TrimSpace(c.Theme))
	default:
		c.Theme = d.Theme
	}
	if c.FontSize <= 0 {
		c.FontSize = d.FontSize
	}
	if c.FontSize < 9 {
		c.FontSize = 9
	}
	if c.FontSize > 16 {
		c.FontSize = 16
	}
	switch strings.ToLower(strings.TrimSpace(c.UnitSpeed)) {
	case "mbps", "auto":
		c.UnitSpeed = strings.ToLower(strings.TrimSpace(c.UnitSpeed))
	default:
		c.UnitSpeed = d.UnitSpeed
	}
	switch strings.ToUpper(strings.TrimSpace(c.TempUnit)) {
	case "F", "C":
		c.TempUnit = strings.ToUpper(strings.TrimSpace(c.TempUnit))
	default:
		c.TempUnit = d.TempUnit
	}
	c.SelectedNetAdapter = strings.TrimSpace(c.SelectedNetAdapter)
	if c.SelectedNetAdapter == "" {
		c.SelectedNetAdapter = d.SelectedNetAdapter
	}
	if c.WarnCPUPct <= 0 {
		c.WarnCPUPct = d.WarnCPUPct
	}
	if c.WarnCPUPct < 50 {
		c.WarnCPUPct = 50
	}
	if c.WarnCPUPct > 99 {
		c.WarnCPUPct = 99
	}
	if c.WarnRAMPct <= 0 {
		c.WarnRAMPct = d.WarnRAMPct
	}
	if c.WarnRAMPct < 50 {
		c.WarnRAMPct = 50
	}
	if c.WarnRAMPct > 99 {
		c.WarnRAMPct = 99
	}
	if c.WarnTempC <= 0 {
		c.WarnTempC = d.WarnTempC
	}
	if c.WarnTempC < 50 {
		c.WarnTempC = 50
	}
	if c.WarnTempC > 105 {
		c.WarnTempC = 105
	}
	switch strings.ToLower(strings.TrimSpace(c.TaskbarMode)) {
	case "overlay", "embed", "auto":
		c.TaskbarMode = strings.ToLower(strings.TrimSpace(c.TaskbarMode))
	default:
		c.TaskbarMode = d.TaskbarMode
	}
	switch strings.ToLower(strings.TrimSpace(c.TaskbarAlign)) {
	case "left", "right":
		c.TaskbarAlign = strings.ToLower(strings.TrimSpace(c.TaskbarAlign))
	default:
		c.TaskbarAlign = d.TaskbarAlign
	}
	if c.TaskbarOffsetX < -1200 {
		c.TaskbarOffsetX = -1200
	}
	if c.TaskbarOffsetX > 1200 {
		c.TaskbarOffsetX = 1200
	}
	switch strings.ToLower(strings.TrimSpace(c.TaskbarLayout)) {
	case "single_row", "compact_2row":
		c.TaskbarLayout = strings.ToLower(strings.TrimSpace(c.TaskbarLayout))
	default:
		c.TaskbarLayout = d.TaskbarLayout
	}
	c.TaskbarMetrics = normalizeStringList(c.TaskbarMetrics, d.TaskbarMetrics, true)

	if c.FloatOpacity <= 0 {
		c.FloatOpacity = d.FloatOpacity
	}
	if c.FloatOpacity < 0.35 {
		c.FloatOpacity = 0.35
	}
	if c.FloatOpacity > 1.0 {
		c.FloatOpacity = 1.0
	}
	c.FloatMetrics = normalizeStringList(c.FloatMetrics, d.FloatMetrics, true)
	c.FloatCollapsedMetrics = normalizeStringList(c.FloatCollapsedMetrics, d.FloatCollapsedMetrics, true)
	if len(c.FloatCollapsedMetrics) > 2 {
		c.FloatCollapsedMetrics = append([]string(nil), c.FloatCollapsedMetrics[:2]...)
	}

	switch strings.ToLower(strings.TrimSpace(c.GameHUDPosition)) {
	case "top_right", "bottom_left", "bottom_right", "top_left":
		c.GameHUDPosition = strings.ToLower(strings.TrimSpace(c.GameHUDPosition))
	default:
		c.GameHUDPosition = d.GameHUDPosition
	}
	switch strings.ToLower(strings.TrimSpace(c.GameHUDStyle)) {
	case "compact", "graph", "detailed":
		c.GameHUDStyle = strings.ToLower(strings.TrimSpace(c.GameHUDStyle))
	default:
		c.GameHUDStyle = d.GameHUDStyle
	}
	if c.GameHUDOpacity <= 0 {
		c.GameHUDOpacity = d.GameHUDOpacity
	}
	if c.GameHUDOpacity < 0.35 {
		c.GameHUDOpacity = 0.35
	}
	if c.GameHUDOpacity > 1.0 {
		c.GameHUDOpacity = 1.0
	}
	c.GameHUDMetrics = normalizeStringList(c.GameHUDMetrics, d.GameHUDMetrics, true)
	switch strings.ToLower(strings.TrimSpace(c.GameFPSPermissionMode)) {
	case "perflog_group", "temp_helper", "auto":
		c.GameFPSPermissionMode = strings.ToLower(strings.TrimSpace(c.GameFPSPermissionMode))
	default:
		c.GameFPSPermissionMode = d.GameFPSPermissionMode
	}
	c.GameWhitelist = normalizeStringList(c.GameWhitelist, nil, true)
	c.GameBlacklist = normalizeStringList(c.GameBlacklist, nil, true)

	switch strings.ToLower(strings.TrimSpace(c.SensorDownloadSource)) {
	case "ghproxy", "ghfast", "github", "auto":
		c.SensorDownloadSource = strings.ToLower(strings.TrimSpace(c.SensorDownloadSource))
	default:
		c.SensorDownloadSource = d.SensorDownloadSource
	}
	c.SensorCustomMirrorURL = strings.TrimSpace(c.SensorCustomMirrorURL)
}

func LoadPureMonitor(sec Section) PureMonitorConfig {
	cfg := DefaultPureMonitorConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureMonitor(sec Section, cfg PureMonitorConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

// PureFindConfig stores settings for PureFind instant global file & app search.
type PureFindConfig struct {
	EnableNTFS         bool     `json:"enableNtfs"`
	IncludeVolumes     []string `json:"includeVolumes,omitempty"`
	ExtraFolders       []string `json:"extraFolders,omitempty"`
	ExcludePatterns    []string `json:"excludePatterns"`
	ShowInLauncher     bool     `json:"showInLauncher"`
	LauncherMaxResults int      `json:"launcherMaxResults"`
	EnablePinyin       bool     `json:"enablePinyin"`
	ShowHidden         bool     `json:"showHidden"`
	SortBy             string   `json:"sortBy,omitempty"`
	SortDesc           bool     `json:"sortDesc"`
	WindowWidth        int      `json:"windowWidth,omitempty"`
	WindowHeight       int      `json:"windowHeight,omitempty"`
}

// DefaultPureFindConfig returns recommended defaults for PureFind.
func DefaultPureFindConfig() PureFindConfig {
	return PureFindConfig{
		EnableNTFS: true,
		ExcludePatterns: []string{
			"$recycle.bin",
			"system volume information",
			"winsxs",
			"node_modules",
			".git",
		},
		ShowInLauncher:     true,
		LauncherMaxResults: 6,
		EnablePinyin:       true,
		ShowHidden:         false,
		SortBy:             "relevance",
		SortDesc:           false,
		WindowWidth:        860,
		WindowHeight:       560,
	}
}

// Clone returns a deep copy of PureFindConfig.
func (c PureFindConfig) Clone() PureFindConfig {
	out := c
	out.IncludeVolumes = append([]string(nil), c.IncludeVolumes...)
	out.ExtraFolders = append([]string(nil), c.ExtraFolders...)
	if c.ExcludePatterns != nil {
		out.ExcludePatterns = append([]string(nil), c.ExcludePatterns...)
	}
	return out
}

// Equal reports whether c and other have equal fields.
func (c PureFindConfig) Equal(other PureFindConfig) bool {
	return c.EnableNTFS == other.EnableNTFS &&
		slices.Equal(c.IncludeVolumes, other.IncludeVolumes) &&
		slices.Equal(c.ExtraFolders, other.ExtraFolders) &&
		slices.Equal(c.ExcludePatterns, other.ExcludePatterns) &&
		c.ShowInLauncher == other.ShowInLauncher &&
		c.LauncherMaxResults == other.LauncherMaxResults &&
		c.EnablePinyin == other.EnablePinyin &&
		c.ShowHidden == other.ShowHidden &&
		c.SortBy == other.SortBy &&
		c.SortDesc == other.SortDesc &&
		c.WindowWidth == other.WindowWidth &&
		c.WindowHeight == other.WindowHeight
}

// Normalize clamps PureFindConfig fields into supported ranges.
func (c *PureFindConfig) Normalize() {
	d := DefaultPureFindConfig()

	var vols []string
	seenVol := make(map[string]bool)
	for _, raw := range c.IncludeVolumes {
		s := strings.ToUpper(strings.TrimSpace(raw))
		s = strings.TrimSuffix(s, `\`)
		s = strings.TrimSuffix(s, `:`)
		if len(s) != 1 || s[0] < 'A' || s[0] > 'Z' {
			continue
		}
		if !seenVol[s] {
			seenVol[s] = true
			vols = append(vols, s)
		}
	}
	slices.Sort(vols)
	c.IncludeVolumes = vols
	c.ExtraFolders = normalizeStringList(c.ExtraFolders, nil, false)
	if c.ExcludePatterns == nil {
		c.ExcludePatterns = d.ExcludePatterns
	} else {
		cleaned := normalizeStringList(c.ExcludePatterns, nil, true)
		if cleaned == nil {
			cleaned = []string{}
		}
		c.ExcludePatterns = cleaned
	}

	if c.LauncherMaxResults <= 0 {
		c.LauncherMaxResults = d.LauncherMaxResults
	}
	if c.LauncherMaxResults > 15 {
		c.LauncherMaxResults = 15
	}
	switch strings.ToLower(strings.TrimSpace(c.SortBy)) {
	case "relevance", "name", "path", "size", "mtime":
		c.SortBy = strings.ToLower(strings.TrimSpace(c.SortBy))
	default:
		c.SortBy = d.SortBy
	}
	if c.WindowWidth <= 0 {
		c.WindowWidth = d.WindowWidth
	}
	if c.WindowWidth < 640 {
		c.WindowWidth = 640
	}
	if c.WindowWidth > 1920 {
		c.WindowWidth = 1920
	}
	if c.WindowHeight <= 0 {
		c.WindowHeight = d.WindowHeight
	}
	if c.WindowHeight < 420 {
		c.WindowHeight = 420
	}
	if c.WindowHeight > 1200 {
		c.WindowHeight = 1200
	}
}

func LoadPureFind(sec Section) PureFindConfig {
	cfg := DefaultPureFindConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

func SavePureFind(sec Section, cfg PureFindConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

// PureTuneConfig stores settings for PureTune system and Microsoft Edge optimization.
type PureTuneConfig struct {
	DefaultPreset         string `json:"defaultPreset"`         // "recommended" | "deep"
	ShowApplyNotification bool   `json:"showApplyNotification"` // emit in-app notification after apply/restore
	WindowWidth           int    `json:"windowWidth,omitempty"`
	WindowHeight          int    `json:"windowHeight,omitempty"`
}

// DefaultPureTuneConfig returns recommended defaults for PureTune.
func DefaultPureTuneConfig() PureTuneConfig {
	return PureTuneConfig{
		DefaultPreset:         "recommended",
		ShowApplyNotification: true,
		WindowWidth:           920,
		WindowHeight:          640,
	}
}

// Clone returns a copy of PureTuneConfig.
func (c PureTuneConfig) Clone() PureTuneConfig {
	return c
}

// Equal reports whether two PureTuneConfig values are identical.
func (c PureTuneConfig) Equal(other PureTuneConfig) bool {
	return c == other
}

// Normalize clamps PureTuneConfig fields into supported ranges.
func (c *PureTuneConfig) Normalize() {
	d := DefaultPureTuneConfig()
	switch strings.ToLower(strings.TrimSpace(c.DefaultPreset)) {
	case "recommended", "deep":
		c.DefaultPreset = strings.ToLower(strings.TrimSpace(c.DefaultPreset))
	default:
		c.DefaultPreset = d.DefaultPreset
	}
	if c.WindowWidth <= 0 {
		c.WindowWidth = d.WindowWidth
	}
	if c.WindowWidth < 680 {
		c.WindowWidth = 680
	}
	if c.WindowWidth > 1920 {
		c.WindowWidth = 1920
	}
	if c.WindowHeight <= 0 {
		c.WindowHeight = d.WindowHeight
	}
	if c.WindowHeight < 480 {
		c.WindowHeight = 480
	}
	if c.WindowHeight > 1200 {
		c.WindowHeight = 1200
	}
}

// LoadPureTune reads PureTuneConfig from sec or returns normalized defaults.
func LoadPureTune(sec Section) PureTuneConfig {
	cfg := DefaultPureTuneConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

// SavePureTune normalizes and persists PureTuneConfig into sec.
func SavePureTune(sec Section, cfg PureTuneConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}

// PureEditConfig stores settings for the PureEdit code and Markdown editor.
type PureEditConfig struct {
	FontFamily           string   `json:"fontFamily,omitempty"`
	FontSize             float32  `json:"fontSize"`
	TabSize              int      `json:"tabSize"`
	UseSpaces            bool     `json:"useSpaces"`
	SoftWrap             bool     `json:"softWrap"`
	LineNumbers          bool     `json:"lineNumbers"`
	ShowWhitespace       bool     `json:"showWhitespace"`
	RestoreSession       bool     `json:"restoreSession"`
	DefaultMarkdownMode  string   `json:"defaultMarkdownMode"`  // "split" | "source" | "preview" | "focus"
	DefaultEncoding      string   `json:"defaultEncoding"`      // "utf-8" | "utf-8-bom" | "gb18030" | "utf-16le"
	DefaultEOL           string   `json:"defaultEol"`           // "crlf" | "lf"
	LargeFileThresholdMB int      `json:"largeFileThresholdMb"` // default 10, clamped 1..50
	RecentFiles          []string `json:"recentFiles,omitempty"`
	WindowWidth          int      `json:"windowWidth,omitempty"`
	WindowHeight         int      `json:"windowHeight,omitempty"`
}

// MaxRecentEditFiles caps the persisted recent-files list in PureEdit.
const MaxRecentEditFiles = 16

// DefaultPureEditConfig returns recommended defaults for PureEdit.
func DefaultPureEditConfig() PureEditConfig {
	return PureEditConfig{
		FontSize:             13.5,
		TabSize:              4,
		UseSpaces:            true,
		SoftWrap:             true,
		LineNumbers:          true,
		ShowWhitespace:       false,
		RestoreSession:       true,
		DefaultMarkdownMode:  "split",
		DefaultEncoding:      "utf-8",
		DefaultEOL:           "crlf",
		LargeFileThresholdMB: 10,
		WindowWidth:          1120,
		WindowHeight:         740,
	}
}

// Clone returns a deep copy of PureEditConfig.
func (c PureEditConfig) Clone() PureEditConfig {
	out := c
	if c.RecentFiles != nil {
		out.RecentFiles = append([]string(nil), c.RecentFiles...)
	}
	return out
}

// Equal reports whether two PureEditConfig values are identical.
func (c PureEditConfig) Equal(other PureEditConfig) bool {
	if c.FontFamily != other.FontFamily ||
		c.FontSize != other.FontSize ||
		c.TabSize != other.TabSize ||
		c.UseSpaces != other.UseSpaces ||
		c.SoftWrap != other.SoftWrap ||
		c.LineNumbers != other.LineNumbers ||
		c.ShowWhitespace != other.ShowWhitespace ||
		c.RestoreSession != other.RestoreSession ||
		c.DefaultMarkdownMode != other.DefaultMarkdownMode ||
		c.DefaultEncoding != other.DefaultEncoding ||
		c.DefaultEOL != other.DefaultEOL ||
		c.LargeFileThresholdMB != other.LargeFileThresholdMB ||
		c.WindowWidth != other.WindowWidth ||
		c.WindowHeight != other.WindowHeight {
		return false
	}
	return slices.Equal(c.RecentFiles, other.RecentFiles)
}

// Normalize clamps PureEditConfig fields into valid ranges.
func (c *PureEditConfig) Normalize() {
	d := DefaultPureEditConfig()
	c.FontFamily = strings.TrimSpace(c.FontFamily)
	if c.FontSize <= 0 {
		c.FontSize = d.FontSize
	}
	if c.FontSize < 10 {
		c.FontSize = 10
	}
	if c.FontSize > 28 {
		c.FontSize = 28
	}
	if c.TabSize <= 0 {
		c.TabSize = d.TabSize
	}
	if c.TabSize < 2 {
		c.TabSize = 2
	}
	if c.TabSize > 8 {
		c.TabSize = 8
	}
	switch strings.ToLower(strings.TrimSpace(c.DefaultMarkdownMode)) {
	case "split", "source", "preview", "focus":
		c.DefaultMarkdownMode = strings.ToLower(strings.TrimSpace(c.DefaultMarkdownMode))
	default:
		c.DefaultMarkdownMode = d.DefaultMarkdownMode
	}
	switch strings.ToLower(strings.TrimSpace(c.DefaultEncoding)) {
	case "utf-8", "utf-8-bom", "gb18030", "utf-16le", "utf-16be":
		c.DefaultEncoding = strings.ToLower(strings.TrimSpace(c.DefaultEncoding))
	default:
		c.DefaultEncoding = d.DefaultEncoding
	}
	switch strings.ToLower(strings.TrimSpace(c.DefaultEOL)) {
	case "crlf", "lf":
		c.DefaultEOL = strings.ToLower(strings.TrimSpace(c.DefaultEOL))
	default:
		c.DefaultEOL = d.DefaultEOL
	}
	if c.LargeFileThresholdMB <= 0 {
		c.LargeFileThresholdMB = d.LargeFileThresholdMB
	}
	if c.LargeFileThresholdMB < 1 {
		c.LargeFileThresholdMB = 1
	}
	if c.LargeFileThresholdMB > 50 {
		c.LargeFileThresholdMB = 50
	}
	if len(c.RecentFiles) > 0 {
		seen := make(map[string]bool, len(c.RecentFiles))
		clean := make([]string, 0, min(len(c.RecentFiles), MaxRecentEditFiles))
		for _, p := range c.RecentFiles {
			trimmed := strings.TrimSpace(p)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(filepath.Clean(trimmed))
			if seen[key] {
				continue
			}
			seen[key] = true
			clean = append(clean, trimmed)
			if len(clean) >= MaxRecentEditFiles {
				break
			}
		}
		c.RecentFiles = clean
	}
	if c.WindowWidth <= 0 {
		c.WindowWidth = d.WindowWidth
	}
	if c.WindowWidth < 680 {
		c.WindowWidth = 680
	}
	if c.WindowWidth > 2560 {
		c.WindowWidth = 2560
	}
	if c.WindowHeight <= 0 {
		c.WindowHeight = d.WindowHeight
	}
	if c.WindowHeight < 460 {
		c.WindowHeight = 460
	}
	if c.WindowHeight > 1600 {
		c.WindowHeight = 1600
	}
}

// LoadPureEdit reads PureEditConfig from sec or returns normalized defaults.
func LoadPureEdit(sec Section) PureEditConfig {
	cfg := DefaultPureEditConfig()
	if sec != nil {
		_ = sec.Load(&cfg)
	}
	cfg.Normalize()
	return cfg
}

// SavePureEdit normalizes and persists PureEditConfig into sec.
func SavePureEdit(sec Section, cfg PureEditConfig) error {
	cfg.Normalize()
	return sec.Save(cfg)
}
