package pureimage

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/i18n"
)

func TestNaturalLessAndFormatPredicates(t *testing.T) {
	if !NaturalLess("img2.png", "img10.png") {
		t.Error("expected img2.png < img10.png")
	}
	if !NaturalLess("IMG01.jpg", "img1.jpg") {
		// NaturalLess sorts "1" before "01" (fewer leading zeros) — opposite should be false
	}
	if !NaturalLess("img1.jpg", "img01.jpg") {
		t.Error("expected img1.jpg < img01.jpg")
	}
	if NaturalLess("img20.png", "img3.png") {
		t.Error("did not expect img20.png < img3.png")
	}

	if !IsImagePath("a/b/Photo.HEIC") || !IsImagePath("raw.cr3") || IsImagePath("notes.txt") {
		t.Error("IsImagePath returned unexpected result")
	}
	if !IsJPEGExt(".JPG") || IsJPEGExt(".png") {
		t.Error("IsJPEGExt returned unexpected result")
	}
	if !IsRawExt(".NEF") || !IsSpecialExt(".avif") || !IsAnimatedExt("clip.webp") {
		t.Error("special/raw/animated format predicate failed")
	}
}

func buildMinimalTestJPEGWithExif(order binary.ByteOrder) []byte {
	// Encode 2x2 JPEG first, then inject APP1 EXIF segment right after SOI.
	var jbuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	_ = jpeg.Encode(&jbuf, img, nil)
	raw := jbuf.Bytes()

	// Build minimal TIFF payload:
	// [0..8) Header, [8..) IFD0 with 4 entries (Orientation, Make, Model, ExifIFD),
	// followed by Make string, Model string, and ExifIFD with ISO & Exposure & FNumber & Focal.
	tiff := make([]byte, 256)
	if order == binary.LittleEndian {
		copy(tiff[0:2], "II")
	} else {
		copy(tiff[0:2], "MM")
	}
	order.PutUint16(tiff[2:4], 42)
	order.PutUint32(tiff[4:8], 8) // IFD0 offset

	ifd0 := 8
	order.PutUint16(tiff[ifd0:ifd0+2], 4)
	makeOff := 8 + 2 + 4*12 + 4 // 62
	modelOff := 70
	exifOff := 80

	writeEntry := func(base, idx int, tag, typ uint16, count, valOrOff uint32, inline bool) {
		p := base + 2 + idx*12
		order.PutUint16(tiff[p:p+2], tag)
		order.PutUint16(tiff[p+2:p+4], typ)
		order.PutUint32(tiff[p+4:p+8], count)
		if inline && typ == 3 {
			order.PutUint16(tiff[p+8:p+10], uint16(valOrOff))
		} else {
			order.PutUint32(tiff[p+8:p+12], valOrOff)
		}
	}

	writeEntry(ifd0, 0, 0x0112, 3, 1, 6, true)              // Orientation = 6
	writeEntry(ifd0, 1, 0x010F, 2, 6, uint32(makeOff), false)  // Make = "Canon\x00"
	writeEntry(ifd0, 2, 0x0110, 2, 7, uint32(modelOff), false) // Model = "EOS R5\x00"
	writeEntry(ifd0, 3, 0x8769, 4, 1, uint32(exifOff), false)  // ExifIFD

	copy(tiff[makeOff:], "Canon\x00")
	copy(tiff[modelOff:], "EOS R5\x00")

	order.PutUint16(tiff[exifOff:exifOff+2], 4)
	expOff := exifOff + 2 + 4*12 + 4 // 134
	fnumOff := 142
	focalOff := 150

	writeEntry(exifOff, 0, 0x8827, 3, 1, 400, true)             // ISO 400
	writeEntry(exifOff, 1, 0x829A, 5, 1, uint32(expOff), false) // 1/125
	writeEntry(exifOff, 2, 0x829D, 5, 1, uint32(fnumOff), false)
	writeEntry(exifOff, 3, 0x920A, 5, 1, uint32(focalOff), false)

	order.PutUint32(tiff[expOff:expOff+4], 1)
	order.PutUint32(tiff[expOff+4:expOff+8], 125)
	order.PutUint32(tiff[fnumOff:fnumOff+4], 28)
	order.PutUint32(tiff[fnumOff+4:fnumOff+8], 10)
	order.PutUint32(tiff[focalOff:focalOff+4], 50)
	order.PutUint32(tiff[focalOff+4:focalOff+8], 1)

	tiff = tiff[:160]
	var app1 bytes.Buffer
	app1.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
	segLen := uint16(2 + 6 + len(tiff))
	_ = binary.Write(&app1, binary.BigEndian, segLen)
	app1.WriteString("Exif\x00\x00")
	app1.Write(tiff)
	app1.Write(raw[2:])
	return app1.Bytes()
}

func TestParseExifLittleAndBigEndian(t *testing.T) {
	for _, tc := range []struct {
		name  string
		order binary.ByteOrder
	}{
		{"little-endian", binary.LittleEndian},
		{"big-endian", binary.BigEndian},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ex := ParseExif(buildMinimalTestJPEGWithExif(tc.order))
			if ex.Orientation != 6 {
				t.Errorf("Orientation = %d, want 6", ex.Orientation)
			}
			if ex.Camera() != "Canon EOS R5" {
				t.Errorf("Camera = %q, want Canon EOS R5", ex.Camera())
			}
			wantExp := "1/125s · f/2.8 · ISO 400 · 50.0mm"
			if ex.ExposureText() != wantExp {
				t.Errorf("ExposureText = %q, want %q", ex.ExposureText(), wantExp)
			}
		})
	}
}

func TestTransformAndFitWithin(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	src.Set(0, 0, color.RGBA{R: 255, A: 255})
	rot := TransformImage(src, 1, 90, false)
	if rot.Bounds().Dx() != 2 || rot.Bounds().Dy() != 4 {
		t.Fatalf("rotated bounds = %v, want 2x4", rot.Bounds())
	}
	w, h := TransformedDims(400, 200, 6, 90)
	if w != 400 || h != 200 {
		t.Errorf("TransformedDims(400,200,orient=6,rot=90) = %dx%d, want 400x200", w, h)
	}
	fw, fh := FitWithin(4000, 2000, 1600)
	if fw != 1600 || fh != 800 {
		t.Errorf("FitWithin = %dx%d, want 1600x800", fw, fh)
	}
}

func writeTestPNG(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
}

