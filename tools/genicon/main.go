package main

import (
	"bytes"
	"embed"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/fogleman/gg"
	xdraw "golang.org/x/image/draw"
)

//go:embed assets/*.png
var iconAssets embed.FS

var iconSizes = []int{16, 24, 32, 48, 64, 128, 256}

type iconTarget struct {
	name      string
	extraPNGs []string
}

var iconTargets = []iconTarget{
	{
		name: "icon",
		extraPNGs: []string{
			filepath.Join("internal", "host", "icon.png"),
			filepath.Join("docs", "assets", "icon.png"),
		},
	},
	{
		name: "setup",
	},
	{
		name: "image",
		extraPNGs: []string{
			filepath.Join("plugins", "pureimage", "icon.png"),
			filepath.Join("docs", "assets", "image.png"),
		},
	},
	{
		name: "video",
		extraPNGs: []string{
			filepath.Join("plugins", "purevideo", "video.png"),
			filepath.Join("docs", "assets", "video.png"),
		},
	},
	{
		name: "zip",
		extraPNGs: []string{
			filepath.Join("plugins", "purezip", "zip.png"),
			filepath.Join("docs", "assets", "zip.png"),
		},
	},
	{
		name: "monitor",
		extraPNGs: []string{
			filepath.Join("plugins", "puremonitor", "monitor.png"),
			filepath.Join("docs", "assets", "monitor.png"),
		},
	},
	{
		name: "find",
		extraPNGs: []string{
			filepath.Join("plugins", "purefind", "find.png"),
			filepath.Join("docs", "assets", "find.png"),
		},
	},
	{
		name: "tune",
		extraPNGs: []string{
			filepath.Join("plugins", "puretune", "tune.png"),
			filepath.Join("docs", "assets", "tune.png"),
		},
	},
}

func main() {
	videoOnly := flag.Bool("video-only", false, "generate only PureVideo icon assets without touching .syso")
	monitorOnly := flag.Bool("monitor-only", false, "generate only PureMonitor icon assets without touching .syso")
	flag.Parse()
	if err := run(*videoOnly, *monitorOnly); err != nil {
		fmt.Fprintf(os.Stderr, "genicon: %v\n", err)
		os.Exit(1)
	}
}

func run(videoOnly, monitorOnly bool) error {
	if videoOnly {
		return runSingleTarget("video")
	}
	if monitorOnly {
		return runSingleTarget("monitor")
	}

	var appPNGs map[int][]byte
	for _, tgt := range iconTargets {
		scaled, err := generateIconSet(tgt.name, tgt.extraPNGs...)
		if err != nil {
			return err
		}
		if tgt.name == "icon" {
			appPNGs = scaled
		}
	}

	if err := generateButtonArt(); err != nil {
		return err
	}

	syso, err := buildSysoAMD64(iconSizes, appPNGs)
	if err != nil {
		return fmt.Errorf("build syso: %w", err)
	}
	if err := os.WriteFile("rsrc_windows_amd64.syso", syso, 0o644); err != nil {
		return err
	}
	fmt.Println("Generated resources/{icon,setup,image,video,zip,monitor,find,tune}.{png,ico}, plugin & docs PNG assets, resources/btn-primary.png, rsrc_windows_amd64.syso")
	return nil
}

func runSingleTarget(name string) error {
	for _, tgt := range iconTargets {
		if tgt.name == name {
			if _, err := generateIconSet(tgt.name, tgt.extraPNGs...); err != nil {
				return err
			}
			fmt.Printf("Generated resources/%s.{png,ico} and %v\n", name, tgt.extraPNGs)
			return nil
		}
	}
	return fmt.Errorf("unknown icon target %q", name)
}

func loadMasterPNG(name string) (*image.RGBA, error) {
	f, err := iconAssets.Open("assets/" + name + ".png")
	if err != nil {
		return nil, fmt.Errorf("open embedded icon master %q: %w", name, err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode embedded icon master %q: %w", name, err)
	}
	return imageToRGBA(img), nil
}

func generateIconSet(name string, extraPNGs ...string) (map[int][]byte, error) {
	master, err := loadMasterPNG(name)
	if err != nil {
		return nil, err
	}
	scaled, err := buildScaledPNGs(master, iconSizes)
	if err != nil {
		return nil, fmt.Errorf("scale %s icon: %w", name, err)
	}
	png256 := scaled[256]
	allPNGs := append([]string{filepath.Join("resources", name+".png")}, extraPNGs...)
	for _, p := range allPNGs {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, png256, 0o644); err != nil {
			return nil, err
		}
	}
	if err := writeICO(filepath.Join("resources", name+".ico"), iconSizes, scaled); err != nil {
		return nil, err
	}
	return scaled, nil
}

