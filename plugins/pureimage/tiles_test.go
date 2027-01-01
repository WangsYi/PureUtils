package pureimage

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
)

func TestPanoramaMaxDim(t *testing.T) {
	// Standard 3:2 / 16:9 photos keep exact baseMaxDim.
	if got := panoramaMaxDim(6000, 4000, 2048); got != 2048 {
		t.Fatalf("3:2 photo panoramaMaxDim = %d, want 2048", got)
	}
	if got := panoramaMaxDim(3840, 2160, 2048); got != 2048 {
		t.Fatalf("16:9 photo panoramaMaxDim = %d, want 2048", got)
	}
	// Ultra-wide 21:1 Qingming scroll expands long edge within pixel budget up to 8192.
	if got := panoramaMaxDim(62651, 2957, 2048); got != 8192 {
		t.Fatalf("62651x2957 panoramaMaxDim = %d, want 8192", got)
	}
	if got := panoramaMaxDim(30000, 1400, 2048); got != 8192 {
		t.Fatalf("30000x1400 panoramaMaxDim = %d, want 8192", got)
	}
	// Tall scroll also expands within cap.
	if got := panoramaMaxDim(1200, 25000, 2048); got != 8192 {
		t.Fatalf("1200x25000 panoramaMaxDim = %d, want 8192", got)
	}
}

func TestTiledImageLazyViewportCullingAndLRU(t *testing.T) {
	if viewerTileSize != 2048 {
		t.Fatalf("viewerTileSize = %d, want 2048", viewerTileSize)
	}
	if maxCachedTiles != 8 {
		t.Fatalf("maxCachedTiles = %d, want 8", maxCachedTiles)
	}

	// Synthetic wide image: 20000x64 (> gpuMaxTextureDim = 16384), split into 2048-wide tiles => 10x1 tiles.
	const w, h = 20000, 64
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		c := color.RGBA{R: uint8((x / viewerTileSize) * 25), G: 120, B: 200, A: 255}
		for y := 0; y < h; y++ {
			src.SetRGBA(x, y, c)
		}
	}

	ti := newTiledImage(src, viewerTileSize, true)
	defer ti.Release()

	if ti.cols != 10 || ti.rows != 1 {
		t.Fatalf("grid = %dx%d, want 10x1", ti.cols, ti.rows)
	}
	if ti.CachedCount() != 0 {
		t.Fatalf("expected lazy 0 cached tiles before paint, got %d", ti.CachedCount())
	}

	// Render inside a 1000x200 viewport zoomed 1:1 showing only x=[0..1000] (tile 0 only).
	var drawnTiles int
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
			drawnTiles = ti.paint(p, r, ui.Rect{X: 0, Y: 0, W: w, H: h}, 0, ui.ImageOptions{})
		})
	}, 1000, 200)
	tt.Frame()
	if drawnTiles != 1 || ti.CachedCount() != 1 {
		t.Fatalf("expected 1 visible tile drawn & cached, got drawn=%d cached=%d", drawnTiles, ti.CachedCount())
	}
	// Verify tile bitmap matches 2048px tile width and never exceeds gpuMaxTextureDim.
	bmp := ti.getTileBitmap(0, 0)
	bw, bh := bmp.Size()
	if bw != viewerTileSize || bh != h || bw > gpuMaxTextureDim {
		t.Fatalf("tile(0,0) size = %dx%d, want %dx%d", bw, bh, viewerTileSize, h)
	}

	// LRU cap: build a tiny-tile image with 20 tiles and request all 20; cached count must cap at maxCachedTiles (8).
	tiLRU := newTiledImage(image.NewRGBA(image.Rect(0, 0, 20*64, 64)), 64, true)
	defer tiLRU.Release()
	for col := 0; col < 20; col++ {
		if tiLRU.getTileBitmap(col, 0) == nil {
			t.Fatalf("nil tile at col=%d", col)
		}
		if tiLRU.CachedCount() > maxCachedTiles {
			t.Fatalf("LRU cached count = %d at col=%d, exceeds maxCachedTiles=%d", tiLRU.CachedCount(), col, maxCachedTiles)
		}
	}
	if tiLRU.CachedCount() != maxCachedTiles {
		t.Fatalf("LRU cached count = %d, want exact cap %d", tiLRU.CachedCount(), maxCachedTiles)
	}
}

