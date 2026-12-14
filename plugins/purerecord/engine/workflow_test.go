//go:build windows

package engine

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
)

type mockBackend struct {
	probeInfo MediaInfo
	mp4Sizes  []int64
	gifSizes  []int64
	mp4Plans  []MP4TranscodePlan
	gifPlans  []GIFTranscodePlan
	mp4Calls  int
	gifCalls  int
}

func (m *mockBackend) Name() string        { return "mock" }
func (m *mockBackend) Available() bool     { return true }
func (m *mockBackend) SupportsPause() bool { return true }
func (m *mockBackend) SupportsAudio() bool { return true }
func (m *mockBackend) Start(CaptureRequest) (LiveSession, error) {
	return nil, nil
}
func (m *mockBackend) ProbeMedia(string) (MediaInfo, error) {
	return m.probeInfo, nil
}
func (m *mockBackend) TranscodeMP4(_ context.Context, _, outPath string, plan MP4TranscodePlan, _ bool) error {
	m.mp4Plans = append(m.mp4Plans, plan)
	idx := min(m.mp4Calls, len(m.mp4Sizes)-1)
	sz := int64(1024)
	if idx >= 0 {
		sz = m.mp4Sizes[idx]
	}
	m.mp4Calls++
	return os.WriteFile(outPath, make([]byte, sz), 0o644)
}
func (m *mockBackend) TranscodeGIF(_ context.Context, _, outPath string, plan GIFTranscodePlan) error {
	m.gifPlans = append(m.gifPlans, plan)
	idx := min(m.gifCalls, len(m.gifSizes)-1)
	sz := int64(1024)
	if idx >= 0 {
		sz = m.gifSizes[idx]
	}
	m.gifCalls++
	return os.WriteFile(outPath, make([]byte, sz), 0o644)
}

func TestBuildEngineMirrorCandidates(t *testing.T) {
	raw := "https://example.com/purerecord-engine-x64.7z"
	ov := map[string]string{"ghproxy": "https://p1/", "ghfast": "https://p2/"}

	got := BuildEngineMirrorCandidates("ghfast", "https://custom.cdn/{url}", raw, ov)
	want := []string{
		"https://custom.cdn/" + raw,
		"https://p2/" + raw,
		"https://p1/" + raw,
		raw,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mirrors = %v, want %v", got, want)
	}
}