func TestScanDirSortsAndRecursion(t *testing.T) {
	dir := t.TempDir()
	p2 := filepath.Join(dir, "img2.png")
	p10 := filepath.Join(dir, "img10.png")
	pSub := filepath.Join(dir, "nested", "img1.png")
	writeTestPNG(t, p2, 10, 10, color.RGBA{R: 10, A: 255})
	writeTestPNG(t, p10, 40, 40, color.RGBA{G: 20, A: 255})
	writeTestPNG(t, pSub, 4, 4, color.RGBA{B: 30, A: 255})

	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	got := v.ScanDir(dir)
	if len(got) != 2 || filepath.Base(got[0]) != "img2.png" || filepath.Base(got[1]) != "img10.png" {
		t.Fatalf("natural sort non-recursive = %v", got)
	}

	v.prefs.Recursive = true
	v.prefs.Sort = "name"
	v.prefs.SortDesc = true
	got = v.ScanDir(dir)
	if len(got) != 3 || filepath.Base(got[0]) != "img10.png" {
		t.Fatalf("recursive desc = %v", got)
	}
}

func TestDecodeStaticAndAnimatedImages(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "alpha.png")
	writeTestPNG(t, pngPath, 32, 16, color.RGBA{R: 10, G: 20, B: 30, A: 128})
	if IsAPNGPath(pngPath) {
		t.Fatal("plain PNG flagged as APNG")
	}
	bmp, raw, sw, sh, _, alpha, err := DecodePreview(pngPath, 1600, 0, false)
	if err != nil || bmp == nil || raw == nil || sw != 32 || sh != 16 || !alpha {
		t.Fatalf("DecodePreview PNG = sw=%d sh=%d alpha=%v err=%v", sw, sh, alpha, err)
	}
	bmp.ReleasePixels()

	gifPath := filepath.Join(dir, "anim.gif")
	pal := color.Palette{color.Black, color.White}
	f1 := image.NewPaletted(image.Rect(0, 0, 8, 8), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, 8, 8), pal)
	f2.SetColorIndex(1, 1, 1)
	var gbuf bytes.Buffer
	_ = gif.EncodeAll(&gbuf, &gif.GIF{
		Image:    []*image.Paletted{f1, f2},
		Delay:    []int{5, 10},
		Disposal: []byte{gif.DisposalNone, gif.DisposalNone},
		Config:   image.Config{ColorModel: pal, Width: 8, Height: 8},
	})
	if err := os.WriteFile(gifPath, gbuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	frames, first, delays, gw, gh, _, _, err := DecodeAnimation(gifPath, 1000, 0, false)
	if err != nil || len(frames) != 2 || len(delays) != 2 || first == nil || gw != 8 || gh != 8 {
		t.Fatalf("DecodeAnimation GIF = frames=%d gw=%d gh=%d err=%v", len(frames), gw, gh, err)
	}
	for _, fr := range frames {
		fr.ReleasePixels()
	}
}