func TestTiledImageJPEGRegionLazyDecodeAndRelease(t *testing.T) {
	// Simulate an 185MP Qingming scroll (62651x2957) using compressed JPEG bytes only.
	const origW, origH = 62651, 2957
	fakeJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x02, 0xFF, 0xD9}

	var decodedRects []image.Rectangle
	mockDecode := func(data []byte, rect image.Rectangle, dst *image.RGBA) error {
		if len(data) != len(fakeJPEG) {
			t.Errorf("unexpected jpeg data len %d", len(data))
		}
		if dst.Bounds().Dx() != rect.Dx() || dst.Bounds().Dy() != rect.Dy() {
			t.Errorf("dst size %v != rect size %v", dst.Bounds(), rect)
		}
		decodedRects = append(decodedRects, rect)
		for i := 0; i < len(dst.Pix); i += 4 {
			dst.Pix[i+0] = 80
			dst.Pix[i+1] = 160
			dst.Pix[i+2] = 220
			dst.Pix[i+3] = 255
		}
		return nil
	}

	ti := newJPEGRegionTiledImage(fakeJPEG, origW, origH, viewerTileSize, mockDecode)
	if ti == nil || !ti.IsJPEGRegion() {
		t.Fatalf("expected valid JPEG ROI tiledImage")
	}
	wantCols := (origW + viewerTileSize - 1) / viewerTileSize // 31
	wantRows := (origH + viewerTileSize - 1) / viewerTileSize // 2
	if ti.cols != wantCols || ti.rows != wantRows {
		t.Fatalf("grid = %dx%d, want %dx%d", ti.cols, ti.rows, wantCols, wantRows)
	}
	if len(decodedRects) != 0 || ti.CachedCount() != 0 {
		t.Fatalf("expected zero decodes before paint, got %d", len(decodedRects))
	}

	// Render a 1280x800 viewport positioned over x=[2500..3780], y=[100..900] -> ONLY tile (col=1, row=0) is visible.
	var drawn int
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
			drawn = ti.paint(p, r, ui.Rect{X: -2500, Y: -100, W: origW, H: origH}, 0, ui.ImageOptions{})
		})
	}, 1280, 800)
	tt.Frame()

	if drawn != 1 || len(decodedRects) != 1 || ti.CachedCount() != 1 {
		t.Fatalf("expected exactly 1 visible tile decoded, got drawn=%d decoded=%d cached=%d", drawn, len(decodedRects), ti.CachedCount())
	}
	wantRect := image.Rect(2048, 0, 4096, 2048)
	if decodedRects[0] != wantRect {
		t.Fatalf("decoded ROI rect = %v, want %v", decodedRects[0], wantRect)
	}

	// Re-rendering the same viewport hits the cache with zero additional ROI decodes.
	tt.Frame()
	if len(decodedRects) != 1 {
		t.Fatalf("expected cache hit on second frame, got %d total decodes", len(decodedRects))
	}

	// Verify Release clears cached bitmaps, jpegData, src, and regionDecode.
	ti.Release()
	if ti.CachedCount() != 0 || ti.jpegData != nil || ti.src != nil || ti.hasSource() {
		t.Fatalf("Release did not clear tiledImage state: cached=%d jpegData=%v src=%v", ti.CachedCount(), ti.jpegData != nil, ti.src != nil)
	}
	if ti.getTileBitmap(1, 0) != nil {
		t.Fatalf("expected nil tile after Release")
	}
}

