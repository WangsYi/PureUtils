package engine

import (
	"math"
	"strings"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
)

// Preset defines recording/export targets tuned for instant sharing (especially WeChat).
type Preset struct {
	ID          string
	Format      string // "mp4" | "gif"
	MaxBytes    int64  // 0 means unlimited
	TargetFPS   int
	MaxWidth    int
	MaxHeight   int
	AudioKbps   int
	WeChatReady bool
}

// Title returns the localized human-readable preset name.
func (p Preset) Title() string {
	switch p.ID {
	case config.RecordPresetWeChatVideo24M:
		return i18n.S("微信视频 · ≤24MB", "WeChat Video · ≤24MB")
	case config.RecordPresetWeChatVideo95M:
		return i18n.S("微信大视频 · ≤95MB", "WeChat HD · ≤95MB")
	case config.RecordPresetWeChatGIF1M:
		return i18n.S("微信动图/表情 · ≤980KB", "WeChat Auto-GIF · ≤980KB")
	case config.RecordPresetWeChatGIF5M:
		return i18n.S("清晰动图 · ≤4.8MB", "Clear GIF · ≤4.8MB")
	case config.RecordPresetArchive60FPS:
		return i18n.S("高清原画 · 60fps", "Lossless 60fps MP4")
	default:
		return p.ID
	}
}

// ShortTitle returns a compact label for tight pill buttons.
func (p Preset) ShortTitle() string {
	switch p.ID {
	case config.RecordPresetWeChatVideo24M:
		return i18n.S("微信 ≤24M", "WeChat 24M")
	case config.RecordPresetWeChatVideo95M:
		return i18n.S("大视频 95M", "HD ≤95M")
	case config.RecordPresetWeChatGIF1M:
		return i18n.S("动图 ≤1M", "GIF ≤1M")
	case config.RecordPresetWeChatGIF5M:
		return i18n.S("动图 ≤5M", "GIF ≤5M")
	case config.RecordPresetArchive60FPS:
		return i18n.S("原画 60fps", "Archive 60p")
	default:
		return p.ID
	}
}

// Summary returns a concise localized description of compatibility rules.
func (p Preset) Summary() string {
	switch p.ID {
	case config.RecordPresetWeChatVideo24M:
		return i18n.S("H.264 1080p MP4，24MB 内免微信二次压缩", "H.264 MP4 under 24MB to skip WeChat recompression")
	case config.RecordPresetWeChatVideo95M:
		return i18n.S("H.264 60fps MP4，95MB 内适配较长高清发送", "H.264 60fps MP4 under 95MB for longer HD clips")
	case config.RecordPresetWeChatGIF1M:
		return i18n.S("980KB 内自动播放 GIF，可直接存为微信表情", "Under 980KB for auto-play and custom WeChat stickers")
	case config.RecordPresetWeChatGIF5M:
		return i18n.S("4.8MB 内高清 GIF，适合演示教程与论坛贴图", "Crisp palette GIF under 4.8MB for tutorials")
	case config.RecordPresetArchive60FPS:
		return i18n.S("不限体积高码率 60fps 存档，录后可随时转微信版", "High-quality 60fps archive; convert to WeChat anytime")
	default:
		return ""
	}
}

var builtinPresets = []Preset{
	{
		ID:          config.RecordPresetWeChatVideo24M,
		Format:      "mp4",
		MaxBytes:    24 * 1024 * 1024,
		TargetFPS:   30,
		MaxWidth:    1920,
		MaxHeight:   1080,
		AudioKbps:   128,
		WeChatReady: true,
	},
	{
		ID:          config.RecordPresetWeChatVideo95M,
		Format:      "mp4",
		MaxBytes:    95 * 1024 * 1024,
		TargetFPS:   60,
		MaxWidth:    1920,
		MaxHeight:   1080,
		AudioKbps:   128,
		WeChatReady: true,
	},
	{
		ID:          config.RecordPresetWeChatGIF1M,
		Format:      "gif",
		MaxBytes:    980 * 1024,
		TargetFPS:   12,
		MaxWidth:    960,
		MaxHeight:   960,
		AudioKbps:   0,
		WeChatReady: true,
	},
	{
		ID:          config.RecordPresetWeChatGIF5M,
		Format:      "gif",
		MaxBytes:    4800 * 1024,
		TargetFPS:   15,
		MaxWidth:    2560,
		MaxHeight:   2560,
		AudioKbps:   0,
		WeChatReady: true,
	},
	{
		ID:          config.RecordPresetArchive60FPS,
		Format:      "mp4",
		MaxBytes:    0,
		TargetFPS:   60,
		MaxWidth:    3840,
		MaxHeight:   2160,
		AudioKbps:   192,
		WeChatReady: false,
	},
}

// AllPresets returns a copy of the 5 built-in presets in display order.
func AllPresets() []Preset {
	return append([]Preset(nil), builtinPresets...)
}

