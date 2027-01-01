package pureimage

import (
	"image"
	stddraw "image/draw"
	"math"

	"github.com/egoist/mygo/ui"
)

const (
	// gpuMaxTextureDim is the Direct3D 11 Feature Level 11_0 maximum 2D texture
	// dimension (D3D11_REQ_TEXTURE2D_U_OR_V_DIMENSION). Single GPU bitmaps must
	// never exceed this limit on either axis or CreateTexture2D fails silently.
	gpuMaxTextureDim = 16384

	// viewerTileSize splits oversized (> gpuMaxTextureDim) full-resolution images
	// into GPU-safe tiles (max 16 MB RGBA per tile) that upload lazily on demand
	// for only the visible viewport.
	viewerTileSize = 2048

	// maxCachedTiles caps resident GPU tile bitmaps via LRU eviction (hard cap
	// 8 * 16 MB = 128 MB) so panning across 100-500 MP panoramas keeps RAM/VRAM bounded.
	maxCachedTiles = 8
)

type cachedTile struct {
	bmp      *ui.Bitmap
	lastUsed uint64
}

type regionDecodeFunc func(data []byte, rect image.Rectangle, dst *image.RGBA) error

// tiledImage renders images larger than gpuMaxTextureDim by lazily extracting
// or ROI-decoding and caching only the tiles intersecting the active viewport.
type tiledImage struct {
	src          image.Image
	jpegData     []byte
	regionDecode regionDecodeFunc
	fallbackBmp  *ui.Bitmap // non-owning preview bitmap used when zoomed far out
	w, h         int
	tileSize     int
	cols         int
	rows         int
	skipAlpha    bool
	tiles        map[int]*cachedTile
	tick         uint64
}

func newTiledImage(src image.Image, tileSize int, skipAlpha bool) *tiledImage {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	if tileSize <= 0 {
		tileSize = viewerTileSize
	}
	if tileSize > gpuMaxTextureDim {
		tileSize = gpuMaxTextureDim
	}
	return &tiledImage{
		src:       src,
		w:         w,
		h:         h,
		tileSize:  tileSize,
		cols:      (w + tileSize - 1) / tileSize,
		rows:      (h + tileSize - 1) / tileSize,
		skipAlpha: skipAlpha,
		tiles:     make(map[int]*cachedTile, maxCachedTiles),
	}
}

// newJPEGRegionTiledImage creates a lazy tiledImage backed directly by compressed
// JPEG bytes so each requested tile decodes only its 2048x2048 ROI via
// DecodeCodecJPEGRegion without ever decoding the full image into RAM.
func newJPEGRegionTiledImage(jpegData []byte, origW, origH, tileSize int, regionDecode regionDecodeFunc) *tiledImage {
	if len(jpegData) == 0 || origW <= 0 || origH <= 0 {
		return nil
	}
	if tileSize <= 0 {
		tileSize = viewerTileSize
	}
	if tileSize > gpuMaxTextureDim {
		tileSize = gpuMaxTextureDim
	}
	if regionDecode == nil {
		regionDecode = DecodeCodecJPEGRegion
	}
	return &tiledImage{
		jpegData:     jpegData,
		regionDecode: regionDecode,
		w:            origW,
		h:            origH,
		tileSize:     tileSize,
		cols:         (origW + tileSize - 1) / tileSize,
		rows:         (origH + tileSize - 1) / tileSize,
		skipAlpha:    true,
		tiles:        make(map[int]*cachedTile, maxCachedTiles),
	}
}

func (ti *tiledImage) hasSource() bool {
	return ti != nil && (ti.src != nil || len(ti.jpegData) > 0)
}

func (ti *tiledImage) IsJPEGRegion() bool {
	return ti != nil && len(ti.jpegData) > 0 && ti.src == nil
}

// SetFallbackBitmap attaches a non-owning preview bitmap used when the viewport
// spans more tiles than maxCachedTiles (e.g. while zooming out to fitView),
// avoiding single-frame LRU cache thrashing.
func (ti *tiledImage) SetFallbackBitmap(bmp *ui.Bitmap) {
	if ti == nil {
		return
	}
	ti.fallbackBmp = bmp
}

func (ti *tiledImage) Size() (int, int) {
	if ti == nil {
		return 0, 0
	}
	return ti.w, ti.h
}

func (ti *tiledImage) CachedCount() int {
	if ti == nil {
		return 0
	}
	return len(ti.tiles)
}