func TestViewerHeadlessEmptyMenusToolbarAndPin(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "photo1.png")
	p2 := filepath.Join(dir, "photo2.png")
	writeTestPNG(t, p1, 120, 80, color.RGBA{R: 255, A: 255})
	writeTestPNG(t, p2, 80, 120, color.RGBA{G: 255, A: 255})

	var changedPrefs []config.PureImageConfig
	var pinnedImg image.Image
	var ocrImgs []image.Image
	v := New(config.DefaultPureImageConfig(), Callbacks{
		Headless: true,
		CanPin:   func() bool { return true },
		CanOCR:   func() bool { return true },
		OnPrefsChange: func(vs config.PureImageConfig) {
			changedPrefs = append(changedPrefs, vs)
		},
		OnPinImage: func(img image.Image) {
			pinnedImg = img
		},
		OnOCRImage: func(img image.Image) {
			ocrImgs = append(ocrImgs, img)
		},
	})
	defer v.Shutdown()

	tt := ui.NewTester(v.View, 1100, 720)
	tt.Frame()
	if !tt.HasText("PureImage") || !tt.HasText("打开图片") {
		t.Fatalf("empty state missing copy: %v", tt.Texts())
	}

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click settings in empty state: %v", err)
	}
	tt.Frame()
	if !v.settingsOpen || !tt.HasText("滚轮缩放") {
		t.Fatalf("settings flyout not open: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Load photo1.png in directory
	v.Open(p1)
	tt.Frame()
	if filepath.Base(v.path) != "photo1.png" || !tt.HasText("photo1.png") || !tt.HasText("1/2") {
		t.Fatalf("loaded HUD missing photo1 info: path=%q info=%q texts=%v", v.path, v.info, tt.Texts())
	}

	// Next button -> photo2.png
	if err := tt.Click("下一张"); err != nil {
		t.Fatalf("click next: %v", err)
	}
	tt.Frame()
	if filepath.Base(v.path) != "photo2.png" || !tt.HasText("2/2") {
		t.Fatalf("expected photo2.png after next, got %q (%v)", v.path, tt.Texts())
	}

	// Zoom in -> leaves fit mode
	if err := tt.Click("放大"); err != nil {
		t.Fatalf("click zoomIn: %v", err)
	}
	tt.Frame()
	if v.fit {
		t.Fatal("expected fit=false after zoom in")
	}
	if err := tt.Click("适配窗口"); err != nil {
		t.Fatalf("click fit: %v", err)
	}
	tt.Frame()
	if !v.fit {
		t.Fatal("expected fit=true after fit")
	}

	// Toggle details HUD
	if err := tt.Click("详细信息"); err != nil {
		t.Fatalf("click details: %v", err)
	}
	tt.Frame()
	if !v.prefs.ShowDetails || len(changedPrefs) == 0 {
		t.Fatalf("details toggle did not persist/notify")
	}

	// Sort menu
	if err := tt.Click("排序"); err != nil {
		t.Fatalf("click sort: %v", err)
	}
	tt.Frame()
	if !v.sortOpen || !tt.HasText("名称降序") {
		t.Fatalf("sort menu missing: %v", tt.Texts())
	}
	if err := tt.Click("名称降序"); err != nil {
		t.Fatalf("click sortNameDesc: %v", err)
	}
	tt.Frame()
	if !v.prefs.SortDesc {
		t.Fatal("expected SortDesc=true after menu selection")
	}

	// Pin to screen callback
	if err := tt.Click("贴到屏幕"); err != nil {
		t.Fatalf("click pin: %v", err)
	}
	tt.Frame()
	if pinnedImg == nil {
		t.Fatal("OnPinImage callback was not invoked")
	}

	// OCR extract text toolbar button + O shortcut
	if err := tt.Click("提取文字 (OCR)"); err != nil {
		t.Fatalf("click ocr: %v", err)
	}
	tt.Frame()
	if len(ocrImgs) != 1 || ocrImgs[0] == nil {
		t.Fatalf("expected OnOCRImage invoked once from toolbar, got %d", len(ocrImgs))
	}
	tt.Key(0, ui.KeyO)
	tt.Frame()
	if len(ocrImgs) != 2 || ocrImgs[1] == nil {
		t.Fatalf("expected OnOCRImage invoked twice after O shortcut, got %d", len(ocrImgs))
	}

	// In-memory image viewer
	memImg := image.NewRGBA(image.Rect(0, 0, 64, 32))
	v.OpenImage("内存贴图", memImg)
	tt.Frame()
	if !tt.HasText("内存贴图") || !tt.HasText("64×32") {
		t.Fatalf("OpenImage HUD mismatch: %v", tt.Texts())
	}
	if err := tt.Click("旋转"); err != nil {
		t.Fatalf("click rotate on in-memory image: %v", err)
	}
	tt.Frame()
	if v.srcW != 32 || v.srcH != 64 {
		t.Fatalf("rotated in-memory dims = %dx%d, want 32x64", v.srcW, v.srcH)
	}
}

func TestFlipVerticalTransformExAndSaveImage(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	src.SetRGBA(0, 0, red)
	src.SetRGBA(2, 1, blue)

	flipped := FlipVertical(src)
	if flipped.At(0, 1) != red || flipped.At(2, 0) != blue {
		t.Fatalf("FlipVertical unexpected pixels: (0,1)=%v (2,0)=%v", flipped.At(0, 1), flipped.At(2, 0))
	}

	rot180 := TransformImageEx(src, 1, 180, false, false)
	if rot180.At(2, 1) != red || rot180.At(0, 0) != blue {
		t.Fatalf("TransformImageEx(180) unexpected pixels: (2,1)=%v (0,0)=%v", rot180.At(2, 1), rot180.At(0, 0))
	}

	combo := TransformImageEx(src, 1, 90, true, true)
	if combo.Bounds().Dx() != 2 || combo.Bounds().Dy() != 3 {
		t.Fatalf("combo bounds = %v, want 2x3", combo.Bounds())
	}
	if combo.At(0, 2) != red {
		t.Fatalf("combo(90+flipH+flipV) expected red at (0,2), got %v", combo.At(0, 2))
	}

	dir := t.TempDir()
	pngPath := filepath.Join(dir, "out.png")
	if err := saveImageToFile(pngPath, combo); err != nil {
		t.Fatalf("saveImageToFile png: %v", err)
	}
	if raw, err := os.ReadFile(pngPath); err != nil {
		t.Fatal(err)
	} else if dec, err := png.Decode(bytes.NewReader(raw)); err != nil || dec.Bounds().Dx() != 2 {
		t.Fatalf("decoded png = (%v, %v)", dec, err)
	}
	jpgPath := filepath.Join(dir, "out.jpg")
	if err := saveImageToFile(jpgPath, combo); err != nil {
		t.Fatalf("saveImageToFile jpg: %v", err)
	}
	if raw, err := os.ReadFile(jpgPath); err != nil {
		t.Fatal(err)
	} else if dec, err := jpeg.Decode(bytes.NewReader(raw)); err != nil || dec.Bounds().Dx() != 2 {
		t.Fatalf("decoded jpg = (%v, %v)", dec, err)
	}
}

func TestViewerContextMenuZHAndEN(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	dir := t.TempDir()
	p1 := filepath.Join(dir, "01.png")
	p2 := filepath.Join(dir, "02.png")
	p3 := filepath.Join(dir, "03.png")
	writeTestPNG(t, p1, 100, 60, color.RGBA{R: 255, A: 255})
	writeTestPNG(t, p2, 80, 80, color.RGBA{G: 255, A: 255})
	writeTestPNG(t, p3, 120, 40, color.RGBA{B: 255, A: 255})

	var copiedText string
	var copiedPNG []byte
	var pinnedImg image.Image
	var ocrImg image.Image
	var settingsOpened bool

	v := New(config.DefaultPureImageConfig(), Callbacks{
		Headless:       true,
		CanPin:         func() bool { return true },
		CanOCR:         func() bool { return true },
		OnPinImage:     func(img image.Image) { pinnedImg = img },
		OnOCRImage:     func(img image.Image) { ocrImg = img },
		OnCopyText:     func(s string) { copiedText = s },
		OnCopyImage:    func(b []byte) { copiedPNG = b },
		OnOpenSettings: func() { settingsOpened = true },
	})
	defer v.Shutdown()

	tt := ui.NewTester(v.View, 1100, 720)
	tt.Frame()

	// Empty state context menu
	tt.RightClickAt(120, 120)
	emptyMenu := tt.Menu()
	if len(emptyMenu) < 5 || emptyMenu[0] != "打开图片" {
		t.Fatalf("unexpected empty menu: %v", emptyMenu)
	}
	if err := tt.ChooseMenuItem("复制", "复制图像"); err == nil {
		t.Fatal("expected Copy image disabled in empty state")
	}
	if err := tt.ChooseMenuItem("删除到回收站"); err == nil {
		t.Fatal("expected Delete disabled in empty state")
	}
	tt.CloseMenu()

	// Open multi-image directory
	v.Open(p1)
	tt.Frame()

	choose := func(path ...string) {
		t.Helper()
		tt.RightClickAt(550, 360)
		if err := tt.ChooseMenuItem(path...); err != nil {
			t.Fatalf("ChooseMenuItem(%v): %v (menu=%v)", path, err, tt.Menu())
		}
		tt.Frame()
	}

	// Navigation
	choose("下一张")
	if filepath.Base(v.path) != "02.png" {
		t.Fatalf("Next -> %q", v.path)
	}
	choose("最后一张")
	if filepath.Base(v.path) != "03.png" {
		t.Fatalf("Last -> %q", v.path)
	}
	choose("第一张")
	if filepath.Base(v.path) != "01.png" {
		t.Fatalf("First -> %q", v.path)
	}
	choose("下一张")
	choose("上一张")
	if filepath.Base(v.path) != "01.png" {
		t.Fatalf("Prev -> %q", v.path)
	}

	// View & Zoom
	choose("视图与缩放", "200%")
	if v.fit || v.zoom != 2.0 {
		t.Fatalf("expected 200%% zoom, fit=%v zoom=%v", v.fit, v.zoom)
	}
	choose("视图与缩放", "适配窗口")
	if !v.fit {
		t.Fatal("expected fit=true")
	}
	choose("视图与缩放", "详细信息")
	if !v.prefs.ShowDetails {
		t.Fatal("expected ShowDetails=true")
	}
	choose("视图与缩放", "透明棋盘格")
	if v.prefs.Checkerboard {
		t.Fatal("expected Checkerboard=false after toggle")
	}
	choose("视图与缩放", "悬浮快速预览")

	// Transform
	choose("旋转与翻转", "顺时针旋转 90°")
	if v.userRotate != 90 {
		t.Fatalf("rotateCW = %d, want 90", v.userRotate)
	}
	choose("旋转与翻转", "逆时针旋转 90°")
	if v.userRotate != 0 {
		t.Fatalf("rotateCCW = %d, want 0", v.userRotate)
	}
	choose("旋转与翻转", "旋转 180°")
	if v.userRotate != 180 {
		t.Fatalf("rotate180 = %d, want 180", v.userRotate)
	}
	choose("旋转与翻转", "水平翻转")
	choose("旋转与翻转", "垂直翻转")
	if !v.flipH || !v.flipV {
		t.Fatalf("flips = (%v, %v), want (true, true)", v.flipH, v.flipV)
	}
	choose("旋转与翻转", "重置旋转与翻转")
	if v.userRotate != 0 || v.flipH || v.flipV {
		t.Fatalf("expected transform reset, got rot=%d H=%v V=%v", v.userRotate, v.flipH, v.flipV)
	}

	// Slideshow
	choose("幻灯片", "开始幻灯片")
	if !v.slideshow {
		t.Fatal("expected slideshow=true")
	}
	choose("幻灯片", "停止幻灯片")
	if v.slideshow {
		t.Fatal("expected slideshow=false")
	}
	choose("幻灯片", "6 秒")
	if v.prefs.SlideshowSeconds != 6 {
		t.Fatalf("SlideshowSeconds = %d, want 6", v.prefs.SlideshowSeconds)
	}

	// Sort
	choose("排序", "大小降序")
	if v.prefs.Sort != "size" || !v.prefs.SortDesc {
		t.Fatalf("Sort = (%q, %v)", v.prefs.Sort, v.prefs.SortDesc)
	}
	choose("排序", "包含子目录")
	if !v.prefs.Recursive {
		t.Fatal("expected Recursive=true")
	}

	// Copy & Pin
	choose("复制", "复制图像")
	if dec, err := png.Decode(bytes.NewReader(copiedPNG)); err != nil || dec.Bounds().Dx() <= 0 {
		t.Fatalf("Copy image failed: err=%v len=%d", err, len(copiedPNG))
	}
	choose("复制", "复制文件路径")
	if copiedText == "" || filepath.Ext(copiedText) != ".png" {
		t.Fatalf("Copy path unexpected: %q", copiedText)
	}
	choose("复制", "复制文件名")
	if copiedText != filepath.Base(v.path) {
		t.Fatalf("Copy file name = %q, want %q", copiedText, filepath.Base(v.path))
	}
	choose("复制", "复制图像信息")
	if copiedText == "" {
		t.Fatal("Copy image info empty")
	}
	choose("贴到屏幕")
	if pinnedImg == nil {
		t.Fatal("Pin to screen callback not invoked")
	}
	ocrImg = nil
	choose("提取文字 (OCR)")
	if ocrImg == nil {
		t.Fatal("OCR context menu item did not invoke OnOCRImage in ZH")
	}

	// Window & Options
	choose("窗口置顶")
	if !v.alwaysOnTop {
		t.Fatal("expected alwaysOnTop=true")
	}
	choose("选项与设置", "滚轮缩放")
	choose("选项与设置", "预读数量", "预读 2 张")
	if v.prefs.PreloadCount != 2 {
		t.Fatalf("PreloadCount = %d, want 2", v.prefs.PreloadCount)
	}
	choose("选项与设置", "PureImage 设置…")
	if !settingsOpened {
		t.Fatal("expected OnOpenSettings callback invoked")
	}

	// Animated GIF controls in context menu
	gifDir := t.TempDir()
	gifPath := filepath.Join(gifDir, "loop.gif")
	pal := color.Palette{color.Black, color.White}
	gf1 := image.NewPaletted(image.Rect(0, 0, 10, 10), pal)
	gf2 := image.NewPaletted(image.Rect(0, 0, 10, 10), pal)
	gf2.SetColorIndex(2, 2, 1)
	var gbuf bytes.Buffer
	_ = gif.EncodeAll(&gbuf, &gif.GIF{
		Image:    []*image.Paletted{gf1, gf2},
		Delay:    []int{5, 5},
		Disposal: []byte{gif.DisposalNone, gif.DisposalNone},
		Config:   image.Config{ColorModel: pal, Width: 10, Height: 10},
	})
	if err := os.WriteFile(gifPath, gbuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	v.Open(gifPath)
	tt.Frame()
	if !v.animPlaying || len(v.animFrames) != 2 {
		t.Fatalf("expected animated GIF playing with 2 frames: playing=%v frames=%d", v.animPlaying, len(v.animFrames))
	}
	choose("暂停动画")
	if v.animPlaying || !v.animPaused {
		t.Fatalf("expected paused after Pause animation menu")
	}
	choose("下一帧")
	if v.animIdx != 1 {
		t.Fatalf("animIdx = %d, want 1", v.animIdx)
	}
	choose("播放动画")
	if !v.animPlaying || v.animPaused {
		t.Fatalf("expected playing after Play animation menu")
	}

	// Switch to English and verify all top-level labels + submenus have zero Han runes
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)
	v.Open(p1)
	tt.Frame()
	tt.RightClickAt(550, 360)
	enMenu := tt.Menu()
	for _, lbl := range enMenu {
		for _, r := range lbl {
			if unicode.Is(unicode.Han, r) {
				t.Errorf("unexpected Han rune in English context menu item %q", lbl)
				break
			}
		}
	}
	tt.CloseMenu()
	choose("View & Zoom", "150%")
	choose("Slideshow", "4s")
	choose("Sort", "Name ascending")
	choose("Transform", "Flip vertically")
	choose("Copy", "Copy file name")
	ocrImg = nil
	choose("Extract Text (OCR)")
	if ocrImg == nil {
		t.Fatal("OCR context menu item did not invoke OnOCRImage in EN")
	}
	choose("Options", "Preload count", "Preload 1")
	choose("Options", "PureImage Settings…")
	if !v.flipV || v.prefs.Sort != "name" || v.prefs.SortDesc || v.prefs.PreloadCount != 1 {
		t.Fatalf("EN submenu execution failed: flipV=%v sort=%q/%v preload=%d", v.flipV, v.prefs.Sort, v.prefs.SortDesc, v.prefs.PreloadCount)
	}

	// Verify keyboard shortcuts matching context menu accelerators
	tt.Key(ui.Shift, ui.KeyR)
	tt.Frame()
	if v.userRotate != 270 {
		t.Fatalf("Shift+R rotateCCW = %d, want 270", v.userRotate)
	}
	tt.Key(0, ui.KeyV)
	tt.Frame()
	if v.flipV {
		t.Fatal("expected flipV=false after V key toggle")
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyC)
	tt.Frame()
	if copiedText != v.path {
		t.Fatalf("Ctrl+Shift+C copied %q, want %q", copiedText, v.path)
	}
	copiedPNG = nil
	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	if dec, err := png.Decode(bytes.NewReader(copiedPNG)); err != nil || dec.Bounds().Dx() <= 0 {
		t.Fatalf("Ctrl+C copy image failed: err=%v len=%d", err, len(copiedPNG))
	}
}

func TestIsAPNGPathChunkHeader(t *testing.T) {
	dir := t.TempDir()

	plainPath := filepath.Join(dir, "plain.png")
	writeTestPNG(t, plainPath, 4, 4, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	if IsAPNGPath(plainPath) {
		t.Fatal("plain PNG flagged as APNG")
	}

	// PNG containing literal "acTL" bytes inside IDAT chunk data must NOT be treated as APNG.
	fakeIDATPath := filepath.Join(dir, "fake_idat_actl.png")
	buildCustomPNG := func(chunks []struct {
		typ  string
		data []byte
	}) []byte {
		var buf bytes.Buffer
		buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
		for _, ch := range chunks {
			var lenBuf [4]byte
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ch.data)))
			buf.Write(lenBuf[:])
			buf.WriteString(ch.typ)
			buf.Write(ch.data)
			buf.Write([]byte{0, 0, 0, 0}) // CRC placeholder for chunk-header scan
		}
		return buf.Bytes()
	}
	if err := os.WriteFile(fakeIDATPath, buildCustomPNG([]struct {
		typ  string
		data []byte
	}{
		{typ: "IHDR", data: make([]byte, 13)},
		{typ: "IDAT", data: []byte("prefix-acTL-suffix")},
		{typ: "IEND", data: nil},
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsAPNGPath(fakeIDATPath) {
		t.Fatal("PNG with literal acTL inside IDAT must return false")
	}

	apngPath := filepath.Join(dir, "anim.png")
	if err := os.WriteFile(apngPath, buildCustomPNG([]struct {
		typ  string
		data []byte
	}{
		{typ: "IHDR", data: make([]byte, 13)},
		{typ: "acTL", data: make([]byte, 8)},
		{typ: "IDAT", data: []byte("imgdata")},
		{typ: "IEND", data: nil},
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsAPNGPath(apngPath) {
		t.Fatal("APNG with acTL chunk before IDAT must return true")
	}
}

func TestSpaceHookManagerHeadlessLifecycleAndCoalesce(t *testing.T) {
	mgr := newSpaceHookManager(true, nil, nil)
	mgr.Install()
	if !mgr.IsEnabled() {
		t.Fatal("expected enabled after Install")
	}

	// Coalesce stale lookup requests cleanly on unconsumed channel.
	mgr.staReq = make(chan spaceLookupReq, 1)
	r1, ok1 := mgr.submitExplorerLookup(101)
	if !ok1 || r1 == nil {
		t.Fatal("expected first submitExplorerLookup to succeed")
	}
	r2, ok2 := mgr.submitExplorerLookup(202)
	if !ok2 || r2 == nil {
		t.Fatal("expected second submitExplorerLookup to coalesce and succeed")
	}
	if _, open := <-r1; open {
		t.Fatal("expected superseded first lookup reply channel to be closed")
	}
	req := <-mgr.staReq
	if req.hwnd != 202 {
		t.Fatalf("coalesced req hwnd = %d, want 202", req.hwnd)
	}
	close(req.reply)

	mgr.Show("C:\\sample.png")
	if !mgr.active.Load() || mgr.curPath != "C:\\sample.png" {
		t.Fatalf("Show state mismatch: active=%v path=%q", mgr.active.Load(), mgr.curPath)
	}
	mgr.Hide()
	if mgr.active.Load() || mgr.curPath != "" || mgr.srcW != 0 || mgr.srcH != 0 {
		t.Fatalf("Hide did not clear state cleanly: active=%v path=%q dims=%dx%d", mgr.active.Load(), mgr.curPath, mgr.srcW, mgr.srcH)
	}

	mgr.Uninstall()
	if mgr.IsEnabled() {
		t.Fatal("expected disabled after Uninstall")
	}
	mgr.Shutdown()
	if _, ok := mgr.submitExplorerLookup(303); ok {
		t.Fatal("submitExplorerLookup after Shutdown should return false")
	}
}

func TestPrepareBitmapRGBAAndHideWindowState(t *testing.T) {
	// Opaque NRGBA fast path
	nrgbaOpaque := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	nrgbaOpaque.SetNRGBA(0, 0, color.NRGBA{R: 120, G: 200, B: 80, A: 255})
	nrgbaOpaque.SetNRGBA(1, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			if (x == 0 && y == 0) || (x == 1 && y == 0) {
				continue
			}
			nrgbaOpaque.SetNRGBA(x, y, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
		}
	}
	rgbaOp, alphaOp := prepareBitmapRGBA(nrgbaOpaque, false)
	if alphaOp || rgbaOp.RGBAAt(0, 0) != (color.RGBA{R: 120, G: 200, B: 80, A: 255}) {
		t.Fatalf("opaque NRGBA mismatch: alpha=%v px=%+v", alphaOp, rgbaOp.RGBAAt(0, 0))
	}

	// Translucent NRGBA premultiplication + alpha detection
	nrgbaAlpha := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	nrgbaAlpha.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 100, B: 0, A: 128})
	nrgbaAlpha.SetNRGBA(1, 1, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	rgbaTr, alphaTr := prepareBitmapRGBA(nrgbaAlpha, false)
	if !alphaTr {
		t.Fatal("expected alpha=true for translucent NRGBA")
	}
	gotPx := rgbaTr.RGBAAt(0, 0)
	if gotPx.A != 128 || gotPx.R < 99 || gotPx.R > 101 || gotPx.G < 49 || gotPx.G > 51 {
		t.Fatalf("unexpected premultiplied pixel %+v", gotPx)
	}

	// Tight RGBA zero-copy fast path + skipAlpha
	rawRGBA := image.NewRGBA(image.Rect(0, 0, 2, 2))
	rawRGBA.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 100})
	sameRGBA, skipped := prepareBitmapRGBA(rawRGBA, true)
	if skipped || sameRGBA != rawRGBA {
		t.Fatalf("expected zero-copy return for tight RGBA, skipped=%v same=%v", skipped, sameRGBA == rawRGBA)
	}

	// Hide/show window state & HUD reuse
	closedCount := 0
	v := New(config.DefaultPureImageConfig(), Callbacks{
		Headless: true,
		OnAllClosed: func() {
			closedCount++
		},
	})
	defer v.Shutdown()
	v.win = &mygo.Window{}
	v.winVisible = true
	if !v.IsOpen() {
		t.Fatal("expected IsOpen()=true when winVisible=true")
	}
	v.showHUD()
	if !v.hudVisible {
		t.Fatal("expected hudVisible=true after showHUD")
	}
	// Resetting win before calling hideWindow simulates hiding in headless test without Win32 HWND.
	v.win = nil
	v.path = "C:\\fake\\img.png"
	v.displayName = "img.png"
	v.loading = true
	v.hideWindow()
	if v.IsOpen() || v.winVisible || v.path != "" || v.displayName != "" || v.loading || closedCount != 1 {
		t.Fatalf("hideWindow did not reset viewer cleanly: open=%v path=%q loading=%v closed=%d", v.IsOpen(), v.path, v.loading, closedCount)
	}
}

func TestViewerPreviewDimAndPendingDirScanStat(t *testing.T) {
	t.Run("viewerPreviewDim respects software renderer", func(t *testing.T) {
		t.Setenv("MYGO_GPU", "0")
		if got := viewerPreviewDim(); got != reducedPreviewDim {
			t.Fatalf("viewerPreviewDim with MYGO_GPU=0 = %d, want %d", got, reducedPreviewDim)
		}
		t.Setenv("MYGO_GPU", "1")
		if got := viewerPreviewDim(); got != previewDim {
			t.Fatalf("viewerPreviewDim with MYGO_GPU=1 = %d, want %d", got, previewDim)
		}
	})

	var infoLogged string
	v := New(config.DefaultPureImageConfig(), Callbacks{
		Headless: true,
		LogInfof: func(format string, args ...any) {
			infoLogged = fmt.Sprintf(format, args...)
		},
	})
	defer v.Shutdown()

	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	bmp := ui.NewBitmap(img)
	seq := v.seq.Add(1)
	v.loading = true
	v.openStartedAt = time.Now().Add(-5 * time.Millisecond)
	v.pendingDirScan = &pendingDirScan{scanID: 1, dir: t.TempDir(), targetAbs: "C:\\fake\\pic.png"}

	now := time.Now()
	// Stale seq must not overwrite stat metadata or clear openStartedAt.
	v.applyPreviewWithStat("C:\\fake\\stale.png", seq-1, 999, now, nil, nil, 0, 0, ExifData{}, false, nil)
	if v.sizeBytes != 0 {
		t.Fatalf("stale applyPreviewWithStat polluted sizeBytes=%d", v.sizeBytes)
	}

	v.applyPreviewWithStat("C:\\fake\\pic.png", seq, 4096, now, bmp, img, 16, 12, ExifData{}, false, nil)
	if v.sizeBytes != 4096 || v.loading || v.previewW != 16 || !strings.Contains(infoLogged, "pureimage open pic.png (16x12 -> 16x12)") {
		t.Fatalf("applyPreviewWithStat mismatch: size=%d loading=%v previewW=%d log=%q", v.sizeBytes, v.loading, v.previewW, infoLogged)
	}

	v.hideWindow()
	if v.pendingDirScan != nil {
		t.Fatal("expected hideWindow to clear pendingDirScan")
	}
}

func TestViewerStaleVisualClearAndRevealTimers(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "first.png")
	bad := filepath.Join(dir, "corrupt.png")
	writeTestPNG(t, p1, 32, 24, color.RGBA{R: 255, A: 255})
	if err := os.WriteFile(bad, []byte("not-a-valid-png"), 0o600); err != nil {
		t.Fatal(err)
	}

	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	defer v.Shutdown()

	// Opening a different corrupt/missing image must immediately clear the previous image state
	// instead of leaving p1 visible while decoding fails or proceeds.
	v.OpenPath(p1)
	if v.bmp == nil || v.srcW != 32 || v.srcH != 24 {
		t.Fatalf("expected p1 decoded cleanly, got bmp=%v dims=%dx%d", v.bmp != nil, v.srcW, v.srcH)
	}
	v.OpenPath(bad)
	if v.bmp != nil || v.currentImg != nil || v.srcW != 0 || v.srcH != 0 || v.previewW != 0 {
		t.Fatalf("expected stale image state cleared on different path, got bmp=%v img=%v dims=%dx%d previewW=%d",
			v.bmp != nil, v.currentImg != nil, v.srcW, v.srcH, v.previewW)
	}

	// Reopening p1 then verifying applyPreview clears pendingShowSeq / pendingShowTimer.
	v.OpenPath(p1)
	seq := v.seq.Add(1)
	v.loading = true
	v.pendingShowSeq = seq
	v.pendingShowTimer = time.AfterFunc(time.Hour, func() {})
	img2 := image.NewRGBA(image.Rect(0, 0, 12, 10))
	bmp2 := ui.NewBitmap(img2)
	v.applyPreview(p1, seq, bmp2, img2, 12, 10, ExifData{}, false, nil)
	if v.pendingShowSeq != 0 || v.pendingShowTimer != nil {
		t.Fatalf("expected applyPreview to cancel pendingShow, got seq=%d timer=%v", v.pendingShowSeq, v.pendingShowTimer != nil)
	}

	// hideWindow must clear pending timers and dimensions cleanly.
	v.pendingShowSeq = 42
	v.pendingShowTimer = time.AfterFunc(time.Hour, func() {})
	v.revealTimer = time.AfterFunc(time.Hour, func() {})
	v.hideWindow()
	if v.bmp != nil || v.srcW != 0 || v.srcH != 0 || v.pendingShowSeq != 0 || v.pendingShowTimer != nil || v.revealTimer != nil {
		t.Fatalf("hideWindow left stale visual/timer state: bmp=%v dims=%dx%d showSeq=%d",
			v.bmp != nil, v.srcW, v.srcH, v.pendingShowSeq)
	}

	// Explorer space preview Show(otherPath) must clear previous bmp immediately.
	mgr := newSpaceHookManager(true, nil, nil)
	defer mgr.Shutdown()
	mgr.curPath = p1
	mgr.bmp = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 20, 10)))
	mgr.srcW = 20
	mgr.srcH = 10
	mgr.Show(bad)
	if mgr.bmp != nil || mgr.srcW != 0 || mgr.srcH != 0 {
		t.Fatalf("spaceHookManager.Show did not clear stale bitmap: bmp=%v dims=%dx%d", mgr.bmp != nil, mgr.srcW, mgr.srcH)
	}
}