// PresetByID looks up a built-in preset by ID, falling back to WeChat Video <=24MB.
func PresetByID(id string) Preset {
	norm := strings.TrimSpace(id)
	for _, p := range builtinPresets {
		if p.ID == norm {
			return p
		}
	}
	return builtinPresets[0]
}

// MediaInfo holds container and stream attributes parsed from an intermediate or final file.
type MediaInfo struct {
	Width       int
	Height      int
	FPS         float64
	DurationSec float64
	SizeBytes   int64
	VideoCodec  string
	PixFmt      string
	AudioCodec  string
	HasAudio    bool
	FastStart   bool
}

// MP4TranscodePlan describes the exact target parameters for an MP4 export pass.
type MP4TranscodePlan struct {
	Width     int
	Height    int
	FPS       int
	VideoKbps int // 0 means CRF mode
	AudioKbps int // 0 means mute / omit audio
	CRF       int // used when VideoKbps == 0
}

// GIFTranscodePlan describes a single palettegen/paletteuse GIF export attempt.
type GIFTranscodePlan struct {
	MaxSide   int
	Width     int
	Height    int
	FPS       int
	MaxColors int
}

// EvenFloor rounds v down to the nearest even integer >= 2.
func EvenFloor(v int) int {
	if v < 2 {
		return 2
	}
	return v &^ 1
}

// FitEvenBounds scales (srcW, srcH) proportionally so it fits inside (maxW, maxH)
// without upscaling, and guarantees both output dimensions are positive even integers.
func FitEvenBounds(srcW, srcH, maxW, maxH int) (int, int) {
	if srcW <= 0 || srcH <= 0 {
		w := EvenFloor(max(2, min(maxW, 1280)))
		h := EvenFloor(max(2, min(maxH, 720)))
		return w, h
	}
	w, h := float64(srcW), float64(srcH)
	if maxW > 0 && w > float64(maxW) {
		scale := float64(maxW) / w
		w *= scale
		h *= scale
	}
	if maxH > 0 && h > float64(maxH) {
		scale := float64(maxH) / h
		w *= scale
		h *= scale
	}
	return EvenFloor(int(math.Floor(w + 0.5))), EvenFloor(int(math.Floor(h + 0.5)))
}

// FitGIFEvenBounds scales (srcW, srcH) so max(width, height) <= maxSide without upscaling.
func FitGIFEvenBounds(srcW, srcH, maxSide int) (int, int) {
	if maxSide <= 0 {
		maxSide = 360
	}
	return FitEvenBounds(srcW, srcH, maxSide, maxSide)
}

// IsMP4Compliant reports whether an already-recorded MP4 satisfies the preset constraints
// cleanly without needing a re-encode pass.
func IsMP4Compliant(info MediaInfo, preset Preset) bool {
	if preset.Format != "mp4" {
		return false
	}
	if info.Width <= 0 || info.Height <= 0 || info.Width%2 != 0 || info.Height%2 != 0 {
		return false
	}
	if preset.MaxWidth > 0 && info.Width > preset.MaxWidth {
		return false
	}
	if preset.MaxHeight > 0 && info.Height > preset.MaxHeight {
		return false
	}
	if !strings.EqualFold(info.VideoCodec, "h264") {
		return false
	}
	if !strings.EqualFold(info.PixFmt, "yuv420p") {
		return false
	}
	if info.HasAudio && !strings.EqualFold(info.AudioCodec, "aac") && info.AudioCodec != "" {
		return false
	}
	if preset.MaxBytes > 0 && (info.SizeBytes <= 0 || info.SizeBytes > preset.MaxBytes) {
		return false
	}
	return info.FastStart
}