func generateButtonArt() error {
	const targetW, targetH = 392, 80
	sw, sh := targetW*2, targetH*2
	dc := gg.NewContext(sw, sh)
	w, h := float64(sw), float64(sh)
	r := 32.0 // 16px at 2x, 8px at 100% DPI

	dc.DrawRoundedRectangle(0, 0, w, h, r)
	dc.Clip()

	bg := gg.NewLinearGradient(0, 0, 0, h)
	bg.AddColorStop(0.0, color.NRGBA{R: 99, G: 102, B: 241, A: 255}) // #6366F1
	bg.AddColorStop(1.0, color.NRGBA{R: 79, G: 70, B: 229, A: 255})  // #4F46E5
	dc.SetFillStyle(bg)
	dc.DrawRectangle(0, 0, w, h)
	dc.Fill()

	// Delicate top highlight rim so button separates cleanly on both light and dark surfaces
	dc.SetRGBA255(255, 255, 255, 48)
	dc.SetLineWidth(3.0)
	dc.DrawRoundedRectangle(1.5, 1.5, w-3.0, h-3.0, r-1.5)
	dc.Stroke()

	master := imageToRGBA(dc.Image())
	dst := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), master, master.Bounds(), xdraw.Over, nil)

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join("resources", "btn-primary.png"), buf.Bytes(), 0o644)
}

func imageToRGBA(src image.Image) *image.RGBA {
	if r, ok := src.(*image.RGBA); ok {
		return r
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	xdraw.Copy(dst, image.Point{}, src, b, xdraw.Over, nil)
	return dst
}

func buildScaledPNGs(master *image.RGBA, sizes []int) (map[int][]byte, error) {
	out := make(map[int][]byte, len(sizes))
	for _, sz := range sizes {
		dst := image.NewRGBA(image.Rect(0, 0, sz, sz))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), master, master.Bounds(), xdraw.Over, nil)
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, dst); err != nil {
			return nil, err
		}
		out[sz] = buf.Bytes()
	}
	return out, nil
}

func writeICO(path string, sizes []int, pngs map[int][]byte) error {
	var buf bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&buf, le, uint16(0))
	_ = binary.Write(&buf, le, uint16(1))
	_ = binary.Write(&buf, le, uint16(len(sizes)))

	offset := uint32(6 + 16*len(sizes))
	for _, sz := range sizes {
		dim := byte(sz)
		if sz >= 256 {
			dim = 0
		}
		data := pngs[sz]
		buf.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&buf, le, uint16(1))
		_ = binary.Write(&buf, le, uint16(32))
		_ = binary.Write(&buf, le, uint32(len(data)))
		_ = binary.Write(&buf, le, offset)
		offset += uint32(len(data))
	}
	for _, sz := range sizes {
		buf.Write(pngs[sz])
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func buildSysoAMD64(sizes []int, pngs map[int][]byte) ([]byte, error) {
	const (
		machineAMD64     = uint16(0x8664)
		relocAMD64Addr32 = uint16(0x0003) // IMAGE_REL_AMD64_ADDR32NB
		rtIcon           = uint16(3)
		rtGroupIcon      = uint16(14)
		rtVersion        = uint16(16)
		rtManifest       = uint16(24)
		langID           = uint16(0x0409)
	)

	res := map[uint16]map[uint16][]byte{
		rtIcon:      {},
		rtVersion:   {1: buildVersionInfo()},
		rtManifest:  {1: []byte(buildManifest())},
		rtGroupIcon: {},
	}
	var group bytes.Buffer
	_ = binary.Write(&group, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	for i, sz := range sizes {
		id := uint16(i + 1)
		img := pngs[sz]
		res[rtIcon][id] = img
		dim := byte(sz)
		if sz >= 256 {
			dim = 0
		}
		group.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&group, binary.LittleEndian, [2]uint16{1, 32})
		_ = binary.Write(&group, binary.LittleEndian, uint32(len(img)))
		_ = binary.Write(&group, binary.LittleEndian, id)
	}
	res[rtGroupIcon][1] = group.Bytes()

	types := sortedKeys(res)
	dirSize := func(n int) int { return 16 + 8*n }
	size := dirSize(len(types))
	for _, t := range types {
		size += dirSize(len(res[t])) + len(res[t])*dirSize(1)
	}
	entriesAt := size
	count := 0
	for _, t := range types {
		count += len(res[t])
	}
	dataAt := entriesAt + 16*count

	raw := make([]byte, dataAt)
	le := binary.LittleEndian
	dir := func(at, n int) {
		le.PutUint16(raw[at+14:], uint16(n))
	}
	var relocs []uint32
	var data bytes.Buffer
	dir(0, len(types))
	next := dirSize(len(types))
	entry := entriesAt
	for i, t := range types {
		le.PutUint32(raw[16+8*i:], uint32(t))
		le.PutUint32(raw[16+8*i+4:], uint32(next)|0x80000000)
		ids := sortedKeys(res[t])
		idDir := next
		dir(idDir, len(ids))
		next += dirSize(len(ids))
		for j, id := range ids {
			le.PutUint32(raw[idDir+16+8*j:], uint32(id))
			le.PutUint32(raw[idDir+16+8*j+4:], uint32(next)|0x80000000)
			dir(next, 1)
			le.PutUint32(raw[next+16:], uint32(langID))
			le.PutUint32(raw[next+20:], uint32(entry))
			next += dirSize(1)

			for data.Len()%8 != 0 {
				data.WriteByte(0)
			}
			le.PutUint32(raw[entry:], uint32(dataAt+data.Len()))
			le.PutUint32(raw[entry+4:], uint32(len(res[t][id])))
			relocs = append(relocs, uint32(entry))
			entry += 16
			data.Write(res[t][id])
		}
	}
	raw = append(raw, data.Bytes()...)
	for len(raw)%4 != 0 {
		raw = append(raw, 0)
	}

	var out bytes.Buffer
	const headerSize, sectionHeaderSize = 20, 40
	rawAt := headerSize + sectionHeaderSize
	relocAt := rawAt + len(raw)
	symbolsAt := relocAt + 10*len(relocs)
	_ = binary.Write(&out, le, struct {
		Machine, Sections                   uint16
		Time, Symbols, SymbolCount          uint32
		OptionalHeaderSize, Characteristics uint16
	}{machineAMD64, 1, 0, uint32(symbolsAt), 1, 0, 0})
	_ = binary.Write(&out, le, struct {
		Name                                        [8]byte
		VirtualSize, VirtualAddress, RawSize, RawAt uint32
		RelocAt, LineNumbersAt                      uint32
		Relocs, LineNumbers                         uint16
		Characteristics                             uint32
	}{[8]byte{'.', 'r', 's', 'r', 'c'}, 0, 0, uint32(len(raw)), uint32(rawAt), uint32(relocAt), 0, uint16(len(relocs)), 0, 0x40000040})
	out.Write(raw)
	for _, r := range relocs {
		_ = binary.Write(&out, le, r)
		_ = binary.Write(&out, le, uint32(0))
		_ = binary.Write(&out, le, relocAMD64Addr32)
	}
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0))
	_ = binary.Write(&out, le, uint16(1))
	_ = binary.Write(&out, le, uint16(0))
	out.Write([]byte{3, 0})
	_ = binary.Write(&out, le, uint32(4))
	return out.Bytes(), nil
}