func TestTiledImageJPEGRegionRuntimeFallbackToFullDecode(t *testing.T) {
	// Encode a real small JPEG and inject a failing ROI decoder to verify transparent fallback.
	src := image.NewRGBA(image.Rect(0, 0, 128, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 128; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 200, G: 90, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}

	roiCalls := 0
	ti := newJPEGRegionTiledImage(buf.Bytes(), 128, 64, 64, func([]byte, image.Rectangle, *image.RGBA) error {
		roiCalls++
		return errors.New("simulated ROI error")
	})
	defer ti.Release()

	bmp := ti.getTileBitmap(0, 0)
	if bmp == nil {
		t.Fatalf("expected transparent fallback tile bitmap when ROI fails")
	}
	if roiCalls != 1 {
		t.Fatalf("roiCalls = %d, want 1", roiCalls)
	}
	if ti.src == nil || ti.jpegData != nil {
		t.Fatalf("expected fallback to switch to src and clear jpegData: src=%v jpegData=%v", ti.src != nil, ti.jpegData != nil)
	}
	// Subsequent tile uses fallback ti.src directly without calling failing ROI again.
	if ti.getTileBitmap(1, 0) == nil {
		t.Fatalf("expected second tile from fallback src")
	}
	if roiCalls != 1 {
		t.Fatalf("expected no second ROI call after fallback, got %d", roiCalls)
	}

	// Corrupt JPEG: when both ROI and full fallback fail, jpegData must be cleared
	// so subsequent repaints paint fallbackBmp with zero retry loops.
	corruptCalls := 0
	tiCorrupt := newJPEGRegionTiledImage([]byte{0xFF, 0xD8, 0x00, 0x01}, 128, 64, 64, func([]byte, image.Rectangle, *image.RGBA) error {
		corruptCalls++
		return errors.New("corrupt jpeg")
	})
	defer tiCorrupt.Release()
	fb := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 8)))
	defer fb.ReleasePixels()
	tiCorrupt.SetFallbackBitmap(fb)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
			tiCorrupt.paint(p, r, ui.Rect{X: 0, Y: 0, W: 128, H: 64}, 0, ui.ImageOptions{})
		})
	}, 128, 64)
	tt.Frame()
	tt.Frame()
	if corruptCalls != 1 {
		t.Fatalf("expected corrupt ROI decode attempted only once across frames, got %d", corruptCalls)
	}
	if tiCorrupt.jpegData != nil || tiCorrupt.hasSource() {
		t.Fatalf("expected corrupt jpegData cleared after failed fallback")
	}
}

