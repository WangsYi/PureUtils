//go:build windows

package pureimage

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseExifRawVariants(t *testing.T) {
	jpg := encodeJPEGWithExif(t, renderShowcaseLandscape(64, 48))
	// Extract APP1 Exif payload after "Exif\x00\x00" and verify all container wrappers work.
	idx := bytes.Index(jpg, []byte("Exif\x00\x00"))
	if idx < 0 {
		t.Fatal("missing EXIF segment in test JPEG")
	}
	tiffPayload := jpg[idx+6:]

	ex1 := ParseExifRaw(tiffPayload)
	if ex1.Make != "Canon" || ex1.Model != "EOS R5" {
		t.Fatalf("ParseExifRaw(TIFF) got Make=%q Model=%q", ex1.Make, ex1.Model)
	}

	// ISOBMFF HEIF style: 4-byte BE offset + "Exif\x00\x00" + TIFF
	heifStyle := append([]byte{0, 0, 0, 6}, jpg[idx:]...)
	ex2 := ParseExifRaw(heifStyle)
	if ex2.Make != "Canon" || ex2.Model != "EOS R5" {
		t.Fatalf("ParseExifRaw(HEIF prefix) got Make=%q Model=%q", ex2.Make, ex2.Model)
	}

	if empty := ParseExifRaw([]byte{1, 2, 3}); empty.Orientation != 1 || empty.Make != "" {
		t.Fatalf("unexpected non-empty EXIF for short input: %+v", empty)
	}
}

func TestCodecsMirrorCandidatesAndCandidatesList(t *testing.T) {
	cands := CodecsCandidates(`C:\fake\plugin`)
	if len(cands) < 4 {
		t.Fatalf("expected >=4 codec candidates, got %v", cands)
	}
	if !strings.HasSuffix(cands[0], "pureimage_codecs.dll") {
		t.Fatalf("unexpected candidate 0: %q", cands[0])
	}

	raw := "https://example.com/pureimage-codecs-x64.7z"
	urls := buildCodecsMirrorCandidates("github", "https://custom.local/mirror/{url}", raw, nil)
	if len(urls) < 4 || urls[0] != "https://custom.local/mirror/"+raw || urls[1] != raw {
		t.Fatalf("unexpected mirror URLs: %v", urls)
	}
}

func TestProbeCodecsAndErrorPaths(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "not-a-dll.dll")
	if err := os.WriteFile(bad, []byte("not pe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ProbeCodecs(bad); err == nil {
		t.Fatal("expected ProbeCodecs error for invalid DLL")
	}
	if _, _, _, _, err := DecodeCodecImage(PicFmtAuto, nil, 0); err == nil {
		t.Fatal("expected error for empty image buffer")
	}
	if _, _, _, err := DecodeCodecAnimation(PicFmtWebP, nil); err == nil {
		t.Fatal("expected error for empty animation buffer")
	}
}