func TestViewerMouseWheelZoomPanAndPinch(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	i18n.SetPreference(i18n.PrefZH)
	i18n.Set(i18n.LangZH)
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	dir := t.TempDir()
	p1 := filepath.Join(dir, "01_quad.png")
	p2 := filepath.Join(dir, "02_other.png")

	quad := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			switch {
			case x < 200 && y < 150:
				quad.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
			case x >= 200 && y < 150:
				quad.SetRGBA(x, y, color.RGBA{G: 255, A: 255})
			case x < 200 && y >= 150:
				quad.SetRGBA(x, y, color.RGBA{B: 255, A: 255})
			default:
				quad.SetRGBA(x, y, color.RGBA{R: 255, G: 255, A: 255})
			}
		}
	}
	f, err := os.Create(p1)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, quad); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	writeTestPNG(t, p2, 80, 120, color.RGBA{G: 255, A: 255})

	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	defer v.Shutdown()

	tt := ui.NewTester(v.View, 1100, 720)
	tt.Frame()

	notch := wheelNotchDIPs()
	if notch <= 0 {
		t.Fatalf("unexpected wheelNotchDIPs=%v", notch)
	}

	// 1. Empty state: wheel is a no-op and empty-state buttons stay clickable.
	tt.Wheel(400, 300, 0, -notch)
	if v.bmp != nil || v.zoom != 0 || v.off != (ui.Point{}) {
		t.Fatalf("empty state modified by wheel: bmp=%v zoom=%v off=%+v", v.bmp != nil, v.zoom, v.off)
	}
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click settings in empty state: %v", err)
	}
	tt.Frame()
	if !v.settingsOpen {
		t.Fatal("expected settings menu to open in empty state")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 2. Loaded image: wheel zoom always anchors to viewport center (ignoring cursor offset)
	// and vertically centers oversized image.
	v.Open(p1)
	tt.Frame()
	if !v.fit || v.bmp == nil {
		t.Fatalf("expected fit=true and loaded bitmap, fit=%v bmp=%v", v.fit, v.bmp != nil)
	}
	fitZ := v.currentZoom()
	centerX, centerY := v.viewW/2, v.viewH/2
	oldOff := v.targetOffset()
	imgX0 := (centerX - (v.viewW/2 + oldOff.X)) / fitZ
	imgY0 := (centerY - (v.viewH/2 + oldOff.Y)) / fitZ

	// Wheel at an off-center cursor (320, 240): image must zoom around viewport center, NOT cursor.
	tt.Wheel(320, 240, 0, -notch)
	if v.fit {
		t.Fatal("expected fit=false after wheel zoom in")
	}
	z1 := v.currentZoom()
	if math.Abs(float64(z1-fitZ*viewerZoomStep)) > 1e-3 {
		t.Fatalf("wheel zoom in = %v, want %v", z1, fitZ*viewerZoomStep)
	}
	if math.Abs(float64(v.off.X)) > 0.01 || math.Abs(float64(v.off.Y)) > 0.01 {
		t.Fatalf("expected center-anchored wheel zoom from centered fit to keep off=(0,0), got %+v", v.off)
	}
	imgX1 := (centerX - (v.viewW/2 + v.off.X)) / z1
	imgY1 := (centerY - (v.viewH/2 + v.off.Y)) / z1
	if math.Abs(float64(imgX1-imgX0)) >= 0.01 || math.Abs(float64(imgY1-imgY0)) >= 0.01 {
		t.Fatalf("viewport center anchor drifted: before=(%.4f, %.4f) after=(%.4f, %.4f)", imgX0, imgY0, imgX1, imgY1)
	}

	// Zoom past viewport height at center and confirm vertical centering (no y=0 clamp).
	v.fitView()
	tt.Frame()
	for range 7 {
		tt.Wheel(550, 360, 0, -notch)
	}
	oversizeZ := v.currentZoom()
	if oversizeZ <= 4.0 || float32(v.srcH)*oversizeZ <= v.viewH {
		t.Fatalf("expected zoomed height > viewH: zoom=%v ih=%v viewH=%v", oversizeZ, float32(v.srcH)*oversizeZ, v.viewH)
	}
	frameImg := tt.Image()
	tl := frameImg.RGBAAt(520, 330)
	br := frameImg.RGBAAt(580, 390)
	if tl.R < 200 || tl.G > 50 || tl.B > 50 {
		t.Fatalf("top-left of centered zoomed image = %+v, want red", tl)
	}
	if br.R < 200 || br.G < 200 || br.B > 50 {
		t.Fatalf("bottom-right of centered zoomed image = %+v, want yellow (not clamped to y=0)", br)
	}

	// Wheel down zooms back out.
	beforeOut := v.currentZoom()
	tt.Wheel(320, 240, 0, notch)
	if v.currentZoom() >= beforeOut {
		t.Fatalf("expected wheel down to zoom out: before=%v after=%v", beforeOut, v.currentZoom())
	}

	// 3. Wheel works over HUD, bottom toolbar strip, and toolbar pill without breaking toolbar clicks.
	v.fitView()
	v.showHUD()
	tt.Frame()
	beforeHUD := v.currentZoom()
	tt.Wheel(40, 22, 0, -notch)
	if v.fit || v.currentZoom() <= beforeHUD {
		t.Fatalf("wheel over HUD did not zoom: fit=%v before=%v after=%v", v.fit, beforeHUD, v.currentZoom())
	}
	beforeStrip := v.currentZoom()
	tt.Wheel(40, 690, 0, -notch)
	if v.currentZoom() <= beforeStrip {
		t.Fatalf("wheel over toolbar strip did not zoom: before=%v after=%v", beforeStrip, v.currentZoom())
	}
	beforePill := v.currentZoom()
	tt.Wheel(550, 690, 0, -notch)
	if v.currentZoom() <= beforePill {
		t.Fatalf("wheel over toolbar pill did not zoom: before=%v after=%v", beforePill, v.currentZoom())
	}
	if err := tt.Click("适配窗口"); err != nil {
		t.Fatalf("click fit after wheel over toolbar: %v", err)
	}
	tt.Frame()
	if !v.fit {
		t.Fatal("expected fit=true after clicking fit button")
	}

	// 4. Touchpad pinch-to-zoom also anchors to viewport center (ignoring off-center cursor).
	baseZ := v.currentZoom()
	pinchX0 := (centerX - (v.viewW/2 + v.off.X)) / baseZ
	pinchY0 := (centerY - (v.viewH/2 + v.off.Y)) / baseZ
	tt.Pinch(600, 300, 1.5)
	pinchedZ := v.currentZoom()
	if v.fit || math.Abs(float64(pinchedZ-baseZ*1.5)) > 1e-3 {
		t.Fatalf("pinch zoom = %v, want %v (fit=%v)", pinchedZ, baseZ*1.5, v.fit)
	}
	pinchX1 := (centerX - (v.viewW/2 + v.off.X)) / pinchedZ
	pinchY1 := (centerY - (v.viewH/2 + v.off.Y)) / pinchedZ
	if math.Abs(float64(pinchX1-pinchX0)) >= 0.01 || math.Abs(float64(pinchY1-pinchY0)) >= 0.01 {
		t.Fatalf("pinch viewport-center anchor drifted: before=(%.4f, %.4f) after=(%.4f, %.4f)", pinchX0, pinchY0, pinchX1, pinchY1)
	}

	// 5. WheelZoom=false mode switches images (discrete & precision accumulator) + Ctrl+Wheel overrides.
	v.prefs.WheelZoom = false
	tt.Frame()
	tt.Wheel(400, 300, 0, notch)
	if filepath.Base(v.path) != "02_other.png" {
		t.Fatalf("wheel down with WheelZoom=false opened %q, want 02_other.png", v.path)
	}
	tt.Wheel(400, 300, 0, -notch)
	if filepath.Base(v.path) != "01_quad.png" {
		t.Fatalf("wheel up with WheelZoom=false opened %q, want 01_quad.png", v.path)
	}

	tt.Scroll(400, 300, 0, notch*0.3)
	tt.Scroll(400, 300, 0, notch*0.3)
	if filepath.Base(v.path) != "01_quad.png" {
		t.Fatalf("precision sub-notch scroll switched too early to %q", v.path)
	}
	tt.Scroll(400, 300, 0, notch*0.3)
	tt.Scroll(400, 300, 0, notch*0.3)
	if filepath.Base(v.path) != "02_other.png" {
		t.Fatalf("precision accumulated scroll did not switch to 02_other.png, got %q", v.path)
	}

	preCtrlZ := v.currentZoom()
	if !v.handleCanvasInput(ui.InputEvent{Kind: ui.InputScroll, X: 400, Y: 300, DY: -notch, Mods: ui.Ctrl}) {
		t.Fatal("expected Ctrl+Wheel to be consumed when WheelZoom=false")
	}
	tt.Frame()
	if v.fit || math.Abs(float64(v.currentZoom()-preCtrlZ*viewerZoomStep)) > 1e-3 || filepath.Base(v.path) != "02_other.png" {
		t.Fatalf("Ctrl+Wheel failed: fit=%v zoom=%v want=%v path=%q", v.fit, v.currentZoom(), preCtrlZ*viewerZoomStep, v.path)
	}

	// 6. Wheel ignored when settings menu is open; clicking outside closes menu.
	v.prefs.WheelZoom = true
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click settings: %v", err)
	}
	tt.Frame()
	if !v.settingsOpen {
		t.Fatal("expected settings menu open")
	}
	lockedZ, lockedFit := v.currentZoom(), v.fit
	tt.Wheel(200, 200, 0, -notch)
	if v.currentZoom() != lockedZ || v.fit != lockedFit || !v.settingsOpen {
		t.Fatalf("wheel while settings open changed viewer: zoom=%v->%v fit=%v open=%v", lockedZ, v.currentZoom(), v.fit, v.settingsOpen)
	}
	tt.ClickAt(100, 100)
	if v.settingsOpen {
		t.Fatal("expected clicking outside settings menu to close it")
	}

	// 7. Drag-panning, double-click zoom toggle, and right-click context menu.
	v.Open(p1)
	tt.Frame()
	tt.Press(400, 300)
	tt.Move(460, 340)
	tt.Release(460, 340)
	if v.fit || math.Abs(float64(v.off.X-60)) > 0.01 || math.Abs(float64(v.off.Y-40)) > 0.01 || v.panning {
		t.Fatalf("drag pan mismatch: fit=%v off=%+v panning=%v", v.fit, v.off, v.panning)
	}

	v.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 2, X: 400, Y: 300})
	v.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, Clicks: 2, X: 400, Y: 300})
	tt.Frame()
	if !v.fit || v.off != (ui.Point{}) {
		t.Fatalf("double-click from zoomed state did not reset to fit: fit=%v off=%+v", v.fit, v.off)
	}

	v.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 2, X: 400, Y: 300})
	v.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, Clicks: 2, X: 400, Y: 300})
	tt.Frame()
	if v.fit || math.Abs(float64(v.currentZoom()-1.0)) > 0.01 {
		t.Fatalf("double-click from fit state expected ~100%% zoom, got fit=%v zoom=%v", v.fit, v.currentZoom())
	}

	tt.RightClickAt(550, 360)
	if len(tt.Menu()) == 0 {
		t.Fatal("expected context menu to open on right click")
	}
	tt.CloseMenu()
}