func TestDecodeFullBytesForViewerJPEGRegionFastPath(t *testing.T) {
	// Encode a tiny valid JPEG and patch its SOF0 dimensions to 20000x1024 so
	// image.DecodeConfig parses header dimensions in microseconds without allocating 20MP.
	tiny := image.NewRGBA(image.Rect(0, 0, 16, 16))
	var jbuf bytes.Buffer
	if err := jpeg.Encode(&jbuf, tiny, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	oversizedJPEG := append([]byte(nil), jbuf.Bytes()...)
	patched := false
	for i := 2; i+9 < len(oversizedJPEG); {
		if oversizedJPEG[i] != 0xFF {
			i++
			continue
		}
		marker := oversizedJPEG[i+1]
		if marker == 0xD9 || marker == 0xDA {
			break
		}
		segLen := int(oversizedJPEG[i+2])<<8 | int(oversizedJPEG[i+3])
		if marker == 0xC0 && i+9 < len(oversizedJPEG) {
			// SOF0 layout: [marker:2][len:2][prec:1][height:2][width:2]
			oversizedJPEG[i+5] = byte(1024 >> 8)
			oversizedJPEG[i+6] = byte(1024 & 0xFF)
			oversizedJPEG[i+7] = byte(20000 >> 8)
			oversizedJPEG[i+8] = byte(20000 & 0xFF)
			patched = true
			break
		}
		if segLen < 2 {
			break
		}
		i += 2 + segLen
	}
	if !patched {
		t.Fatalf("failed to locate SOF0 marker in encoded JPEG")
	}

	origFn := codecsSupportsJPEGRegionFn
	codecsSupportsJPEGRegionFn = func() bool { return true }
	defer func() { codecsSupportsJPEGRegionFn = origFn }()

	bmp, tiles, raw, sw, sh, ex, alpha, err := decodeFullBytesForViewer(oversizedJPEG, "qingming.jpg", 0, false, false, true)
	if err != nil {
		t.Fatalf("decodeFullBytesForViewer ROI fast path failed: %v", err)
	}
	defer tiles.Release()
	if bmp != nil || raw != nil || tiles == nil || !tiles.IsJPEGRegion() {
		t.Fatalf("expected JPEG-ROI tiledImage with nil bmp/raw, got bmp=%v raw=%v tiles=%v roi=%v", bmp != nil, raw != nil, tiles != nil, tiles != nil && tiles.IsJPEGRegion())
	}
	if sw != 20000 || sh != 1024 || ex.Orientation != 1 || alpha {
		t.Fatalf("unexpected ROI metadata: %dx%d orient=%d alpha=%v", sw, sh, ex.Orientation, alpha)
	}

	// Verify active transform (rotate/flip) or disabled ROI support does NOT take ROI fast path.
	origTiny := jbuf.Bytes()
	if bmp2, tiles2, raw2, _, _, _, _, err2 := decodeFullBytesForViewer(origTiny, "small.jpg", 90, false, false, true); err2 != nil {
		t.Fatalf("decodeFullBytesForViewer rotated small JPEG failed: %v", err2)
	} else {
		if bmp2 != nil {
			bmp2.ReleasePixels()
		}
		if tiles2 != nil {
			tiles2.Release()
			t.Fatalf("did not expect tiles for small rotated JPEG")
		}
		if raw2 == nil {
			t.Fatalf("expected decoded raw image for small rotated JPEG")
		}
	}
}

func TestFitViewAutoReleaseAndReloadOnNextZoom(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "pano.png")
	// Write a tiny valid PNG so copy/backdrop/details have a real path on disk.
	tiny := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			tiny.SetRGBA(x, y, color.RGBA{R: 30, G: 140, B: 200, A: 255})
		}
	}
	var pbuf bytes.Buffer
	if err := png.Encode(&pbuf, tiny); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if err := os.WriteFile(imgPath, pbuf.Bytes(), 0o644); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	defer v.Shutdown()
	v.fitReleaseDelay = 20 * time.Millisecond
	v.OpenPath(imgPath)

	// Simulate an oversized panorama preview (8192x387 -> previewW=64 here) upgraded to fullTiles.
	previewW, _ := v.bmp.Size()
	if previewW != 64 {
		t.Fatalf("initial previewW = %d, want 64", previewW)
	}
	v.srcW, v.srcH = 20000, 1000
	v.fullTiles = newJPEGRegionTiledImage([]byte{0xFF, 0xD8, 0xFF, 0xD9}, 20000, 1000, viewerTileSize, func([]byte, image.Rectangle, *image.RGBA) error {
		return nil
	})
	v.fullTiles.SetFallbackBitmap(v.bmp)
	v.previewW = v.srcW
	v.full = true

	// 1) Zoom in -> fitView -> immediately zoom back in before delay expires: release must be cancelled!
	v.actual()
	v.fitView()
	v.actual()
	time.Sleep(45 * time.Millisecond)
	if v.fullTiles == nil || !v.full {
		t.Fatalf("zooming back in should have cancelled fitView auto-release: fullTiles=%v full=%v", v.fullTiles != nil, v.full)
	}

	// 2) Return to fitView and wait for auto-release to fire.
	v.fitView()
	v.fitReleaseMu.Lock()
	done := v.fitReleaseDone
	v.fitReleaseMu.Unlock()
	if done == nil {
		t.Fatalf("expected fitReleaseDone channel to be scheduled")
	}
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for fitView auto-release")
	}

	if v.fullTiles != nil {
		t.Fatalf("expected fullTiles released after fitView auto-release")
	}
	if v.full {
		t.Fatalf("expected v.full reset to false after fitView auto-release")
	}
	if v.previewW != previewW {
		t.Fatalf("expected previewW restored to %d, got %d", previewW, v.previewW)
	}
	if v.currentImg != v.previewImg || v.currentImg == nil {
		t.Fatalf("expected currentImg restored to lightweight previewImg")
	}

	// Verify backdrop, detailsLines, and copy still work cleanly after auto-release.
	if !v.shouldShowAmbientBackdrop() || v.ensureAmbientBackdrop(true) == nil {
		t.Fatalf("expected ambient backdrop to remain functional after auto-release")
	}
	if lines := v.detailsLines(); len(lines) == 0 {
		t.Fatalf("expected detailsLines to remain non-empty after auto-release")
	}
	var copied []byte
	v.cb.OnCopyImage = func(data []byte) { copied = data }
	v.copyImage()
	if len(copied) == 0 {
		t.Fatalf("expected copyImage to succeed after auto-release")
	}

	// 3) Zooming in again must now qualify for full-res re-load!
	v.actual()
	if !v.shouldLoadFull(v.currentZoom()) {
		t.Fatalf("expected shouldLoadFull(1.0) == true after auto-release (previewW=%d srcW=%d full=%v)", v.previewW, v.srcW, v.full)
	}
}