func sortedKeys[V any](m map[uint16]V) []uint16 {
	keys := make([]uint16, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func buildManifest() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="com.pureutils.app" version="1.12.0.0" processorArchitecture="*"/>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <activeCodePage xmlns="http://schemas.microsoft.com/SMI/2019/WindowsSettings">UTF-8</activeCodePage>
    </windowsSettings>
  </application>
</assembly>
`
}

func buildVersionInfo() []byte {
	fixed := make([]byte, 52)
	le := binary.LittleEndian
	le.PutUint32(fixed[0:], 0xFEEF04BD)
	le.PutUint32(fixed[4:], 0x00010000)
	le.PutUint32(fixed[8:], uint32(1)<<16|uint32(12))
	le.PutUint32(fixed[12:], uint32(0)<<16|uint32(0))
	copy(fixed[16:24], fixed[8:16])
	le.PutUint32(fixed[24:], 0x3F)
	le.PutUint32(fixed[32:], 0x00040004)
	le.PutUint32(fixed[36:], 1)

	var table []verNode
	for _, s := range [][2]string{
		{"CompanyName", "PureUtils"},
		{"FileDescription", "PureUtils"},
		{"FileVersion", "1.12.0"},
		{"InternalName", "PureUtils.exe"},
		{"LegalCopyright", "© 2026 PureUtils"},
		{"OriginalFilename", "PureUtils.exe"},
		{"ProductName", "PureUtils"},
		{"ProductVersion", "1.12.0"},
		{"MyGoIdentifier", "com.pureutils.app"},
	} {
		text := utf16.Encode([]rune(s[1] + "\x00"))
		value := make([]byte, 2*len(text))
		for i, u := range text {
			le.PutUint16(value[2*i:], u)
		}
		table = append(table, verNode{key: s[0], text: true, value: value, valueLen: len(text)})
	}
	root := verNode{
		key: "VS_VERSION_INFO", value: fixed, valueLen: len(fixed),
		children: []verNode{
			{key: "StringFileInfo", text: true, children: []verNode{{key: strings.ToLower("040904b0"), text: true, children: table}}},
			{key: "VarFileInfo", text: true, children: []verNode{{key: "Translation", value: []byte{0x09, 0x04, 0xB0, 0x04}, valueLen: 4}}},
		},
	}
	return root.encode()
}

type verNode struct {
	key      string
	text     bool
	value    []byte
	valueLen int
	children []verNode
}

func (n verNode) encode() []byte {
	b := make([]byte, 6)
	for _, u := range utf16.Encode([]rune(n.key + "\x00")) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	pad := func() {
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	pad()
	b = append(b, n.value...)
	for _, child := range n.children {
		pad()
		b = append(b, child.encode()...)
	}
	binary.LittleEndian.PutUint16(b[0:], uint16(len(b)))
	binary.LittleEndian.PutUint16(b[2:], uint16(n.valueLen))
	if n.text {
		binary.LittleEndian.PutUint16(b[4:], 1)
	}
	return b
}