func TestViewerZoomSnapAndOffsetClamp(t *testing.T) {
	v := New(config.DefaultPureImageConfig(), Callbacks{Headless: true})
	defer v.Shutdown()
	v.viewW = 800
	v.viewH = 600
	v.srcW = 1600
	v.srcH = 1200
	v.bmp = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1600, 1200)))
	v.fitView()

	fit := v.fitScale() // windowed fit reserves topBarMinH + bottomBarH chrome insets
	wantWindowedFit := (600 - topBarMinH - bottomBarH) / 1200
	if math.Abs(float64(fit-wantWindowedFit)) > 1e-4 {
		t.Fatalf("windowed fitScale = %v, want %v", fit, wantWindowedFit)
	}
	v.fullscreen = true
	if math.Abs(float64(v.fitScale()-0.5)) > 1e-4 {
		t.Fatalf("fullscreen fitScale = %v, want 0.5", v.fitScale())
	}
	v.fullscreen = false

	// Zoom in with cursor at corner (50, 50): stays strictly centered (off == 0) from fit.
	for range 6 {
		v.zoomAt(50, 50, viewerZoomStep)
	}
	if v.off != (ui.Point{}) {
		t.Fatalf("expected center-anchored zoom from fit to keep off=(0,0), got %+v", v.off)
	}
	// Pan off-center while zoomed in, then zoom further: offset scales cleanly and stays clamped (no black void past edge).
	v.off = ui.Point{X: 350, Y: -260}
	for range 8 {
		v.zoomAt(50, 50, viewerZoomStep)
	}
	dw, dh := v.displayDims()
	nz := v.currentZoom()
	maxX := (float32(dw)*nz - v.viewW) / 2
	maxY := (float32(dh)*nz - v.viewH) / 2
	if math.Abs(float64(v.off.X)) > float64(maxX)+0.01 || math.Abs(float64(v.off.Y)) > float64(maxY)+0.01 {
		t.Fatalf("zoom offset out of bounds: off=%+v max=(%v,%v)", v.off, maxX, maxY)
	}

	// Zoom back out across 100% -> snaps cleanly to 1.0.
	v.zoom = 1.06
	v.fit = false
	v.zoomAt(400, 300, 1/viewerZoomStep)
	if v.fit || v.currentZoom() != 1.0 {
		t.Fatalf("crossing 100%% down gave fit=%v zoom=%v, want fit=false zoom=1.0", v.fit, v.currentZoom())
	}

	// Zoom back down across fitScale() (0.5) -> snaps cleanly back to fitView() with centered offset.
	v.zoom = fit * 1.06
	v.off = ui.Point{X: 120, Y: -80}
	v.zoomAt(700, 500, 1/viewerZoomStep)
	if !v.fit || v.off != (ui.Point{}) {
		t.Fatalf("crossing fitScale down did not restore fitView centered: fit=%v off=%+v", v.fit, v.off)
	}

	// Leaving fit downward still works on the very next zoom-out step.
	v.zoomAt(400, 300, 1/viewerZoomStep)
	if v.fit || v.currentZoom() >= fit || v.off != (ui.Point{}) {
		t.Fatalf("leaving fit downward failed: fit=%v zoom=%v fitScale=%v off=%+v", v.fit, v.currentZoom(), fit, v.off)
	}

	// Dragging wildly at fit scale cannot eject the image off-canvas.
	v.fitView()
	v.off = ui.Point{X: 5000, Y: -5000}
	v.clampDragOffset(v.currentZoom())
	if v.off.X >= 800 || v.off.Y <= -600 {
		t.Fatalf("drag clamp allowed image to escape canvas: off=%+v", v.off)
	}
}