func TestNativeCodecsRealDecodeAndDownloadFallback(t *testing.T) {
	if !CodecsAvailable() {
		t.Skip("pureimage_codecs.dll not staged locally; run go run ./tools/fetchcodecs -out libs/codecs")
	}
	dllPath, ok := FindCodecsDLL("")
	if !ok {
		t.Fatal("expected FindCodecsDLL to locate pureimage_codecs.dll when CodecsAvailable=true")
	}
	ver, caps, err := ProbeCodecs(dllPath)
	if err != nil {
		t.Fatalf("ProbeCodecs(%q): %v", dllPath, err)
	}
	wantCaps := PicCapJPEG | PicCapWebP | PicCapAVIF | PicCapHEIC | PicCapJXL
	if ver != CodecsAPIVersion || (caps&wantCaps) != wantCaps {
		t.Fatalf("unexpected ProbeCodecs ver=0x%08X caps=0x%02X", ver, caps)
	}

	// Small JPEG must NOT be upscaled when maxDim > image dimensions.
	smallJPG := encodeJPEGWithExif(t, renderShowcaseLandscape(120, 80))
	imgSmall, _, ow, oh, err := DecodeCodecImage(PicFmtJPEG, smallJPG, 1600)
	if err != nil {
		t.Fatalf("DecodeCodecImage small JPEG: %v", err)
	}
	if ow != 120 || oh != 80 || imgSmall.Bounds().Dx() != 120 || imgSmall.Bounds().Dy() != 80 {
		t.Fatalf("expected 120x80 without upscaling, got orig=%dx%d decoded=%v", ow, oh, imgSmall.Bounds())
	}

	// Large JPEG must downscale cleanly via libjpeg-turbo DCT scaling while reporting original dimensions.
	largeSrc := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	for y := 0; y < 800; y += 8 {
		for x := 0; x < 1280; x += 8 {
			largeSrc.SetRGBA(x, y, color.RGBA{R: 50, G: 140, B: 220, A: 255})
		}
	}
	largeJPG := encodeJPEGWithExif(t, largeSrc)
	imgScaled, _, owL, ohL, err := DecodeCodecImage(PicFmtJPEG, largeJPG, 320)
	if err != nil {
		t.Fatalf("DecodeCodecImage large JPEG: %v", err)
	}
	if owL != 1280 || ohL != 800 {
		t.Fatalf("expected orig=1280x800, got %dx%d", owL, ohL)
	}
	if imgScaled.Bounds().Dx() >= 1280 || imgScaled.Bounds().Dx() == 0 {
		t.Fatalf("expected scaled width < 1280, got %v", imgScaled.Bounds())
	}

	// Corrupt buffers must return clean errors from the native DLL without crashing.
	for _, tc := range []struct {
		name string
		fmt  uint32
	}{
		{"auto", PicFmtAuto},
		{"webp", PicFmtWebP},
		{"avif", PicFmtAVIF},
		{"heic", PicFmtHEIC},
		{"jxl", PicFmtJXL},
	} {
		if _, _, _, _, err := DecodeCodecImage(tc.fmt, []byte("invalid-image-bytes-1234"), 0); err == nil {
			t.Errorf("%s: expected error on corrupt payload", tc.name)
		}
		if _, _, _, err := DecodeCodecAnimation(tc.fmt, []byte("invalid-anim-bytes-1234")); err == nil {
			t.Errorf("%s: expected animation error on corrupt payload", tc.name)
		}
	}

	// CodecsManager error handling on hermetic local failing mirror server (zero external network).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	defer srv.Close()
	mgr := NewCodecsManager(t.TempDir())
	mgr.releaseAPIURL = ""
	mgr.fallbackURL = srv.URL + "/pureimage-codecs-x64.7z"
	mgr.mirrorPrefixes = map[string]string{"ghproxy": "", "ghfast": ""}
	if err := mgr.Download(context.Background(), "github", srv.URL+"/custom/pureimage-codecs-x64.7z"); err == nil {
		t.Fatal("expected error when mirror returns HTTP 502")
	}

	// Verify clean FreeLibrary unload and reload round-trip.
	_ = HasCodecsDLLFile()
	_ = HasTurboDLLFile()
	if !UnloadCodecs() {
		t.Fatal("expected UnloadCodecs() to unload pureimage_codecs.dll when idle")
	}
	if CodecsLoadedFast() {
		t.Fatal("expected CodecsLoadedFast() == false right after UnloadCodecs")
	}
	imgReload, _, _, _, err := DecodeCodecImage(PicFmtJPEG, smallJPG, 1600)
	if err != nil || imgReload.Bounds().Dx() != 120 {
		t.Fatalf("DecodeCodecImage after UnloadCodecs failed: img=%v err=%v", imgReload, err)
	}
	if !UnloadCodecs() {
		t.Fatal("expected second UnloadCodecs() after reload round-trip to succeed")
	}
}

func TestCodecsDiskPresenceChecksDoNotLoadDLL(t *testing.T) {
	_ = UnloadCodecs()
	_ = HasCodecsDLLFile()
	_ = HasTurboDLLFile()
	if CodecsLoadedFast() {
		t.Fatal("HasCodecsDLLFile/HasTurboDLLFile must not load pureimage_codecs.dll")
	}
}

func TestCodecsJPEGRegionCapabilityBit(t *testing.T) {
	if PicCapJPEGRegion != 1<<5 {
		t.Fatalf("PicCapJPEGRegion = 0x%X, want 0x%X", PicCapJPEGRegion, uint32(1<<5))
	}
	otherCaps := PicCapJPEG | PicCapWebP | PicCapAVIF | PicCapHEIC | PicCapJXL
	if otherCaps&PicCapJPEGRegion != 0 {
		t.Fatalf("PicCapJPEGRegion overlaps existing capability bits: 0x%X", otherCaps)
	}
}