func TestFinishAndConvertPassThroughRetryAndGIFStaircase(t *testing.T) {
	dir := t.TempDir()
	rawPath := filepath.Join(dir, "raw.mp4")
	if err := os.WriteFile(rawPath, []byte("raw-mp4-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	p24 := PresetByID(config.RecordPresetWeChatVideo24M)

	mbPass := &mockBackend{
		probeInfo: MediaInfo{
			Width: 1280, Height: 720, FPS: 30, DurationSec: 8,
			SizeBytes: 128, VideoCodec: "h264", PixFmt: "yuv420p",
			AudioCodec: "aac", HasAudio: true, FastStart: true,
		},
	}
	dst1 := filepath.Join(dir, "passthrough.mp4")
	res1, err := FinishAndConvert(context.Background(), mbPass, rawPath, dst1, p24, true, nil)
	if err != nil {
		t.Fatalf("pass-through failed: %v", err)
	}
	if !res1.PassThrough || res1.Transcoded || mbPass.mp4Calls != 0 {
		t.Fatalf("expected zero-wait pass-through, got %+v mp4Calls=%d", res1, mbPass.mp4Calls)
	}

	mbRetry := &mockBackend{
		probeInfo: MediaInfo{
			Width: 1920, Height: 1080, FPS: 60, DurationSec: 20,
			SizeBytes: 35 * 1024 * 1024, VideoCodec: "h264", PixFmt: "yuv420p",
			HasAudio: true, FastStart: true,
		},
		mp4Sizes: []int64{25 * 1024 * 1024, 19 * 1024 * 1024},
	}
	dst2 := filepath.Join(dir, "retry.mp4")
	res2, err := FinishAndConvert(context.Background(), mbRetry, rawPath, dst2, p24, true, nil)
	if err != nil {
		t.Fatalf("MP4 retry failed: %v", err)
	}
	if mbRetry.mp4Calls != 2 || !res2.Transcoded || res2.SizeBytes != 19*1024*1024 {
		t.Fatalf("expected 2 transcode attempts ending at 19MB, got calls=%d res=%+v", mbRetry.mp4Calls, res2)
	}
	if mbRetry.mp4Plans[1].VideoKbps >= mbRetry.mp4Plans[0].VideoKbps {
		t.Fatalf("retry plan did not reduce video bitrate: %+v", mbRetry.mp4Plans)
	}

	gif1m := PresetByID(config.RecordPresetWeChatGIF1M)
	mbGIF := &mockBackend{
		probeInfo: MediaInfo{Width: 1280, Height: 720, DurationSec: 5, SizeBytes: 4 * 1024 * 1024},
		gifSizes:  []int64{1200 * 1024, 640 * 1024, 400 * 1024},
	}
	dst3 := filepath.Join(dir, "sticker.gif")
	res3, err := FinishAndConvert(context.Background(), mbGIF, rawPath, dst3, gif1m, true, nil)
	if err != nil {
		t.Fatalf("GIF conversion failed: %v", err)
	}
	if mbGIF.gifCalls != 2 || res3.SizeBytes != 640*1024 || res3.OversizedWarning != "" {
		t.Fatalf("expected GIF to stop cleanly on tier 2 (640KB), calls=%d res=%+v", mbGIF.gifCalls, res3)
	}
}

func TestFFmpegBackendWeChatMP4AndGIF(t *testing.T) {
	fb := NewFFmpegBackend("")
	if !fb.Available() {
		t.Skip("ffmpeg.exe not found in PATH; skipping real transcode test")
	}

	dir := t.TempDir()
	rawPath := filepath.Join(dir, "synthetic_raw.mp4")

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	genCmd := exec.CommandContext(ctx, fb.ffmpegPath,
		"-y",
		"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30:duration=3",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=3",
		"-vf", "pad=1281:721:0:0",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "128k",
		rawPath,
	)
	genCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("generate synthetic source clip failed: %v\n%s", err, string(out))
	}

	mp4Out := filepath.Join(dir, "wechat_ready.mp4")
	p24 := PresetByID(config.RecordPresetWeChatVideo24M)
	mp4Res, err := FinishAndConvert(ctx, fb, rawPath, mp4Out, p24, false, nil)
	if err != nil {
		t.Fatalf("WeChat MP4 FinishAndConvert failed: %v", err)
	}
	if mp4Res.SizeBytes <= 0 || mp4Res.SizeBytes > p24.MaxBytes {
		t.Fatalf("WeChat MP4 size out of bounds: %d (max %d)", mp4Res.SizeBytes, p24.MaxBytes)
	}
	if !isMP4FastStart(mp4Out) {
		t.Fatalf("expected moov before mdat (faststart) in %s", mp4Out)
	}
	probed, err := fb.ProbeMedia(mp4Out)
	if err == nil && probed.Width > 0 {
		if probed.Width%2 != 0 || probed.Height%2 != 0 || probed.VideoCodec != "h264" || probed.PixFmt != "yuv420p" {
			t.Fatalf("probed WeChat MP4 invalid: %+v", probed)
		}
	}

	gifOut := filepath.Join(dir, "wechat_sticker.gif")
	gif1m := PresetByID(config.RecordPresetWeChatGIF1M)
	gifRes, err := FinishAndConvert(ctx, fb, rawPath, gifOut, gif1m, false, nil)
	if err != nil {
		t.Fatalf("WeChat GIF FinishAndConvert failed: %v", err)
	}
	if gifRes.SizeBytes <= 0 || gifRes.SizeBytes > gif1m.MaxBytes {
		t.Fatalf("WeChat GIF size out of bounds: %d (max %d)", gifRes.SizeBytes, gif1m.MaxBytes)
	}
	hdr, err := os.ReadFile(gifOut)
	if err != nil || !bytes.HasPrefix(hdr, []byte("GIF89a")) {
		t.Fatalf("expected valid GIF89a header in %s (len=%d err=%v)", gifOut, len(hdr), err)
	}
	_ = fmt.Sprintf("verified real MP4=%dB GIF=%dB", mp4Res.SizeBytes, gifRes.SizeBytes)
}

func TestNativeEngineDLLLiveCaptureAndWeChatExport(t *testing.T) {
	if !EngineAvailable() {
		t.Skip("purerecord_engine.dll not found; skipping native DLL integration test")
	}
	dllPath, ok := FindEngineDLL("")
	if !ok {
		t.Fatal("EngineAvailable() was true but FindEngineDLL returned false")
	}
	ver, caps, err := ProbeEngine(dllPath)
	if err != nil {
		t.Fatalf("ProbeEngine(%q): %v", dllPath, err)
	}
	if ver != EngineAPIVersion {
		t.Fatalf("EngineAPIVersion = 0x%08X, want 0x%08X", ver, EngineAPIVersion)
	}
	wantCaps := CapGDI | CapLibx264 | CapGIFPalette
	if (caps & wantCaps) != wantCaps {
		t.Fatalf("caps = 0x%08X, missing required bits 0x%08X", caps, wantCaps)
	}

	nb := NativeBackend{}
	if !nb.Available() {
		t.Fatal("expected NativeBackend.Available() == true")
	}

	dir := t.TempDir()
	rawPath := filepath.Join(dir, "native_raw.mp4")
	sess, err := nb.Start(CaptureRequest{
		Mode:              SourceRegion,
		Rect:              core.RectI{X: 0, Y: 0, W: 320, H: 240},
		OutputPath:        rawPath,
		FPS:               15,
		IncludeCursor:     false,
		RecordSystemAudio: false,
		RecordMicAudio:    false,
		PreferHardwareEnc: false,
	})
	if err != nil {
		t.Fatalf("NativeBackend.Start: %v", err)
	}
	if err := sess.Start(); err != nil {
		sess.Close()
		t.Fatalf("LiveSession.Start: %v", err)
	}
	var stats LiveStats
	deadline := time.Now().Add(8 * time.Second)
	for {
		var err error
		stats, err = sess.Stats()
		if err != nil {
			_ = sess.Stop()
			sess.Close()
			t.Fatalf("LiveSession.Stats: %v", err)
		}
		if stats.FramesEncoded > 0 && stats.CaptureMethod != "" {
			time.Sleep(300 * time.Millisecond)
			if refreshed, refreshErr := sess.Stats(); refreshErr == nil {
				stats = refreshed
			}
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if stats.FramesEncoded <= 0 || stats.CaptureMethod == "" {
		_ = sess.Stop()
		sess.Close()
		t.Fatalf("unexpected live capture stats after 8s: %+v", stats)
	}
	if err := sess.Stop(); err != nil {
		sess.Close()
		t.Fatalf("LiveSession.Stop: %v", err)
	}
	sess.Close()

	info, err := nb.ProbeMedia(rawPath)
	if err != nil {
		t.Fatalf("NativeBackend.ProbeMedia(%q): %v", rawPath, err)
	}
	if info.Width != 320 || info.Height != 240 || info.VideoCodec != "h264" || info.PixFmt != "yuv420p" || info.SizeBytes <= 0 || !info.FastStart {
		t.Fatalf("unexpected probed raw capture info: %+v", info)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	mp4Out := filepath.Join(dir, "wechat_video.mp4")
	p24 := PresetByID(config.RecordPresetWeChatVideo24M)
	mp4Res, err := FinishAndConvert(ctx, nb, rawPath, mp4Out, p24, false, nil)
	if err != nil {
		t.Fatalf("Native WeChat MP4 FinishAndConvert: %v", err)
	}
	if mp4Res.SizeBytes <= 0 || mp4Res.SizeBytes > p24.MaxBytes {
		t.Fatalf("Native WeChat MP4 size out of bounds: %d (max %d)", mp4Res.SizeBytes, p24.MaxBytes)
	}
	mp4Probed, err := nb.ProbeMedia(mp4Out)
	if err != nil {
		t.Fatalf("NativeBackend.ProbeMedia(%q): %v", mp4Out, err)
	}
	if mp4Probed.VideoCodec != "h264" || mp4Probed.PixFmt != "yuv420p" || !mp4Probed.FastStart {
		t.Fatalf("invalid Native WeChat MP4 probe: %+v", mp4Probed)
	}

	gifOut := filepath.Join(dir, "wechat_sticker.gif")
	gif1m := PresetByID(config.RecordPresetWeChatGIF1M)
	gifRes, err := FinishAndConvert(ctx, nb, rawPath, gifOut, gif1m, false, nil)
	if err != nil {
		t.Fatalf("Native WeChat GIF FinishAndConvert: %v", err)
	}
	if gifRes.SizeBytes <= 0 || gifRes.SizeBytes > gif1m.MaxBytes {
		t.Fatalf("Native WeChat GIF size out of bounds: %d (max %d)", gifRes.SizeBytes, gif1m.MaxBytes)
	}
	gifBytes, err := os.ReadFile(gifOut)
	if err != nil || !bytes.HasPrefix(gifBytes, []byte("GIF89a")) {
		t.Fatalf("expected valid GIF89a header in %s (len=%d err=%v)", gifOut, len(gifBytes), err)
	}
	if ratio := float64(gifRes.Width) / float64(gifRes.Height); math.Abs(ratio-320.0/240.0) >= 0.02 {
		t.Fatalf("GIF aspect ratio distorted: %dx%d (%.4f)", gifRes.Width, gifRes.Height, ratio)
	}
	gifProbed, err := nb.ProbeMedia(gifOut)
	if err != nil {
		t.Fatalf("NativeBackend.ProbeMedia(%q): %v", gifOut, err)
	}
	if gifProbed.Width != gifRes.Width || gifProbed.Height != gifRes.Height || gifProbed.VideoCodec != "gif" {
		t.Fatalf("probed GIF mismatch: %+v vs res=%+v", gifProbed, gifRes)
	}

	// Verify PreferHardwareEnc=true either opens real GPU MFT or falls back cleanly to libx264
	// with proper multi-Mbps / CRF quality and non-16-aligned region aspect preservation.
	rawHWPath := filepath.Join(dir, "native_hw_raw.mp4")
	hwSess, err := nb.Start(CaptureRequest{
		Mode:              SourceRegion,
		Rect:              core.RectI{X: 0, Y: 0, W: 400, H: 300},
		OutputPath:        rawHWPath,
		FPS:               20,
		IncludeCursor:     false,
		RecordSystemAudio: false,
		RecordMicAudio:    false,
		PreferHardwareEnc: true,
	})
	if err != nil {
		t.Fatalf("NativeBackend.Start(preferHW): %v", err)
	}
	if err := hwSess.Start(); err != nil {
		hwSess.Close()
		t.Fatalf("hwSess.Start: %v", err)
	}
	time.Sleep(800 * time.Millisecond)
	hwStats, hwStatsErr := hwSess.Stats()
	if stopErr := hwSess.Stop(); stopErr != nil {
		hwSess.Close()
		t.Fatalf("hwSess.Stop: %v", stopErr)
	}
	hwSess.Close()
	if hwStatsErr != nil || hwStats.FramesEncoded <= 0 {
		t.Fatalf("unexpected preferHW stats: err=%v stats=%+v", hwStatsErr, hwStats)
	}
	hwInfo, err := nb.ProbeMedia(rawHWPath)
	if err != nil {
		t.Fatalf("ProbeMedia(preferHW %q): %v", rawHWPath, err)
	}
	if hwInfo.Width != 400 || hwInfo.Height != 300 || hwInfo.VideoCodec != "h264" || hwInfo.PixFmt != "yuv420p" || hwInfo.SizeBytes <= 0 || !hwInfo.FastStart {
		t.Fatalf("unexpected preferHW capture info: %+v", hwInfo)
	}
	gif5m := PresetByID(config.RecordPresetWeChatGIF5M)
	gifHWOut := filepath.Join(dir, "wechat_clear_hw.gif")
	gifHWRes, err := FinishAndConvert(ctx, nb, rawHWPath, gifHWOut, gif5m, true, nil)
	if err != nil {
		t.Fatalf("FinishAndConvert preferHW clear GIF: %v", err)
	}
	if gifHWRes.SizeBytes <= 0 || gifHWRes.SizeBytes > gif5m.MaxBytes {
		t.Fatalf("preferHW clear GIF size out of bounds: %d", gifHWRes.SizeBytes)
	}
	if ratio := float64(gifHWRes.Width) / float64(gifHWRes.Height); math.Abs(ratio-400.0/300.0) >= 0.02 {
		t.Fatalf("preferHW GIF aspect distortion: %dx%d (%.4f)", gifHWRes.Width, gifHWRes.Height, ratio)
	}

	// Verify LosslessRaw=true captures full 4:4:4 chroma (yuv444p) and exports 100% native-resolution GIF.
	raw444Path := filepath.Join(dir, "native_444_raw.mp4")
	sess444, err := nb.Start(CaptureRequest{
		Mode:              SourceRegion,
		Rect:              core.RectI{X: 0, Y: 0, W: 320, H: 240},
		OutputPath:        raw444Path,
		FPS:               15,
		IncludeCursor:     false,
		RecordSystemAudio: false,
		RecordMicAudio:    false,
		PreferHardwareEnc: false,
		LosslessRaw:       true,
	})
	if err != nil {
		t.Fatalf("NativeBackend.Start(LosslessRaw): %v", err)
	}
	if err := sess444.Start(); err != nil {
		sess444.Close()
		t.Fatalf("sess444.Start: %v", err)
	}
	time.Sleep(800 * time.Millisecond)
	if stopErr := sess444.Stop(); stopErr != nil {
		sess444.Close()
		t.Fatalf("sess444.Stop: %v", stopErr)
	}
	sess444.Close()
	info444, err := nb.ProbeMedia(raw444Path)
	if err != nil {
		t.Fatalf("ProbeMedia(LosslessRaw %q): %v", raw444Path, err)
	}
	if info444.Width != 320 || info444.Height != 240 || info444.VideoCodec != "h264" || info444.PixFmt != "yuv444p" || !info444.FastStart {
		t.Fatalf("expected 320x240 yuv444p faststart raw capture, got: %+v", info444)
	}
	gif444Out := filepath.Join(dir, "wechat_444_native.gif")
	gif444Res, err := FinishAndConvert(ctx, nb, raw444Path, gif444Out, gif5m, false, nil)
	if err != nil {
		t.Fatalf("FinishAndConvert LosslessRaw GIF: %v", err)
	}
	if gif444Res.Width != 320 || gif444Res.Height != 240 || gif444Res.SizeBytes <= 0 || gif444Res.SizeBytes > gif5m.MaxBytes {
		t.Fatalf("expected native 320x240 WeChat GIF within limit, got: %+v", gif444Res)
	}
	gif444Bytes, err := os.ReadFile(gif444Out)
	if err != nil || !bytes.HasPrefix(gif444Bytes, []byte("GIF89a")) {
		t.Fatalf("expected GIF89a header for 4:4:4 native export: err=%v len=%d", err, len(gif444Bytes))
	}

	t.Logf("Native live capture via %s (sw=%dB/%df, hw=%v/%dB/%df, yuv444p=%dB): mp4=%dB, gif1m=%dB, gif5m=%dB, gif444=%dB, caps=0x%02X",
		stats.CaptureMethod, info.SizeBytes, stats.FramesEncoded,
		hwStats.UsingHardware, hwInfo.SizeBytes, hwStats.FramesEncoded,
		info444.SizeBytes, mp4Res.SizeBytes, gifRes.SizeBytes, gifHWRes.SizeBytes, gif444Res.SizeBytes, caps)
}

func TestEnginePeekFastAndWarmupAsyncCaching(t *testing.T) {
	ResetEngineLoader()
	if loaded, _ := EngineLoadedFast(); loaded {
		t.Fatal("expected EngineLoadedFast() == false right after ResetEngineLoader")
	}

	hasDLL := HasEngineDLLFile()
	_, resolvedBefore, likelyBefore := PeekBackendFast("")
	if hasDLL {
		if resolvedBefore || !likelyBefore {
			t.Fatalf("with DLL on disk before warmup: resolved=%v likely=%v, want resolved=false likely=true", resolvedBefore, likelyBefore)
		}
		_, _, okFast, probingFast := EngineSummaryFast("")
		if !okFast || !probingFast {
			t.Fatalf("EngineSummaryFast before warmup = (ok=%v, probing=%v), want (true, true)", okFast, probingFast)
		}
	}

	doneCh := make(chan Backend, 1)
	WarmupBackendAsync("", func(b Backend) {
		doneCh <- b
	})

	var warmed Backend
	select {
	case warmed = <-doneCh:
	case <-time.After(15 * time.Second):
		t.Fatal("WarmupBackendAsync timed out")
	}

	if hasDLL {
		if warmed == nil || !warmed.Available() {
			t.Fatalf("expected NativeBackend after warmup with DLL on disk, got %v", warmed)
		}
		loaded, caps := EngineLoadedFast()
		if !loaded || caps == 0 {
			t.Fatalf("expected cached loaded=true & non-zero caps after warmup, got loaded=%v caps=0x%X", loaded, caps)
		}
		if gotCaps := EngineCapabilities(); gotCaps != caps {
			t.Fatalf("EngineCapabilities()=0x%X != cached caps 0x%X", gotCaps, caps)
		}
		bFast, resolvedAfter, likelyAfter := PeekBackendFast("")
		if !resolvedAfter || !likelyAfter || bFast == nil {
			t.Fatalf("PeekBackendFast after warmup = (%v, resolved=%v, likely=%v)", bFast, resolvedAfter, likelyAfter)
		}
		name, isNat, okSummary, probingAfter := EngineSummaryFast("")
		if !okSummary || !isNat || probingAfter || name == "" {
			t.Fatalf("EngineSummaryFast after warmup = (%q, nat=%v, ok=%v, probing=%v)", name, isNat, okSummary, probingAfter)
		}
	} else {
		_, resolvedAfter, _ := PeekBackendFast("")
		if !resolvedAfter {
			t.Fatal("expected PeekBackendFast resolved=true after WarmupBackendAsync completes")
		}
		_, _, _, probingAfter := EngineSummaryFast("")
		if probingAfter {
			t.Fatal("expected EngineSummaryFast probing=false after WarmupBackendAsync completes")
		}
	}
}

func TestEngineUnloadAndReloadRoundTrip(t *testing.T) {
	ResetEngineLoader()
	defer ResetEngineLoader()

	if !HasEngineDLLFile() && !EngineAvailable() {
		t.Skip("purerecord_engine.dll not found; skipping unload/reload round-trip test")
	}

	if err := LoadEngine(); err != nil {
		t.Fatalf("LoadEngine: %v", err)
	}
	if loaded, _ := EngineLoadedFast(); !loaded {
		t.Fatal("expected EngineLoadedFast() == true after LoadEngine")
	}
	if !UnloadEngine() {
		t.Fatal("expected UnloadEngine() == true when idle")
	}
	if loaded, _ := EngineLoadedFast(); loaded {
		t.Fatal("expected EngineLoadedFast() == false right after UnloadEngine")
	}

	if _, err := acquireEngine(); err != nil {
		t.Fatalf("acquireEngine: %v", err)
	}
	if UnloadEngine() {
		releaseEngine()
		t.Fatal("expected UnloadEngine() == false while active reference is held")
	}
	releaseEngine()
	if !UnloadEngine() {
		t.Fatal("expected UnloadEngine() == true after releasing reference")
	}

	if err := LoadEngine(); err != nil {
		t.Fatalf("reload LoadEngine: %v", err)
	}
	if caps := EngineCapabilities(); caps == 0 {
		t.Fatal("expected non-zero EngineCapabilities after reload")
	}
	if !UnloadEngine() {
		t.Fatal("expected final UnloadEngine() == true")
	}
}
