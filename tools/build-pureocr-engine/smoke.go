//go:build ignore

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/sys/windows"
)

const expectedAPIVersion = 0x00010000

func cstr(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	var n int
	for n < 8<<20 {
		if *(*byte)(unsafe.Add(unsafe.Pointer(ptr), n)) == 0 {
			break
		}
		n++
	}
	return string(unsafe.Slice((*byte)(unsafe.Pointer(ptr)), n))
}

func makeTestImage() (*image.RGBA, error) {
	winDir := os.Getenv("WINDIR")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	var sf *sfnt.Font
	for _, p := range []string{
		filepath.Join(winDir, "Fonts", "msyh.ttc"),
		filepath.Join(winDir, "Fonts", "segoeui.ttf"),
		filepath.Join(winDir, "Fonts", "arial.ttf"),
	} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if coll, err := sfnt.ParseCollection(data); err == nil && coll.NumFonts() > 0 {
			if fo, err := coll.Font(0); err == nil {
				sf = fo
				break
			}
		}
		if fo, err := sfnt.Parse(data); err == nil {
			sf = fo
			break
		}
	}
	if sf == nil {
		return nil, fmt.Errorf("no Windows font available")
	}
	face, err := opentype.NewFace(sf, &opentype.FaceOptions{Size: 32, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer face.Close()

	img := image.NewRGBA(image.Rect(0, 0, 560, 140))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 255, 255, 255, 255
	}
	d := font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(color.RGBA{R: 16, G: 20, B: 28, A: 255}),
		Face: face,
		Dot:  fixed.Point26_6{X: fixed.I(32), Y: fixed.I(82)},
	}
	d.DrawString("PureUtils OCR 2026")
	return img, nil
}

func main() {
	dir := flag.String("dir", "dist", "Directory containing pureocr_engine.dll and PP-OCRv5 model files")
	flag.Parse()

	dllPath := filepath.Join(*dir, "pureocr_engine.dll")
	h, err := windows.LoadLibrary(dllPath)
	if err != nil {
		panic(fmt.Errorf("LoadLibrary(%s): %w", dllPath, err))
	}
	defer func() { _ = windows.FreeLibrary(h) }()

	mustProc := func(name string) uintptr {
		addr, err := windows.GetProcAddress(h, name)
		if err != nil || addr == 0 {
			panic(fmt.Errorf("GetProcAddress(%s): %w", name, err))
		}
		return addr
	}

	pAPIVer := mustProc("pocr_api_version")
	pCaps := mustProc("pocr_capabilities")
	pLastErr := mustProc("pocr_last_error")
	pCreate := mustProc("pocr_engine_create_from_memory")
	pDestroy := mustProc("pocr_engine_destroy")
	pRecognize := mustProc("pocr_recognize_rgba")
	pFreeStr := mustProc("pocr_free_string")

	ver, _, _ := syscall.SyscallN(pAPIVer)
	if uint32(ver) != expectedAPIVersion {
		panic(fmt.Errorf("API version 0x%08X != 0x%08X", uint32(ver), expectedAPIVersion))
	}
	caps, _, _ := syscall.SyscallN(pCaps)
	fmt.Printf("Loaded %s: API=0x%08X caps=0x%02X\n", dllPath, uint32(ver), uint32(caps))

	det, err := os.ReadFile(filepath.Join(*dir, "PP-OCRv5_mobile_det_fp16.mnn"))
	if err != nil {
		panic(err)
	}
	rec, err := os.ReadFile(filepath.Join(*dir, "PP-OCRv5_mobile_rec_fp16.mnn"))
	if err != nil {
		panic(err)
	}
	keys, err := os.ReadFile(filepath.Join(*dir, "ppocr_keys_v5.txt"))
	if err != nil {
		panic(err)
	}

	var eng uintptr
	rc, _, _ := syscall.SyscallN(
		pCreate,
		uintptr(unsafe.Pointer(&det[0])), uintptr(len(det)),
		uintptr(unsafe.Pointer(&rec[0])), uintptr(len(rec)),
		uintptr(unsafe.Pointer(&keys[0])), uintptr(len(keys)),
		uintptr(2),
		uintptr(unsafe.Pointer(&eng)),
	)
	if int32(rc) != 0 || eng == 0 {
		ptr, _, _ := syscall.SyscallN(pLastErr)
		panic(fmt.Errorf("pocr_engine_create_from_memory rc=%d err=%s", int32(rc), cstr(ptr)))
	}
	defer syscall.SyscallN(pDestroy, eng)

	img, err := makeTestImage()
	if err != nil {
		panic(err)
	}
	var outPtr uintptr
	rc, _, _ = syscall.SyscallN(
		pRecognize,
		eng,
		uintptr(unsafe.Pointer(&img.Pix[0])),
		uintptr(int32(img.Bounds().Dx())),
		uintptr(int32(img.Bounds().Dy())),
		uintptr(int32(img.Stride)),
		uintptr(unsafe.Pointer(&outPtr)),
	)
	if int32(rc) != 0 || outPtr == 0 {
		ptr, _, _ := syscall.SyscallN(pLastErr)
		panic(fmt.Errorf("pocr_recognize_rgba rc=%d err=%s", int32(rc), cstr(ptr)))
	}
	jsonOut := cstr(outPtr)
	syscall.SyscallN(pFreeStr, outPtr)
	fmt.Printf("Smoke recognize output: %s\n", jsonOut)

	var parsed struct {
		Lines []struct {
			Text       string  `json:"text"`
			Confidence float32 `json:"confidence"`
		} `json:"lines"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &parsed); err != nil {
		panic(err)
	}
	var combined strings.Builder
	for _, l := range parsed.Lines {
		combined.WriteString(l.Text)
		combined.WriteByte(' ')
	}
	low := strings.ToLower(combined.String())
	compact := strings.NewReplacer("-", "", " ", "", "_", "").Replace(low)
	if !strings.Contains(compact, "pureutils") || !strings.Contains(low, "2026") {
		panic(fmt.Errorf("unexpected OCR recognition output: %q", combined.String()))
	}
	fmt.Println("Smoke test PASSED!")
}
