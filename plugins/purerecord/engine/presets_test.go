package engine

import (
	"math"
	"testing"

	"pureutils/pkg/purekit/config"
)

func TestPresetsAndEvenRounding(t *testing.T) {
	all := AllPresets()
	if len(all) != 5 {
		t.Fatalf("len(AllPresets()) = %d, want 5", len(all))
	}
	if p := PresetByID("nonexistent"); p.ID != config.RecordPresetWeChatVideo24M {
		t.Fatalf("fallback preset = %q, want %q", p.ID, config.RecordPresetWeChatVideo24M)
	}
	for _, p := range all {
		if p.Title() == "" || p.ShortTitle() == "" || p.Summary() == "" {
			t.Fatalf("preset %q has empty localization fields", p.ID)
		}
	}

	if EvenFloor(1919) != 1918 || EvenFloor(1) != 2 || EvenFloor(-4) != 2 {
		t.Fatalf("EvenFloor failed")
	}
	w, h := FitEvenBounds(2561, 1441, 1920, 1080)
	if w%2 != 0 || h%2 != 0 || w > 1920 || h > 1080 {
		t.Fatalf("FitEvenBounds = %dx%d", w, h)
	}
}

func TestComputeMP4PlanAdaptiveBitrateAndDownscale(t *testing.T) {
	p24 := PresetByID(config.RecordPresetWeChatVideo24M)

	shortPlan := ComputeMP4Plan(1920, 1080, 60, 10, p24, true, 0.92)
	if shortPlan.Width != 1920 || shortPlan.Height != 1080 || shortPlan.FPS != 30 {
		t.Fatalf("short 10s plan = %+v", shortPlan)
	}
	if shortPlan.VideoKbps < 10000 || shortPlan.AudioKbps != 128 {
		t.Fatalf("short 10s bitrates = %+v", shortPlan)
	}

	// 4min 1080p clip in 24MB should keep 100% native 1920x1080 while stepping FPS down to 24.
	longPlan := ComputeMP4Plan(1920, 1080, 60, 240, p24, true, 0.92)
	if longPlan.Width != 1920 || longPlan.Height != 1080 || longPlan.FPS != 24 || longPlan.AudioKbps > 96 {
		t.Fatalf("expected 4min plan to preserve 1080p @ 24fps: %+v", longPlan)
	}

	// 6min 1080p clip (vk < 650) steps resolution cleanly to <= 720p.
	veryLongPlan := ComputeMP4Plan(1920, 1080, 60, 360, p24, true, 0.92)
	if veryLongPlan.Width > 1280 || veryLongPlan.Height > 720 || veryLongPlan.Width%2 != 0 || veryLongPlan.Height%2 != 0 {
		t.Fatalf("expected 6min plan to downscale cleanly: %+v", veryLongPlan)
	}

	extremePlan := ComputeMP4Plan(1920, 1080, 60, 720, p24, true, 0.92)
	if extremePlan.Width > 854 || extremePlan.Height > 480 || extremePlan.FPS > 15 || extremePlan.VideoKbps < 180 {
		t.Fatalf("extreme 12min plan = %+v", extremePlan)
	}

	arch := PresetByID(config.RecordPresetArchive60FPS)
	archPlan := ComputeMP4Plan(2561, 1441, 60, 120, arch, true, 0.92)
	if archPlan.VideoKbps != 0 || archPlan.CRF != 16 || archPlan.Width != 2560 || archPlan.Height != 1440 || archPlan.FPS != 60 {
		t.Fatalf("archive plan = %+v", archPlan)
	}
}