func TestPreloadSkipsOversizedFiles(t *testing.T) {
	tmp := t.TempDir()
	smallPath := filepath.Join(tmp, "small.png")
	hugePath := filepath.Join(tmp, "huge_panorama.jpg")

	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if err := os.WriteFile(smallPath, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile small: %v", err)
	}

	f, err := os.Create(hugePath)
	if err != nil {
		t.Fatalf("Create huge: %v", err)
	}
	if err := f.Truncate(maxPreloadFileBytes + 1); err != nil {
		_ = f.Close()
		t.Fatalf("Truncate huge: %v", err)
	}
	_ = f.Close()

	if _, _, ok := shouldPreloadFile(hugePath); ok {
		t.Fatalf("expected shouldPreloadFile to reject file > %d bytes", maxPreloadFileBytes)
	}
	if _, _, ok := shouldPreloadFile(smallPath); !ok {
		t.Fatalf("expected shouldPreloadFile to accept small file")
	}

	prefs := config.DefaultPureImageConfig()
	prefs.PreloadCount = 2
	v := New(prefs, Callbacks{Headless: true})
	defer v.Shutdown()

	if v.preloadFile(hugePath, viewerPreviewDim()) {
		t.Fatalf("expected preloadFile to skip >15MB file")
	}
	if e := v.takePreload(hugePath); e != nil {
		t.Fatalf("unexpected preload entry for >15MB file")
	}
	if !v.preloadFile(smallPath, viewerPreviewDim()) {
		t.Fatalf("expected preloadFile to preload small image")
	}
	e := v.takePreload(smallPath)
	if e == nil || e.bmp == nil {
		t.Fatalf("expected valid preload entry for small image")
	}
	e.bmp.ReleasePixels()
}

func TestViewerOversizedPanoramaTiledRenderAndZoomOutToFit(t *testing.T) {
	// 20000x800 exceeds D3D11 16384 limit; OpenImage must clamp v.bmp <= 16384 and attach v.fullTiles.
	const w, h = 20000, 800
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			src.SetRGBA(x, y, color.RGBA{R: 40, G: 160, B: 220, A: 255})
		}
	}

	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	defer v.Shutdown()
	v.OpenImage("qingming_test.jpg", src)

	if v.bmp == nil || v.fullTiles == nil {
		t.Fatalf("expected both safe preview bmp and fullTiles for %dx%d image", w, h)
	}
	bw, bh := v.bmp.Size()
	if bw > gpuMaxTextureDim || bh > gpuMaxTextureDim {
		t.Fatalf("preview bmp %dx%d exceeds D3D11 limit %d", bw, bh, gpuMaxTextureDim)
	}

	// Render across Dark/Light & Vibrancy(true/false) at 1:1 zoomed view.
	v.actual()
	tt := ui.NewTester(v.View, 1280, 800)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			if tt.Image() == nil {
				t.Fatalf("vibrant=%v dark=%v rendered nil image", vibrant, dark)
			}
		}
	}
	if v.fullTiles.CachedCount() == 0 || v.fullTiles.CachedCount() > 3 {
		t.Fatalf("expected only visible viewport tiles cached at 1:1, got %d", v.fullTiles.CachedCount())
	}

	// Zooming out across fitScale (1280/52800 = 0.0242) on a 52800px panorama must snap back to fitView.
	v.srcW, v.srcH = 52800, 2480
	v.fit = false
	v.zoom = 0.03
	v.zoomCentered(1 / viewerZoomStep) // 0.03 -> 0.0273
	v.zoomCentered(1 / viewerZoomStep) // 0.0273 -> 0.0248 (within 3.5% of 0.0242 -> snaps to fitView)
	if !v.fit {
		t.Fatalf("expected zoom out across fitScale (%.4f) on 52800px panorama to snap to fitView, zoom=%.4f", v.fitScale(), v.zoom)
	}
}

func makeSyntheticJPEGBytes(sofMarker byte, w, h int, withBaselineThumb bool) []byte {
	out := []byte{0xFF, 0xD8}
	if withBaselineThumb {
		// Embed a baseline SOF0 thumbnail inside APP1 to ensure segment skipping ignores it.
		thumb := []byte{0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x10, 0x00, 0x10, 0x01, 0x01, 0x11, 0x00}
		app1Len := len(thumb) + 2
		out = append(out, 0xFF, 0xE1, byte(app1Len>>8), byte(app1Len))
		out = append(out, thumb...)
	}
	// Main frame SOF marker (11-byte segment body).
	out = append(out, 0xFF, sofMarker, 0x00, 0x0B, 0x08, byte(h>>8), byte(h), byte(w>>8), byte(w), 0x01, 0x01, 0x11, 0x00)
	// Minimal SOS + EOI.
	out = append(out, 0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3F, 0x00, 0xFF, 0xD9)
	return out
}

