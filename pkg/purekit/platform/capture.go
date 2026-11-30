package platform

import (
	"fmt"
	"image"
	"runtime"
	"sync"
	"unsafe"

	"pureutils/pkg/purekit/core"
)

// CaptureRect copies a physical screen rectangle with GDI BitBlt.
func CaptureRect(region core.RectI, includeCursor bool) (*image.RGBA, error) {
	if err := EnsurePerMonitorV2(); err != nil {
		_ = err
	}
	bounds := region.Intersect(VirtualBounds())
	if bounds.Empty() {
		return nil, fmt.Errorf("capture region %v is outside the virtual screen", region)
	}
	return capture(bounds, includeCursor)
}

// CaptureMonitor copies one display.
func CaptureMonitor(m Monitor, includeCursor bool) (*image.RGBA, error) {
	return CaptureRect(m.Bounds, includeCursor)
}

// CaptureVirtual copies the whole virtual desktop.
func CaptureVirtual(includeCursor bool) (*image.RGBA, error) {
	return CaptureRect(VirtualBounds(), includeCursor)
}

func capture(bounds core.RectI, includeCursor bool) (*image.RGBA, error) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)

	var bmi BitmapInfo
	bmi.Header.BiSize = uint32(unsafe.Sizeof(bmi.Header))
	bmi.Header.BiWidth = int32(bounds.W)
	bmi.Header.BiHeight = -int32(bounds.H)
	bmi.Header.BiPlanes = 1
	bmi.Header.BiBitCount = 32
	bmi.Header.BiCompression = BI_RGB
	bmi.Header.BiSizeImage = uint32(bounds.W * bounds.H * 4)

	if img, err := captureWithDIBSection(HDC(screenDC), HDC(memDC), &bmi, bounds, includeCursor); err == nil {
		return img, nil
	}
	return captureWithDDB(HDC(screenDC), HDC(memDC), &bmi, bounds, includeCursor)
}

func blitScreenRect(memDC, screenDC HDC, bounds core.RectI) error {
	blit := func(rop uintptr) error {
		r, _, err := procBitBlt.Call(uintptr(memDC), 0, 0, uintptr(bounds.W), uintptr(bounds.H),
			uintptr(screenDC), uintptr(int32(bounds.X)), uintptr(int32(bounds.Y)), rop)
		if r != 0 {
			return nil
		}
		return err
	}
	if err := blit(SRCCOPY | CAPTUREBLT); err == nil {
		return nil
	}
	if err := blit(SRCCOPY); err != nil {
		return fmt.Errorf("BitBlt failed for %v: %v", bounds, err)
	}
	return nil
}

func captureWithDIBSection(screenDC, memDC HDC, bmi *BitmapInfo, bounds core.RectI, includeCursor bool) (*image.RGBA, error) {
	var bitsPtr uintptr
	dib, _, err := procCreateDIBSection.Call(
		uintptr(screenDC),
		ptr(unsafe.Pointer(bmi)),
		DIB_RGB_COLORS,
		ptr(unsafe.Pointer(&bitsPtr)),
		0,
		0,
	)
	if dib == 0 || bitsPtr == 0 {
		return nil, fmt.Errorf("CreateDIBSection failed: %v", err)
	}
	defer procDeleteObject.Call(dib)

	old, _, _ := procSelectObject.Call(uintptr(memDC), dib)
	if old == 0 {
		return nil, fmt.Errorf("SelectObject failed")
	}
	restored := false
	defer func() {
		if !restored {
			procSelectObject.Call(uintptr(memDC), old)
		}
	}()

	if err := blitScreenRect(memDC, screenDC, bounds); err != nil {
		return nil, err
	}
	if includeCursor {
		drawCursor(memDC, bounds)
	}
	_, _, _ = procGdiFlush.Call()
	procSelectObject.Call(uintptr(memDC), old)
	restored = true

	byteLen := bounds.W * bounds.H * 4
	src := unsafe.Slice((*byte)(unsafe.Pointer(bitsPtr)), byteLen)
	img := image.NewRGBA(image.Rect(0, 0, bounds.W, bounds.H))
	bgraToRGBABytes(src, img.Pix)
	runtime.KeepAlive(dib)
	return img, nil
}