func (ti *tiledImage) tileSourceRect(col, row int) image.Rectangle {
	if ti == nil || col < 0 || row < 0 || col >= ti.cols || row >= ti.rows {
		return image.Rectangle{}
	}
	x0 := col * ti.tileSize
	y0 := row * ti.tileSize
	x1 := min(ti.w, x0+ti.tileSize)
	y1 := min(ti.h, y0+ti.tileSize)
	return image.Rect(x0, y0, x1, y1)
}

// fallbackDecodeFull decodes compressed jpegData into ti.src if runtime ROI
// decoding fails on a particular JPEG, allowing transparent fallback to the
// in-memory tiled path without blanking the viewport. On failure, jpegData is
// cleared so subsequent repaints use fallbackBmp without retry loops.
func (ti *tiledImage) fallbackDecodeFull() bool {
	if ti == nil || len(ti.jpegData) == 0 || ti.src != nil {
		return ti != nil && ti.src != nil
	}
	data := ti.jpegData
	ti.jpegData = nil
	img, _, _, _, err := DecodeSource(data, "tile.jpg", 0)
	if err != nil || img == nil {
		return false
	}
	b := img.Bounds()
	if b.Dx() != ti.w || b.Dy() != ti.h {
		return false
	}
	ti.src = img
	return true
}

func (ti *tiledImage) getTileBitmap(col, row int) *ui.Bitmap {
	if !ti.hasSource() || col < 0 || row < 0 || col >= ti.cols || row >= ti.rows {
		return nil
	}
	key := row*ti.cols + col
	ti.tick++
	if ct, ok := ti.tiles[key]; ok {
		ct.lastUsed = ti.tick
		return ct.bmp
	}
	sr := ti.tileSourceRect(col, row)
	if sr.Empty() {
		return nil
	}
	var tileRGBA *image.RGBA
	if ti.src != nil {
		tileRGBA = extractTileRGBA(ti.src, sr)
	} else {
		tileRGBA = image.NewRGBA(image.Rect(0, 0, sr.Dx(), sr.Dy()))
		decodeFn := ti.regionDecode
		if decodeFn == nil {
			decodeFn = DecodeCodecJPEGRegion
		}
		if err := decodeFn(ti.jpegData, sr, tileRGBA); err != nil {
			if !ti.fallbackDecodeFull() {
				return nil
			}
			tileRGBA = extractTileRGBA(ti.src, sr)
		}
	}
	bmp := ui.NewBitmap(tileRGBA)
	for len(ti.tiles) >= maxCachedTiles {
		ti.evictOldest()
	}
	ti.tiles[key] = &cachedTile{bmp: bmp, lastUsed: ti.tick}
	return bmp
}

func (ti *tiledImage) evictOldest() {
	var oldestKey int
	var oldestTick uint64 = math.MaxUint64
	found := false
	for k, ct := range ti.tiles {
		if ct.lastUsed < oldestTick {
			oldestTick = ct.lastUsed
			oldestKey = k
			found = true
		}
	}
	if !found {
		return
	}
	if ct := ti.tiles[oldestKey]; ct != nil && ct.bmp != nil {
		ct.bmp.ReleasePixels()
	}
	delete(ti.tiles, oldestKey)
}

func (ti *tiledImage) Release() {
	if ti == nil {
		return
	}
	for k, ct := range ti.tiles {
		if ct != nil && ct.bmp != nil {
			ct.bmp.ReleasePixels()
		}
		delete(ti.tiles, k)
	}
	ti.src = nil
	ti.jpegData = nil
	ti.regionDecode = nil
	ti.fallbackBmp = nil
}

// extractTileRGBA extracts relative region sr (within [0,w) x [0,h)) from src into
// a tight-stride premultiplied *image.RGBA suitable for zero-copy GPU upload.
func extractTileRGBA(src image.Image, sr image.Rectangle) *image.RGBA {
	w, h := sr.Dx(), sr.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sb := src.Bounds()
	ox, oy := sb.Min.X+sr.Min.X, sb.Min.Y+sr.Min.Y

	switch im := src.(type) {
	case *image.RGBA:
		rowBytes := w * 4
		for y := 0; y < h; y++ {
			so := (oy+y-im.Rect.Min.Y)*im.Stride + (ox-im.Rect.Min.X)*4
			do := y * dst.Stride
			copy(dst.Pix[do:do+rowBytes], im.Pix[so:so+rowBytes])
		}
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			so := (oy+y-im.Rect.Min.Y)*im.Stride + (ox-im.Rect.Min.X)*4
			sRow := im.Pix[so:]
			dRow := dst.Pix[y*dst.Stride:]
			for x := 0; x < w*4; x += 4 {
				a := sRow[x+3]
				if a == 255 {
					dRow[x+0] = sRow[x+0]
					dRow[x+1] = sRow[x+1]
					dRow[x+2] = sRow[x+2]
					dRow[x+3] = 255
					continue
				}
				if a == 0 {
					continue
				}
				fa := uint32(a)
				dRow[x+0] = uint8((uint32(sRow[x+0])*fa + 127) / 255)
				dRow[x+1] = uint8((uint32(sRow[x+1])*fa + 127) / 255)
				dRow[x+2] = uint8((uint32(sRow[x+2])*fa + 127) / 255)
				dRow[x+3] = a
			}
		}
	default:
		stddraw.Draw(dst, dst.Bounds(), src, image.Pt(ox, oy), stddraw.Src)
	}
	return dst
}

