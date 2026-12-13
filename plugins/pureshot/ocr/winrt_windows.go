//go:build windows

package ocr

import (
	"context"
	"fmt"
	"image"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	roInitMultithreaded = 1
	rpcEChangedMode     = 0x80010106
	coEServerStopping   = 0x80080008

	bitmapPixelFormatBgra8       = 87
	bitmapAlphaModePremultiplied = 0

	asyncStatusStarted   = 0
	asyncStatusCompleted = 1
	asyncStatusCanceled  = 2
	asyncStatusError     = 3

	defaultWinRTMaxDim = 2600
)

var (
	modCombase = windows.NewLazySystemDLL("combase.dll")

	procRoInitialize           = modCombase.NewProc("RoInitialize")
	procRoUninitialize         = modCombase.NewProc("RoUninitialize")
	procRoGetActivationFactory = modCombase.NewProc("RoGetActivationFactory")
	procWindowsCreateString    = modCombase.NewProc("WindowsCreateString")
	procWindowsDeleteString    = modCombase.NewProc("WindowsDeleteString")
	procWindowsGetStringRawBuf = modCombase.NewProc("WindowsGetStringRawBuffer")
)

var (
	// Interface IDs verified against Windows SDK WinMetadata.
	iidOcrEngineStatics = windows.GUID{
		Data1: 0x5BFFA85A, Data2: 0x3384, Data3: 0x3540,
		Data4: [8]byte{0x99, 0x40, 0x69, 0x91, 0x20, 0xD4, 0x28, 0xA8},
	}
	iidSoftwareBitmapStatics = windows.GUID{
		Data1: 0xDF0385DB, Data2: 0x672F, Data3: 0x4A9D,
		Data4: [8]byte{0x80, 0x6E, 0xC2, 0x44, 0x2F, 0x34, 0x3E, 0x86},
	}
	iidBufferFactory = windows.GUID{
		Data1: 0x71AF914D, Data2: 0xC10F, Data3: 0x484B,
		Data4: [8]byte{0xBC, 0x50, 0x14, 0xBC, 0x62, 0x3B, 0x3A, 0x27},
	}
	iidBufferByteAccess = windows.GUID{
		Data1: 0x905A0FEF, Data2: 0xBC53, Data3: 0x11DF,
		Data4: [8]byte{0x8C, 0x49, 0x00, 0x1E, 0x4F, 0xC6, 0x86, 0xDA},
	}
	iidLanguageFactory = windows.GUID{
		Data1: 0x9B0252AC, Data2: 0x0C27, Data3: 0x44F8,
		Data4: [8]byte{0xB7, 0x92, 0x97, 0x93, 0xFB, 0x66, 0xC6, 0x3E},
	}
	iidAsyncInfo = windows.GUID{
		Data1: 0x00000036, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidClosable = windows.GUID{
		Data1: 0x30D5A829, Data2: 0x7FA4, Data3: 0x4026,
		Data4: [8]byte{0x83, 0xBB, 0xD7, 0x5B, 0xAE, 0x4E, 0xA9, 0x9E},
	}
)

type winrtRect struct {
	X, Y, Width, Height float32
}

// WinRTBackend runs Windows 10/11 native Windows.Media.Ocr via pure-Go WinRT COM calls.
type WinRTBackend struct{}

func (WinRTBackend) ID() string { return EngineWindows }

func (WinRTBackend) Label() string { return "Windows OCR" }

func (WinRTBackend) Available() bool {
	return combaseAvailable()
}

func combaseAvailable() bool {
	if err := modCombase.Load(); err != nil {
		return false
	}
	return procRoInitialize.Find() == nil &&
		procRoGetActivationFactory.Find() == nil &&
		procWindowsCreateString.Find() == nil &&
		procWindowsDeleteString.Find() == nil &&
		procWindowsGetStringRawBuf.Find() == nil
}

// ListWindowsLanguages enumerates OCR languages installed on this Windows host.
func ListWindowsLanguages() ([]LanguageInfo, error) {
	if !combaseAvailable() {
		return nil, fmt.Errorf("winrt ocr: combase.dll WinRT exports unavailable")
	}
	var out []LanguageInfo
	err := runInWinRTMTA(func() error {
		statics, err := activateFactory("Windows.Media.Ocr.OcrEngine", &iidOcrEngineStatics)
		if err != nil {
			return err
		}
		defer comRelease(statics)

		var vec uintptr
		hr := comCall(statics, 7, uintptr(unsafe.Pointer(&vec))) // IOcrEngineStatics::get_AvailableRecognizerLanguages
		if hrFailed(hr) {
			return fmt.Errorf("get_AvailableRecognizerLanguages failed: 0x%08X", hr)
		}
		if vec == 0 {
			return nil
		}
		defer comRelease(vec)

		var count uint32
		hr = comCall(vec, 7, uintptr(unsafe.Pointer(&count))) // IVectorView::get_Size
		if hrFailed(hr) {
			return fmt.Errorf("AvailableRecognizerLanguages.Size failed: 0x%08X", hr)
		}
		out = make([]LanguageInfo, 0, count)
		for i := uint32(0); i < count; i++ {
			var lang uintptr
			hr = comCall(vec, 6, uintptr(i), uintptr(unsafe.Pointer(&lang))) // IVectorView::GetAt
			if hrFailed(hr) || lang == 0 {
				continue
			}
			tag, disp := readLanguageInfo(lang)
			comRelease(lang)
			if tag != "" {
				out = append(out, LanguageInfo{Tag: tag, DisplayName: disp})
			}
		}
		return nil
	})
	return out, err
}

// Recognize performs offline WinRT OCR on img using pure-Go WinRT bindings.
func (WinRTBackend) Recognize(ctx context.Context, img *image.RGBA, opts Options) (*Result, error) {
	if img == nil || img.Bounds().Empty() {
		return nil, ErrEmptyImage
	}
	if !combaseAvailable() {
		return nil, fmt.Errorf("winrt ocr: combase.dll WinRT exports unavailable")
	}
	origW, origH := img.Bounds().Dx(), img.Bounds().Dy()
	start := time.Now()

	var result *Result
	err := runInWinRTMTA(func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		statics, err := activateFactory("Windows.Media.Ocr.OcrEngine", &iidOcrEngineStatics)
		if err != nil {
			return err
		}
		defer comRelease(statics)

		var maxDimU32 uint32
		if hr := comCall(statics, 6, uintptr(unsafe.Pointer(&maxDimU32))); hrFailed(hr) || maxDimU32 == 0 {
			maxDimU32 = defaultWinRTMaxDim
		}

		engine, langTag, err := createWinRTEngine(statics, opts.WindowsLanguage)
		if err != nil {
			return err
		}
		defer comRelease(engine)

		if langTag == "" {
			var recLang uintptr
			if hr := comCall(engine, 7, uintptr(unsafe.Pointer(&recLang))); !hrFailed(hr) && recLang != 0 {
				langTag, _ = readLanguageInfo(recLang)
				comRelease(recLang)
			}
		}

		prepared, scale, pad := PrepareForWinRT(img, int(maxDimU32))
		if prepared == nil {
			return ErrEmptyImage
		}

		bmp, err := softwareBitmapFromRGBA(prepared)
		if err != nil {
			return err
		}
		defer closeAndRelease(bmp)

		if ctx.Err() != nil {
			return ctx.Err()
		}

		var asyncOp uintptr
		hr := comCall(engine, 6, bmp, uintptr(unsafe.Pointer(&asyncOp))) // IOcrEngine::RecognizeAsync
		if hrFailed(hr) || asyncOp == 0 {
			return fmt.Errorf("OcrEngine.RecognizeAsync failed: 0x%08X", hr)
		}
		defer closeAndRelease(asyncOp)

		ocrResult, err := awaitAsyncOperation(ctx, asyncOp)
		if err != nil {
			return err
		}
		if ocrResult == 0 {
			return fmt.Errorf("OcrEngine.GetResults returned nil")
		}
		defer comRelease(ocrResult)

		lines, err := extractWinRTOcrLines(ocrResult, scale, pad, origW, origH)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			var hText uintptr
			if hr2 := comCall(ocrResult, 8, uintptr(unsafe.Pointer(&hText))); !hrFailed(hr2) && hText != 0 {
				raw := strings.TrimSpace(hstringToGo(hText))
				windowsDeleteString(hText)
				if raw != "" {
					lines = append(lines, Line{Text: raw, Confidence: 1})
				}
			}
		}
		text := FormatLines(lines, opts.MergeLines)
		result = &Result{
			EngineID:    EngineWindows,
			EngineLabel: "Windows OCR",
			Language:    langTag,
			Lines:       lines,
			Text:        text,
			ElapsedMs:   time.Since(start).Milliseconds(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type winrtWorkReq struct {
	fn    func() error
	reply chan error
}

var (
	winrtMTAOnce    sync.Once
	winrtMTACh      chan winrtWorkReq
	winrtMTAInitErr error
)

func ensureWinRTMTA() error {
	winrtMTAOnce.Do(func() {
		ch := make(chan winrtWorkReq, 16)
		ready := make(chan error, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()

			r1, _, _ := procRoInitialize.Call(roInitMultithreaded)
			hr := uint32(r1)
			// Keep the MTA apartment initialized for the process lifetime so rapid
			// consecutive WinRT activations do not drop the COM refcount to zero and
			// trigger CO_E_SERVER_STOPPING (0x80080008).
			if hr != 0 && hr != 1 && hr != rpcEChangedMode {
				ready <- fmt.Errorf("RoInitialize failed: 0x%08X", hr)
				return
			}
			ready <- nil
			for req := range ch {
				req.reply <- req.fn()
			}
		}()
		winrtMTAInitErr = <-ready
		if winrtMTAInitErr == nil {
			winrtMTACh = ch
		}
	})
	return winrtMTAInitErr
}

func runInWinRTMTA(fn func() error) error {
	if err := ensureWinRTMTA(); err != nil {
		return err
	}
	reply := make(chan error, 1)
	winrtMTACh <- winrtWorkReq{fn: fn, reply: reply}
	return <-reply
}

func retryableWinRTActivationHR(hr uint32) bool {
	return hr == coEServerStopping
}

func activateFactory(className string, iid *windows.GUID) (uintptr, error) {
	hstr, err := windowsCreateString(className)
	if err != nil {
		return 0, err
	}
	defer windowsDeleteString(hstr)

	const maxAttempts = 5
	var lastHR uint32
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 40 * time.Millisecond)
		}
		var factory uintptr
		r1, _, _ := procRoGetActivationFactory.Call(
			hstr,
			uintptr(unsafe.Pointer(iid)),
			uintptr(unsafe.Pointer(&factory)),
		)
		hr := uint32(r1)
		if !hrFailed(hr) && factory != 0 {
			return factory, nil
		}
		lastHR = hr
		if !retryableWinRTActivationHR(hr) {
			break
		}
	}
	return 0, fmt.Errorf("RoGetActivationFactory(%s) failed: 0x%08X", className, lastHR)
}

func createWinRTEngine(statics uintptr, preferredLang string) (engine uintptr, langTag string, err error) {
	pref := strings.TrimSpace(preferredLang)
	if pref != "" {
		langObj, cerr := createLanguageObject(pref)
		if cerr == nil && langObj != 0 {
			defer comRelease(langObj)
			var supported byte
			hr := comCall(statics, 8, langObj, uintptr(unsafe.Pointer(&supported))) // IsLanguageSupported
			if !hrFailed(hr) && supported != 0 {
				var eng uintptr
				hr = comCall(statics, 9, langObj, uintptr(unsafe.Pointer(&eng))) // TryCreateFromLanguage
				if !hrFailed(hr) && eng != 0 {
					return eng, pref, nil
				}
			}
		}
	}

	var eng uintptr
	hr := comCall(statics, 10, uintptr(unsafe.Pointer(&eng))) // TryCreateFromUserProfileLanguages
	if !hrFailed(hr) && eng != 0 {
		return eng, "", nil
	}

	// Fallback to the first installed recognizer language if user profile languages lack an OCR pack.
	var vec uintptr
	if hr := comCall(statics, 7, uintptr(unsafe.Pointer(&vec))); !hrFailed(hr) && vec != 0 {
		defer comRelease(vec)
		var count uint32
		if hr := comCall(vec, 7, uintptr(unsafe.Pointer(&count))); !hrFailed(hr) && count > 0 {
			for i := uint32(0); i < count; i++ {
				var langObj uintptr
				if hr := comCall(vec, 6, uintptr(i), uintptr(unsafe.Pointer(&langObj))); hrFailed(hr) || langObj == 0 {
					continue
				}
				tag, _ := readLanguageInfo(langObj)
				var fallbackEng uintptr
				hr := comCall(statics, 9, langObj, uintptr(unsafe.Pointer(&fallbackEng)))
				comRelease(langObj)
				if !hrFailed(hr) && fallbackEng != 0 {
					return fallbackEng, tag, nil
				}
			}
		}
	}
	return 0, "", ErrNoWindowsLanguages
}

func createLanguageObject(tag string) (uintptr, error) {
	factory, err := activateFactory("Windows.Globalization.Language", &iidLanguageFactory)
	if err != nil {
		return 0, err
	}
	defer comRelease(factory)

	hstr, err := windowsCreateString(tag)
	if err != nil {
		return 0, err
	}
	defer windowsDeleteString(hstr)

	var langObj uintptr
	hr := comCall(factory, 6, hstr, uintptr(unsafe.Pointer(&langObj))) // ILanguageFactory::CreateLanguage
	if hrFailed(hr) || langObj == 0 {
		return 0, fmt.Errorf("Language.CreateLanguage(%q) failed: 0x%08X", tag, hr)
	}
	return langObj, nil
}

func readLanguageInfo(langObj uintptr) (tag, displayName string) {
	var hTag, hDisp uintptr
	if hr := comCall(langObj, 6, uintptr(unsafe.Pointer(&hTag))); !hrFailed(hr) && hTag != 0 {
		tag = hstringToGo(hTag)
		windowsDeleteString(hTag)
	}
	if hr := comCall(langObj, 7, uintptr(unsafe.Pointer(&hDisp))); !hrFailed(hr) && hDisp != 0 {
		displayName = hstringToGo(hDisp)
		windowsDeleteString(hDisp)
	}
	return tag, displayName
}

func softwareBitmapFromRGBA(img *image.RGBA) (uintptr, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	byteCount := uint64(w) * uint64(h) * 4
	if byteCount == 0 || byteCount > 0x7fffffff {
		return 0, fmt.Errorf("winrt ocr: invalid image byte size %d", byteCount)
	}

	bufFactory, err := activateFactory("Windows.Storage.Streams.Buffer", &iidBufferFactory)
	if err != nil {
		return 0, err
	}
	defer comRelease(bufFactory)

	var ibuf uintptr
	hr := comCall(bufFactory, 6, uintptr(uint32(byteCount)), uintptr(unsafe.Pointer(&ibuf))) // IBufferFactory::Create
	if hrFailed(hr) || ibuf == 0 {
		return 0, fmt.Errorf("Buffer.Create(%d) failed: 0x%08X", byteCount, hr)
	}
	defer comRelease(ibuf)

	var byteAccess uintptr
	if err := comQueryInterface(ibuf, &iidBufferByteAccess, &byteAccess); err != nil {
		return 0, err
	}
	defer comRelease(byteAccess)

	var rawPtr uintptr
	hr = comCall(byteAccess, 3, uintptr(unsafe.Pointer(&rawPtr))) // IBufferByteAccess::Buffer (IUnknown slot 3)
	if hrFailed(hr) || rawPtr == 0 {
		return 0, fmt.Errorf("IBufferByteAccess.Buffer failed: 0x%08X", hr)
	}

	dst := unsafe.Slice((*byte)(unsafe.Pointer(rawPtr)), int(byteCount))
	srcPix := img.Pix
	for y := 0; y < h; y++ {
		srcRow := srcPix[y*img.Stride : y*img.Stride+w*4]
		dstRow := dst[y*w*4 : (y+1)*w*4]
		for x := 0; x < w*4; x += 4 {
			r := srcRow[x]
			g := srcRow[x+1]
			bl := srcRow[x+2]
			a := srcRow[x+3]
			if a != 255 {
				// BitmapAlphaMode.Premultiplied requires premultiplied color channels.
				r = uint8((uint16(r) * uint16(a) + 127) / 255)
				g = uint8((uint16(g) * uint16(a) + 127) / 255)
				bl = uint8((uint16(bl) * uint16(a) + 127) / 255)
			}
			dstRow[x] = bl
			dstRow[x+1] = g
			dstRow[x+2] = r
			dstRow[x+3] = a
		}
	}

	hr = comCall(ibuf, 8, uintptr(uint32(byteCount))) // IBuffer::put_Length
	if hrFailed(hr) {
		return 0, fmt.Errorf("IBuffer.put_Length failed: 0x%08X", hr)
	}

	bmpStatics, err := activateFactory("Windows.Graphics.Imaging.SoftwareBitmap", &iidSoftwareBitmapStatics)
	if err != nil {
		return 0, err
	}
	defer comRelease(bmpStatics)

	var bmp uintptr
	hr = comCall(
		bmpStatics,
		10, // ISoftwareBitmapStatics::CreateCopyWithAlphaFromBuffer
		ibuf,
		uintptr(bitmapPixelFormatBgra8),
		uintptr(uint32(w)),
		uintptr(uint32(h)),
		uintptr(bitmapAlphaModePremultiplied),
		uintptr(unsafe.Pointer(&bmp)),
	)
	if hrFailed(hr) || bmp == 0 {
		return 0, fmt.Errorf("SoftwareBitmap.CreateCopyWithAlphaFromBuffer failed: 0x%08X", hr)
	}
	return bmp, nil
}

func awaitAsyncOperation(ctx context.Context, asyncOp uintptr) (uintptr, error) {
	var asyncInfo uintptr
	if err := comQueryInterface(asyncOp, &iidAsyncInfo, &asyncInfo); err != nil {
		return 0, err
	}
	defer comRelease(asyncInfo)

	for {
		var status int32
		hr := comCall(asyncInfo, 7, uintptr(unsafe.Pointer(&status))) // IAsyncInfo::get_Status
		if hrFailed(hr) {
			return 0, fmt.Errorf("IAsyncInfo.get_Status failed: 0x%08X", hr)
		}
		switch status {
		case asyncStatusCompleted:
			var res uintptr
			hr = comCall(asyncOp, 8, uintptr(unsafe.Pointer(&res))) // IAsyncOperation::GetResults
			if hrFailed(hr) {
				return 0, fmt.Errorf("IAsyncOperation.GetResults failed: 0x%08X", hr)
			}
			return res, nil
		case asyncStatusCanceled:
			return 0, context.Canceled
		case asyncStatusError:
			var errCode int32
			_ = comCall(asyncInfo, 8, uintptr(unsafe.Pointer(&errCode))) // IAsyncInfo::get_ErrorCode
			return 0, fmt.Errorf("winrt ocr operation failed: 0x%08X", uint32(errCode))
		}
		if err := ctx.Err(); err != nil {
			_ = comCall(asyncInfo, 9) // IAsyncInfo::Cancel
			return 0, err
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func extractWinRTOcrLines(ocrResult uintptr, scale float32, pad, origW, origH int) ([]Line, error) {
	var linesVec uintptr
	hr := comCall(ocrResult, 6, uintptr(unsafe.Pointer(&linesVec))) // IOcrResult::get_Lines
	if hrFailed(hr) || linesVec == 0 {
		return nil, fmt.Errorf("OcrResult.Lines failed: 0x%08X", hr)
	}
	defer comRelease(linesVec)

	var lineCount uint32
	hr = comCall(linesVec, 7, uintptr(unsafe.Pointer(&lineCount))) // IVectorView::get_Size
	if hrFailed(hr) {
		return nil, fmt.Errorf("OcrResult.Lines.Size failed: 0x%08X", hr)
	}

	out := make([]Line, 0, lineCount)
	for i := uint32(0); i < lineCount; i++ {
		var lineObj uintptr
		if hr := comCall(linesVec, 6, uintptr(i), uintptr(unsafe.Pointer(&lineObj))); hrFailed(hr) || lineObj == 0 {
			continue
		}
		ln, ok := readWinRTOcrLine(lineObj, scale, pad, origW, origH)
		comRelease(lineObj)
		if ok {
			out = append(out, ln)
		}
	}
	return out, nil
}

func readWinRTOcrLine(lineObj uintptr, scale float32, pad, origW, origH int) (Line, bool) {
	var wordsVec uintptr
	if hr := comCall(lineObj, 6, uintptr(unsafe.Pointer(&wordsVec))); hrFailed(hr) || wordsVec == 0 {
		var hText uintptr
		if hr2 := comCall(lineObj, 7, uintptr(unsafe.Pointer(&hText))); !hrFailed(hr2) && hText != 0 {
			txt := strings.TrimSpace(hstringToGo(hText))
			windowsDeleteString(hText)
			if txt != "" {
				return Line{Text: txt, Confidence: 1}, true
			}
		}
		return Line{}, false
	}
	defer comRelease(wordsVec)

	var wordCount uint32
	if hr := comCall(wordsVec, 7, uintptr(unsafe.Pointer(&wordCount))); hrFailed(hr) || wordCount == 0 {
		return Line{}, false
	}

	words := make([]Word, 0, wordCount)
	var hasBox bool
	var minX, minY, maxX, maxY float32
	for i := uint32(0); i < wordCount; i++ {
		var wordObj uintptr
		if hr := comCall(wordsVec, 6, uintptr(i), uintptr(unsafe.Pointer(&wordObj))); hrFailed(hr) || wordObj == 0 {
			continue
		}
		var rc winrtRect
		hrRect := comCall(wordObj, 6, uintptr(unsafe.Pointer(&rc))) // IOcrWord::get_BoundingRect
		var hWord uintptr
		hrText := comCall(wordObj, 7, uintptr(unsafe.Pointer(&hWord))) // IOcrWord::get_Text
		comRelease(wordObj)

		var wordStr string
		if !hrFailed(hrText) && hWord != 0 {
			wordStr = strings.TrimSpace(hstringToGo(hWord))
			windowsDeleteString(hWord)
		}
		if wordStr == "" {
			continue
		}

		var ub Box
		if !hrFailed(hrRect) {
			ub = UnmapBox(Box{X: rc.X, Y: rc.Y, W: rc.Width, H: rc.Height}, scale, pad, origW, origH)
			if !hasBox {
				minX, minY = ub.X, ub.Y
				maxX, maxY = ub.X+ub.W, ub.Y+ub.H
				hasBox = true
			} else {
				if ub.X < minX {
					minX = ub.X
				}
				if ub.Y < minY {
					minY = ub.Y
				}
				if ub.X+ub.W > maxX {
					maxX = ub.X + ub.W
				}
				if ub.Y+ub.H > maxY {
					maxY = ub.Y + ub.H
				}
			}
		}
		words = append(words, Word{Text: wordStr, Box: ub, Confidence: 1})
	}
	text := JoinWordsWithBoxes(words)
	if text == "" {
		return Line{}, false
	}
	var lineBox Box
	if hasBox {
		lineBox = Box{X: minX, Y: minY, W: maxf(0, maxX-minX), H: maxf(0, maxY-minY)}
	}
	return Line{
		Text:       text,
		Box:        lineBox,
		Words:      words,
		Confidence: 1,
	}, true
}

func windowsCreateString(s string) (uintptr, error) {
	u16, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var ptr *uint16
	var n uint32
	if len(u16) > 1 {
		ptr = &u16[0]
		n = uint32(len(u16) - 1)
	}
	var hstr uintptr
	r1, _, _ := procWindowsCreateString.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(n),
		uintptr(unsafe.Pointer(&hstr)),
	)
	runtime.KeepAlive(u16)
	if hrFailed(uint32(r1)) {
		return 0, fmt.Errorf("WindowsCreateString failed: 0x%08X", uint32(r1))
	}
	return hstr, nil
}

func windowsDeleteString(hstr uintptr) {
	if hstr != 0 {
		_, _, _ = procWindowsDeleteString.Call(hstr)
	}
}

func hstringToGo(hstr uintptr) string {
	if hstr == 0 {
		return ""
	}
	var length uint32
	ptr, _, _ := procWindowsGetStringRawBuf.Call(hstr, uintptr(unsafe.Pointer(&length)))
	if ptr == 0 || length == 0 {
		return ""
	}
	slice := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), int(length))
	return windows.UTF16ToString(slice)
}

func comCall(obj uintptr, slot int, args ...uintptr) uint32 {
	if obj == 0 {
		return 0x80004003 // E_POINTER
	}
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 0, 1+len(args))
	callArgs = append(callArgs, obj)
	callArgs = append(callArgs, args...)
	r1, _, _ := syscall.SyscallN(fn, callArgs...)
	return uint32(r1)
}

func comQueryInterface(obj uintptr, iid *windows.GUID, out *uintptr) error {
	hr := comCall(obj, 0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(out)))
	if hrFailed(hr) || *out == 0 {
		return fmt.Errorf("QueryInterface failed: 0x%08X", hr)
	}
	return nil
}

func comRelease(obj uintptr) {
	if obj != 0 {
		_ = comCall(obj, 2)
	}
}

func closeAndRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	var closable uintptr
	if err := comQueryInterface(obj, &iidClosable, &closable); err == nil && closable != 0 {
		_ = comCall(closable, 6) // IClosable::Close
		comRelease(closable)
	}
	comRelease(obj)
}

func hrFailed(hr uint32) bool {
	return int32(hr) < 0
}