// ComputeMP4Plan calculates target resolution, CFR FPS, and bitrate to hit preset limits cleanly.
func ComputeMP4Plan(srcW, srcH, srcFPS int, durSec float64, preset Preset, hasAudio bool, safetyFactor float64) MP4TranscodePlan {
	if safetyFactor <= 0 || safetyFactor > 0.98 {
		safetyFactor = 0.92
	}
	if durSec < 0.5 {
		durSec = 0.5
	}
	fps := preset.TargetFPS
	if fps <= 0 {
		fps = 30
	}
	if srcFPS > 0 && srcFPS < fps {
		fps = srcFPS
	}

	maxW, maxH := preset.MaxWidth, preset.MaxHeight
	if maxW <= 0 {
		maxW = 1920
	}
	if maxH <= 0 {
		maxH = 1080
	}

	// Unlimited archive mode uses visually lossless CRF 16.
	if preset.MaxBytes <= 0 {
		w, h := FitEvenBounds(srcW, srcH, maxW, maxH)
		ak := 0
		if hasAudio {
			ak = preset.AudioKbps
			if ak <= 0 {
				ak = 192
			}
		}
		return MP4TranscodePlan{
			Width:     w,
			Height:    h,
			FPS:       fps,
			VideoKbps: 0,
			AudioKbps: ak,
			CRF:       16,
		}
	}

	totalKbps := (float64(preset.MaxBytes) * 8.0 * safetyFactor) / (durSec * 1000.0)
	ak := 0
	if hasAudio {
		ak = preset.AudioKbps
		if ak <= 0 {
			ak = 128
		}
		switch {
		case totalKbps < 450:
			ak = 64
		case totalKbps < 900 && ak > 96:
			ak = 96
		}
	}

	vk := int(math.Floor(totalKbps)) - ak
	if vk < 180 {
		vk = 180
	}
	if vk > 16000 {
		vk = 16000
	}

	// Preserve full resolution first: step down frame rate before ever downscaling pixels.
	if vk < 1200 && fps > 24 {
		fps = 24
	}
	if vk < 650 {
		maxW = min(maxW, 1280)
		maxH = min(maxH, 720)
		if fps > 24 {
			fps = 24
		}
	}
	if vk < 380 {
		maxW = min(maxW, 960)
		maxH = min(maxH, 540)
		if fps > 20 {
			fps = 20
		}
	}
	if vk < 240 {
		maxW = min(maxW, 854)
		maxH = min(maxH, 480)
		if fps > 15 {
			fps = 15
		}
	}

	w, h := FitEvenBounds(srcW, srcH, maxW, maxH)
	return MP4TranscodePlan{
		Width:     w,
		Height:    h,
		FPS:       fps,
		VideoKbps: vk,
		AudioKbps: ak,
		CRF:       18,
	}
}

// ComputeGIFPlans builds a resolution-first sequence of palette GIF attempts that respect preset limits.
// Native source resolution is tried first across FPS/palette tiers before scaling down pixels.
func ComputeGIFPlans(srcW, srcH int, durSec float64, preset Preset) []GIFTranscodePlan {
	type tier struct {
		maxSide   int
		fps       int
		maxColors int
	}

	nat := max(EvenFloor(srcW), EvenFloor(srcH))
	if srcW <= 0 || srcH <= 0 {
		nat = preset.MaxWidth
		if nat <= 0 {
			nat = 1280
		}
	}

	var tiers []tier
	if preset.MaxBytes > 0 && preset.MaxBytes <= 1500*1024 {
		nat1m := min(nat, 960)
		if !(durSec > 12 || (durSec > 8 && nat > 1280)) {
			tiers = append(tiers, tier{maxSide: nat1m, fps: 12, maxColors: 256})
		}
		if nat1m <= 720 && durSec <= 18 {
			tiers = append(tiers, tier{maxSide: nat1m, fps: 10, maxColors: 256})
		}
		if durSec <= 20 {
			tiers = append(tiers, tier{maxSide: nat1m, fps: 8, maxColors: 192})
		}
		if nat1m > 640 && durSec <= 25 {
			tiers = append(tiers, tier{maxSide: 640, fps: 10, maxColors: 256})
		}
		tiers = append(tiers,
			tier{maxSide: min(nat, 480), fps: 8, maxColors: 192},
			tier{maxSide: min(nat, 360), fps: 8, maxColors: 128},
			tier{maxSide: min(nat, 260), fps: 6, maxColors: 96},
		)
	} else {
		nat5m := min(nat, 2560)
		if !(durSec > 25 && nat5m > 1440) {
			tiers = append(tiers, tier{maxSide: nat5m, fps: 15, maxColors: 256})
		}
		if !(durSec > 45 && nat5m > 1600) {
			tiers = append(tiers, tier{maxSide: nat5m, fps: 10, maxColors: 256})
		}
		tiers = append(tiers, tier{maxSide: nat5m, fps: 8, maxColors: 192})
		if nat5m > 1280 {
			tiers = append(tiers, tier{maxSide: 1280, fps: 10, maxColors: 256})
		}
		if nat5m > 960 {
			tiers = append(tiers, tier{maxSide: 960, fps: 8, maxColors: 192})
		}
		if nat5m > 720 {
			tiers = append(tiers, tier{maxSide: 720, fps: 8, maxColors: 128})
		}
		tiers = append(tiers, tier{maxSide: min(nat5m, 520), fps: 6, maxColors: 96})
	}

	type planKey struct {
		w, h, fps, colors int
	}
	seen := make(map[planKey]struct{}, len(tiers))
	out := make([]GIFTranscodePlan, 0, len(tiers))
	for _, t := range tiers {
		w, h := FitGIFEvenBounds(srcW, srcH, t.maxSide)
		key := planKey{w: w, h: h, fps: t.fps, colors: t.maxColors}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, GIFTranscodePlan{
			MaxSide:   t.maxSide,
			Width:     w,
			Height:    h,
			FPS:       t.fps,
			MaxColors: t.maxColors,
		})
	}
	return out
}