func TestIsProgressiveJPEG(t *testing.T) {
	if isProgressiveJPEG(nil) {
		t.Fatal("nil must not be progressive")
	}
	if isProgressiveJPEG([]byte("not a jpeg")) {
		t.Fatal("non-JPEG must not be progressive")
	}
	if isProgressiveJPEG(makeSyntheticJPEGBytes(0xC0, 40000, 1800, false)) {
		t.Fatal("SOF0 baseline JPEG must return false")
	}
	if !isProgressiveJPEG(makeSyntheticJPEGBytes(0xC2, 52855, 1950, false)) {
		t.Fatal("SOF2 progressive JPEG must return true")
	}
	if !isProgressiveJPEG(makeSyntheticJPEGBytes(0xC2, 52855, 1950, true)) {
		t.Fatal("SOF2 progressive JPEG with baseline EXIF thumbnail must return true")
	}
}

func TestDecodeFullBytesForViewerProgressiveSkipsROI(t *testing.T) {
	prev := codecsSupportsJPEGRegionFn
	codecsSupportsJPEGRegionFn = func() bool { return true }
	defer func() { codecsSupportsJPEGRegionFn = prev }()

	// Construct a valid baseline and progressive oversized JPEG (20000x64).
	base := makeSyntheticJPEGBytes(0xC0, 20000, 64, false)
	_, tiBase, _, w, h, _, _, err := decodeFullBytesForViewer(base, "baseline.jpg", 0, false, false, true)
	if err != nil || tiBase == nil {
		t.Fatalf("expected baseline oversized JPEG to return ROI tiledImage, got ti=%v err=%v", tiBase, err)
	}
	defer tiBase.Release()
	if !tiBase.IsJPEGRegion() || w != 20000 || h != 64 {
		t.Fatalf("expected IsJPEGRegion=true 20000x64, got %v %dx%d", tiBase.IsJPEGRegion(), w, h)
	}

	// Progressive oversized JPEG must NOT enter the per-tile ROI fast path (it will
	// fall through to DecodeSource, which returns an error on this stub header — proving
	// ROI was cleanly bypassed).
	prog := makeSyntheticJPEGBytes(0xC2, 20000, 64, true)
	_, tiProg, _, _, _, _, _, err := decodeFullBytesForViewer(prog, "progressive.jpg", 0, false, false, true)
	if tiProg != nil && tiProg.IsJPEGRegion() {
		tiProg.Release()
		t.Fatal("expected progressive JPEG to skip per-tile JPEG ROI fast path")
	}
	if err == nil && tiProg != nil {
		tiProg.Release()
	}
}

func TestTiledImageAsyncJPEGRegionNonBlocking(t *testing.T) {
	gate := make(chan struct{})
	readyCh := make(chan struct{}, 4)

	preview := image.NewRGBA(image.Rect(0, 0, 256, 64))
	for i := 0; i < len(preview.Pix); i += 4 {
		preview.Pix[i+0], preview.Pix[i+1], preview.Pix[i+2], preview.Pix[i+3] = 20, 40, 80, 255
	}
	fb := ui.NewBitmap(preview)
	defer fb.ReleasePixels()

	ti := newJPEGRegionTiledImage([]byte("fake"), 4096, 1024, 2048, func(_ []byte, rect image.Rectangle, dst *image.RGBA) error {
		<-gate
		for y := 0; y < rect.Dy(); y++ {
			row := dst.Pix[y*dst.Stride:]
			for x := 0; x < rect.Dx()*4; x += 4 {
				row[x+0], row[x+1], row[x+2], row[x+3] = 200, 60, 40, 255
			}
		}
		return nil
	})
	ti.SetFallbackBitmap(fb)
	ti.SetOnTileReady(func() {
		select {
		case readyCh <- struct{}{}:
		default:
		}
	})

	view := func(c *ui.Context) {
		ui.Box(c).Fill().Draw(func(p *ui.Painter, box ui.Rect) {
			ti.paint(p, box, box, 0, ui.ImageOptions{})
		})
	}
	tt := ui.NewTester(view, 400, 100)

	// First frame MUST return immediately without blocking on gate.
	start := time.Now()
	tt.Frame()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		close(gate)
		ti.Release()
		t.Fatalf("paint() blocked for %v while ROI decode was gated", elapsed)
	}
	if ti.CachedCount() != 0 {
		close(gate)
		ti.Release()
		t.Fatalf("expected 0 cached tiles before async decode completes, got %d", ti.CachedCount())
	}

	// Release gate, wait for worker callback, then next frame drains into ti.tiles.
	close(gate)
	select {
	case <-readyCh:
	case <-time.After(2 * time.Second):
		ti.Release()
		t.Fatal("timed out waiting for async tile ready callback")
	}
	tt.Frame()
	if ti.CachedCount() == 0 {
		ti.Release()
		t.Fatal("expected decoded tile to be drained into cache on next paint")
	}
	ti.Release()
}