func captureWithDDB(screenDC, memDC HDC, bmi *BitmapInfo, bounds core.RectI, includeCursor bool) (*image.RGBA, error) {
	bitmap, _, err := procCreateCompatibleBitmap.Call(uintptr(screenDC), uintptr(bounds.W), uintptr(bounds.H))
	if bitmap == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed: %v", err)
	}
	defer procDeleteObject.Call(bitmap)

	old, _, _ := procSelectObject.Call(uintptr(memDC), bitmap)
	if old == 0 {
		return nil, fmt.Errorf("SelectObject failed")
	}
	restored := false
	defer func() {
		if !restored {
			procSelectObject.Call(uintptr(memDC), old)
		}
	}()

	if err := blitScreenRect(memDC, screenDC, bounds); err != nil {
		return nil, err
	}
	if includeCursor {
		drawCursor(memDC, bounds)
	}

	// Win32 GetDIBits requires the HBITMAP not to be selected into a DC.
	procSelectObject.Call(uintptr(memDC), old)
	restored = true

	bits := make([]byte, bounds.W*bounds.H*4)
	r, _, err := procGetDIBits.Call(uintptr(screenDC), bitmap, 0, uintptr(bounds.H),
		ptr(unsafe.Pointer(&bits[0])), ptr(unsafe.Pointer(bmi)), DIB_RGB_COLORS)
	runtime.KeepAlive(bits)
	if r == 0 {
		return nil, fmt.Errorf("GetDIBits failed: %v", err)
	}

	img := image.NewRGBA(image.Rect(0, 0, bounds.W, bounds.H))
	bgraToRGBABytes(bits, img.Pix)
	return img, nil
}

func bgraToRGBABytes(src, dst []byte) {
	n := len(src)
	if len(dst) < n {
		n = len(dst)
	}
	n -= n % 4
	if n <= 0 {
		return
	}
	const parallelThreshold = 1 << 20 // 256K pixels = 1 MB
	workers := min(runtime.GOMAXPROCS(0), 4)
	if n < parallelThreshold || workers <= 1 {
		bgraToRGBAChunk(src[:n], dst[:n])
		return
	}
	totalPixels := n / 4
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		startPx := (w * totalPixels) / workers
		endPx := ((w + 1) * totalPixels) / workers
		s, e := startPx*4, endPx*4
		if s >= e {
			continue
		}
		wg.Add(1)
		go func(sSlice, dSlice []byte) {
			defer wg.Done()
			bgraToRGBAChunk(sSlice, dSlice)
		}(src[s:e], dst[s:e])
	}
	wg.Wait()
}

func bgraToRGBAChunk(src, dst []byte) {
	n := len(src)
	_ = src[:n]
	_ = dst[:n]
	for i := 0; i < n; i += 4 {
		dst[i+0] = src[i+2]
		dst[i+1] = src[i+1]
		dst[i+2] = src[i+0]
		dst[i+3] = 255
	}
}

func drawCursor(dc HDC, bounds core.RectI) {
	var ci CursorInfo
	ci.CbSize = uint32(unsafe.Sizeof(ci))
	r, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if r == 0 || ci.HCursor == 0 || ci.Flags == 0 {
		return
	}
	cx, cy := int(ci.PtScreenPos.X)-bounds.X, int(ci.PtScreenPos.Y)-bounds.Y
	if cx < 0 || cy < 0 || cx >= bounds.W || cy >= bounds.H {
		return
	}
	cw, _, _ := procGetSystemMetrics.Call(SM_CXCURSOR)
	ch, _, _ := procGetSystemMetrics.Call(SM_CYCURSOR)
	procDrawIconEx.Call(uintptr(dc), uintptr(cx), uintptr(cy), uintptr(ci.HCursor),
		cw, ch, 0, 0, DI_NORMAL)
}

// Crop copies a rectangle out of an image.
func Crop(src *image.RGBA, r image.Rectangle) *image.RGBA {
	r = r.Intersect(src.Bounds())
	if r.Empty() {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		copy(dst.Pix[y*dst.Stride:(y+1)*dst.Stride], src.Pix[(r.Min.Y+y)*src.Stride+r.Min.X*4:(r.Min.Y+y)*src.Stride+r.Max.X*4])
	}
	return dst
}