func TestComputeGIFPlansAndMP4Compliance(t *testing.T) {
	assertUniquePlans := func(name string, plans []GIFTranscodePlan, srcW, srcH int) {
		t.Helper()
		type k struct{ w, h, fps, colors int }
		seen := map[k]bool{}
		wantRatio := float64(srcW) / float64(srcH)
		for i, p := range plans {
			key := k{p.Width, p.Height, p.FPS, p.MaxColors}
			if seen[key] {
				t.Fatalf("%s duplicate plan at %d: %+v", name, i, p)
			}
			seen[key] = true
			if p.Width > srcW || p.Height > srcH || p.Width%2 != 0 || p.Height%2 != 0 {
				t.Fatalf("%s invalid bounds at %d: %+v (src=%dx%d)", name, i, p, srcW, srcH)
			}
			if ratio := float64(p.Width) / float64(p.Height); math.Abs(ratio-wantRatio) >= 0.02 {
				t.Fatalf("%s aspect distortion at %d: %+v (ratio=%.4f want=%.4f)", name, i, p, ratio, wantRatio)
			}
		}
	}

	gif1m := PresetByID(config.RecordPresetWeChatGIF1M)
	plansShort := ComputeGIFPlans(1920, 1080, 4, gif1m)
	if len(plansShort) < 6 || plansShort[0].MaxSide != 960 || plansShort[0].Width != 960 || plansShort[0].FPS != 12 ||
		plansShort[1].Width != 960 || plansShort[1].FPS != 8 || plansShort[2].Width != 640 {
		t.Fatalf("short 1080p 1MB GIF plans = %+v", plansShort)
	}
	assertUniquePlans("gif1m-1080p", plansShort, 1920, 1080)

	plans640 := ComputeGIFPlans(640, 480, 4, gif1m)
	if len(plans640) < 6 ||
		plans640[0].Width != 640 || plans640[0].Height != 480 || plans640[0].FPS != 12 ||
		plans640[1].Width != 640 || plans640[1].FPS != 10 ||
		plans640[2].Width != 640 || plans640[2].FPS != 8 ||
		plans640[3].Width != 480 {
		t.Fatalf("short 640x480 1MB GIF should exhaust native FPS tiers before scaling down: %+v", plans640)
	}
	assertUniquePlans("gif1m-640x480", plans640, 640, 480)

	plansLong := ComputeGIFPlans(1920, 1080, 20, gif1m)
	if len(plansLong) == 0 || plansLong[0].MaxSide > 960 || plansLong[0].FPS > 8 {
		t.Fatalf("20s 1080p 1MB clip should prune 960px@12fps tier: %+v", plansLong)
	}
	assertUniquePlans("gif1m-1080p-20s", plansLong, 1920, 1080)

	gif5m := PresetByID(config.RecordPresetWeChatGIF5M)
	plans5Short := ComputeGIFPlans(1920, 1080, 10, gif5m)
	if len(plans5Short) < 7 ||
		plans5Short[0].Width != 1920 || plans5Short[0].Height != 1080 || plans5Short[0].FPS != 15 ||
		plans5Short[1].Width != 1920 || plans5Short[1].FPS != 10 ||
		plans5Short[2].Width != 1920 || plans5Short[2].FPS != 8 ||
		plans5Short[3].Width != 1280 {
		t.Fatalf("short 1080p 5MB GIF should try native 1080p across 15/10/8fps before 720p: %+v", plans5Short)
	}
	assertUniquePlans("gif5m-1080p", plans5Short, 1920, 1080)

	plans1000 := ComputeGIFPlans(1000, 970, 24, gif5m)
	if len(plans1000) < 6 ||
		plans1000[0].Width != 1000 || plans1000[0].Height != 970 || plans1000[0].FPS != 15 ||
		plans1000[1].Width != 1000 || plans1000[1].FPS != 10 ||
		plans1000[2].Width != 1000 || plans1000[2].FPS != 8 ||
		plans1000[3].Width != 960 {
		t.Fatalf("24s 1000x970 5MB GIF should preserve native 1000x970 across tiers 0-2: %+v", plans1000)
	}
	assertUniquePlans("gif5m-1000x970", plans1000, 1000, 970)

	smallPlans := ComputeGIFPlans(480, 360, 10, gif5m)
	if len(smallPlans) == 0 || smallPlans[0].Width != 480 || smallPlans[0].Height != 360 {
		t.Fatalf("small 480x360 source should never upscale: %+v", smallPlans)
	}
	assertUniquePlans("gif5m-480x360", smallPlans, 480, 360)

	p24 := PresetByID(config.RecordPresetWeChatVideo24M)
	okInfo := MediaInfo{
		Width: 1280, Height: 720, FPS: 30, DurationSec: 12,
		SizeBytes: 8 * 1024 * 1024, VideoCodec: "h264", PixFmt: "yuv420p",
		AudioCodec: "aac", HasAudio: true, FastStart: true,
	}
	if !IsMP4Compliant(okInfo, p24) {
		t.Fatal("expected valid 8MB h264 yuv420p faststart MP4 to be compliant")
	}
	oversized := okInfo
	oversized.SizeBytes = 26 * 1024 * 1024
	if IsMP4Compliant(oversized, p24) {
		t.Fatal("26MB file must not pass 24MB WeChat preset compliance")
	}
	noFastStart := okInfo
	noFastStart.FastStart = false
	if IsMP4Compliant(noFastStart, p24) {
		t.Fatal("MP4 without faststart must not pass compliance")
	}
}