func TestDecodeCodecJPEGRegionValidation(t *testing.T) {
	validJPG := encodeJPEGWithExif(t, renderShowcaseLandscape(64, 48))
	dst := image.NewRGBA(image.Rect(0, 0, 32, 24))

	cases := []struct {
		name string
		data []byte
		rect image.Rectangle
		dst  *image.RGBA
	}{
		{"empty_data", nil, image.Rect(0, 0, 16, 16), dst},
		{"nil_dst", validJPG, image.Rect(0, 0, 16, 16), nil},
		{"negative_x", validJPG, image.Rect(-1, 0, 16, 16), dst},
		{"negative_y", validJPG, image.Rect(0, -1, 16, 16), dst},
		{"empty_rect", validJPG, image.Rect(10, 10, 10, 20), dst},
		{"inverted_rect", validJPG, image.Rect(20, 10, 10, 20), dst},
		{"dst_width_too_small", validJPG, image.Rect(0, 0, 40, 16), dst},
		{"dst_height_too_small", validJPG, image.Rect(0, 0, 16, 30), dst},
		{
			"dst_stride_too_small",
			validJPG,
			image.Rect(0, 0, 16, 16),
			&image.RGBA{Pix: make([]byte, 16*16*4), Stride: 16*4 - 4, Rect: image.Rect(0, 0, 16, 16)},
		},
		{
			"dst_pix_too_short",
			validJPG,
			image.Rect(0, 0, 16, 16),
			&image.RGBA{Pix: make([]byte, 16*16*4-1), Stride: 16 * 4, Rect: image.Rect(0, 0, 16, 16)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := DecodeCodecJPEGRegion(tc.data, tc.rect, tc.dst); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestCodecsJPEGRegionOptionalSymbolHandling(t *testing.T) {
	// Ensure we restore clean unloaded state afterward.
	t.Cleanup(func() {
		codecsMu.Lock()
		if codecsHandle == 0 {
			codecsLoaded = false
			codecsTried = false
			codecsErr = nil
			codecsP = codecsProcs{}
		}
		codecsMu.Unlock()
		_ = UnloadCodecs()
	})

	_ = UnloadCodecs()

	// Simulate an older DLL that loaded cleanly without pic_decode_jpeg_region.
	codecsMu.Lock()
	codecsLoaded = true
	codecsTried = true
	codecsErr = nil
	codecsHandle = 0
	codecsP = codecsProcs{decodeJPEGRegion: 0}
	codecsMu.Unlock()

	if CodecsSupportsJPEGRegion() {
		t.Fatal("CodecsSupportsJPEGRegion() must return false when pic_decode_jpeg_region proc is missing")
	}

	jpg := encodeJPEGWithExif(t, renderShowcaseLandscape(64, 48))
	dst := image.NewRGBA(image.Rect(0, 0, 16, 16))
	err := DecodeCodecJPEGRegion(jpg, image.Rect(0, 0, 16, 16), dst)
	if err == nil || !strings.Contains(err.Error(), "pic_decode_jpeg_region") {
		t.Fatalf("expected missing-export error, got %v", err)
	}

	// Reset synthetic state and verify real DLL behavior when staged on disk.
	codecsMu.Lock()
	codecsLoaded = false
	codecsTried = false
	codecsErr = nil
	codecsP = codecsProcs{}
	codecsMu.Unlock()

	if !CodecsAvailable() {
		t.Skip("pureimage_codecs.dll not staged locally")
	}
	if !CodecsSupportsJPEGRegion() {
		// Older staged DLL must still load cleanly and return a clean error on ROI decode.
		if err := DecodeCodecJPEGRegion(jpg, image.Rect(0, 0, 16, 16), dst); err == nil {
			t.Fatal("expected error calling DecodeCodecJPEGRegion on older DLL without export")
		}
		return
	}

	// Newer DLL supporting PIC_CAP_JPEG_REGION: verify pixel accuracy on aligned & unaligned ROIs.
	fullImg, _, ow, oh, err := DecodeCodecImage(PicFmtJPEG, jpg, 0)
	if err != nil {
		t.Fatalf("DecodeCodecImage full: %v", err)
	}
	fullRGBA, ok := fullImg.(*image.RGBA)
	if !ok || ow != 64 || oh != 48 {
		t.Fatalf("unexpected full decoded image %T %dx%d", fullImg, ow, oh)
	}
	for _, rect := range []image.Rectangle{
		image.Rect(16, 16, 48, 32), // MCU-aligned fast path
		image.Rect(5, 7, 42, 30),   // unaligned crop_x + vertical skip
	} {
		roiDst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
		if err := DecodeCodecJPEGRegion(jpg, rect, roiDst); err != nil {
			t.Fatalf("DecodeCodecJPEGRegion(%v): %v", rect, err)
		}
		for y := 0; y < rect.Dy(); y++ {
			for x := 0; x < rect.Dx(); x++ {
				got := roiDst.RGBAAt(x, y)
				want := fullRGBA.RGBAAt(rect.Min.X+x, rect.Min.Y+y)
				absDiff := func(a, b uint8) int {
					if a > b {
						return int(a - b)
					}
					return int(b - a)
				}
				if absDiff(got.R, want.R) > 2 || absDiff(got.G, want.G) > 2 || absDiff(got.B, want.B) > 2 || got.A != 255 {
					t.Fatalf("ROI %v pixel (%d,%d) got=%+v want=%+v", rect, x, y, got, want)
				}
			}
		}
	}

	// Corrupt JPEG must return clean error without crashing.
	if err := DecodeCodecJPEGRegion([]byte("not-a-jpeg"), image.Rect(0, 0, 16, 16), dst); err == nil {
		t.Fatal("expected error decoding corrupt JPEG region")
	}
}