func (ti *tiledImage) paintFallback(p *ui.Painter, dst ui.Rect, opts ui.ImageOptions) bool {
	if ti == nil || ti.fallbackBmp == nil {
		return false
	}
	fbw, fbh := ti.fallbackBmp.Size()
	if fbw <= 0 || fbh <= 0 {
		return false
	}
	p.ImageRegion(
		ti.fallbackBmp,
		ui.Rect{X: 0, Y: 0, W: float32(fbw), H: float32(fbh)},
		dst,
		opts,
	)
	return true
}

// paint draws all tiles intersecting viewport into dst and returns the number of tiles rendered.
func (ti *tiledImage) paint(p *ui.Painter, viewport, dst ui.Rect, rotDeg float32, opts ui.ImageOptions) int {
	if ti == nil || ti.w <= 0 || ti.h <= 0 || dst.W <= 0 || dst.H <= 0 {
		return 0
	}
	if !ti.hasSource() {
		ti.paintFallback(p, dst, opts)
		return 0
	}

	c0, c1 := 0, ti.cols-1
	r0, r1 := 0, ti.rows-1
	if math.Abs(float64(rotDeg)) <= motionRotEps && viewport.W > 0 && viewport.H > 0 {
		vx0 := max(dst.X, viewport.X)
		vy0 := max(dst.Y, viewport.Y)
		vx1 := min(dst.X+dst.W, viewport.X+viewport.W)
		vy1 := min(dst.Y+dst.H, viewport.Y+viewport.H)
		if vx1 <= vx0 || vy1 <= vy0 {
			return 0
		}
		sx0 := float64(vx0-dst.X) * float64(ti.w) / float64(dst.W)
		sx1 := float64(vx1-dst.X) * float64(ti.w) / float64(dst.W)
		sy0 := float64(vy0-dst.Y) * float64(ti.h) / float64(dst.H)
		sy1 := float64(vy1-dst.Y) * float64(ti.h) / float64(dst.H)

		c0 = max(0, min(ti.cols-1, int(math.Floor(sx0))/ti.tileSize))
		c1 = max(c0, min(ti.cols-1, int(math.Ceil(sx1)-1)/ti.tileSize))
		r0 = max(0, min(ti.rows-1, int(math.Floor(sy0))/ti.tileSize))
		r1 = max(r0, min(ti.rows-1, int(math.Ceil(sy1)-1)/ti.tileSize))
	}

	// Avoid single-frame LRU cache thrashing when zoomed far out (e.g. fitView
	// or rotation transition): the preview bitmap already covers dst cleanly.
	visTiles := (c1 - c0 + 1) * (r1 - r0 + 1)
	if visTiles > maxCachedTiles && ti.paintFallback(p, dst, opts) {
		return 0
	}

	drawn := 0
	fw := float32(ti.w)
	fh := float32(ti.h)
	for row := r0; row <= r1; row++ {
		for col := c0; col <= c1; col++ {
			sr := ti.tileSourceRect(col, row)
			if sr.Empty() {
				continue
			}
			bmp := ti.getTileBitmap(col, row)
			if bmp == nil {
				continue
			}
			dx0 := dst.X + float32(sr.Min.X)*dst.W/fw
			dx1 := dst.X + float32(sr.Max.X)*dst.W/fw
			dy0 := dst.Y + float32(sr.Min.Y)*dst.H/fh
			dy1 := dst.Y + float32(sr.Max.Y)*dst.H/fh
			p.ImageRegion(
				bmp,
				ui.Rect{X: 0, Y: 0, W: float32(sr.Dx()), H: float32(sr.Dy())},
				ui.Rect{X: dx0, Y: dy0, W: dx1 - dx0, H: dy1 - dy0},
				opts,
			)
			drawn++
		}
	}
	if drawn == 0 {
		ti.paintFallback(p, dst, opts)
	}
	return drawn
}
