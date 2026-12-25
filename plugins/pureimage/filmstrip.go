package pureimage

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	pureui "pureutils/pkg/purekit/ui"
)

const (
	filmstripThumbMaxDim = 96
	filmstripCacheLimit  = 48
	filmstripTileW       = float32(64)
	filmstripTileH       = float32(44)
	filmstripBarH        = float32(60)
)

func (v *Viewer) clearFilmstrip() {
	v.filmstripMu.Lock()
	for k, bmp := range v.filmstripThumbs {
		if bmp != nil {
			bmp.ReleasePixels()
		}
		delete(v.filmstripThumbs, k)
	}
	v.filmstripLoading = nil
	v.filmstripMu.Unlock()
}

func (v *Viewer) toggleFilmstrip() {
	if len(v.items) < 2 {
		v.filmstripOpen = false
		return
	}
	v.filmstripOpen = !v.filmstripOpen
	v.showHUD()
}

func (v *Viewer) jumpToIndex(target int) {
	if target < 0 || target >= len(v.items) || target == v.idx {
		return
	}
	if target > v.idx {
		v.motion.pendingNavDir = 1
	} else {
		v.motion.pendingNavDir = -1
	}
	v.idx = target
	v.loadCurrent()
	v.showHUD()
}

func (v *Viewer) filmstripThumbnail(path string) *ui.Bitmap {
	if path == "" {
		return nil
	}
	// Reuse currently loaded bitmap for the active item so active tile is instant.
	if v.bmp != nil && v.path != "" && strings.EqualFold(filepath.Clean(v.path), filepath.Clean(path)) {
		return v.bmp
	}

	v.filmstripMu.Lock()
	if bmp, ok := v.filmstripThumbs[path]; ok {
		v.filmstripMu.Unlock()
		return bmp
	}
	if v.filmstripLoading[path] {
		v.filmstripMu.Unlock()
		return nil
	}
	if v.filmstripLoading == nil {
		v.filmstripLoading = map[string]bool{}
	}
	v.filmstripLoading[path] = true
	v.filmstripMu.Unlock()

	if v.cb.Headless {
		bmp, _, _, _, _, _, err := decodePreviewEx(path, filmstripThumbMaxDim, 0, false, false)
		v.storeFilmstripThumb(path, bmp, err)
		if err != nil {
			return nil
		}
		return bmp
	}

	go func() {
		bmp, _, _, _, _, _, err := decodePreviewEx(path, filmstripThumbMaxDim, 0, false, false)
		if v.closed.Load() {
			if bmp != nil {
				bmp.ReleasePixels()
			}
			return
		}
		mygo.RunOnMain(func() {
			if v.closed.Load() {
				if bmp != nil {
					bmp.ReleasePixels()
				}
				return
			}
			v.storeFilmstripThumb(path, bmp, err)
			if v.win != nil {
				v.win.Invalidate()
			}
		})
	}()
	return nil
}

func (v *Viewer) storeFilmstripThumb(path string, bmp *ui.Bitmap, err error) {
	v.filmstripMu.Lock()
	delete(v.filmstripLoading, path)
	if err != nil || bmp == nil {
		v.filmstripMu.Unlock()
		return
	}
	if v.filmstripThumbs == nil {
		v.filmstripThumbs = map[string]*ui.Bitmap{}
	}
	if old, ok := v.filmstripThumbs[path]; ok && old != nil && old != bmp {
		old.ReleasePixels()
	}
	v.filmstripThumbs[path] = bmp
	// Evict arbitrary distant entries if cache grows beyond limit.
	for len(v.filmstripThumbs) > filmstripCacheLimit {
		for k, old := range v.filmstripThumbs {
			if k == path || k == v.path {
				continue
			}
			if old != nil {
				old.ReleasePixels()
			}
			delete(v.filmstripThumbs, k)
			break
		}
	}
	v.filmstripMu.Unlock()
}

func (v *Viewer) drawFilmstrip(c *ui.Context, pal pureui.Palette, hudAlpha float32) {
	if !v.filmstripOpen || len(v.items) < 2 || hudAlpha <= 0.01 {
		return
	}

	// Render a centered window of nearby thumbnails around v.idx so huge folders stay fast.
	maxVisible := int((v.viewW - 80) / (filmstripTileW + 6))
	if maxVisible < 3 {
		maxVisible = 3
	}
	if maxVisible > 15 {
		maxVisible = 15
	}
	start := v.idx - maxVisible/2
	if start < 0 {
		start = 0
	}
	end := start + maxVisible
	if end > len(v.items) {
		end = len(v.items)
		start = max(0, end-maxVisible)
	}

	stripBg := ui.RGBA(18, 20, 25, 0.78)
	stripBorder := ui.RGBA(255, 255, 255, 0.12)
	tileBg := ui.RGBA(255, 255, 255, 0.06)
	if !pal.Dark {
		stripBg = ui.RGBA(248, 249, 252, 0.86)
		stripBorder = ui.RGBA(24, 24, 27, 0.10)
		tileBg = ui.RGBA(24, 24, 27, 0.06)
	}

	ui.Overlay(c, func() {
		ui.Row(c).
			Absolute().Bottom(bottomBarH + 8).Left(0).Right(0).
			Justify(ui.Center).
			Opacity(hudAlpha).
			PassThrough().
			Children(func() {
				strip := ui.Row(c.Key("viewer-filmstrip")).
					Height(filmstripBarH).
					Padding(6, 10).
					Gap(6).
					AlignItems(ui.Center).
					Radius(10).
					Material(pureui.HudGlass(stripBg)).
					Border(1, stripBorder).
					HandleInput(v.handleBottomBarInput)
				if !pureui.UseReducedEffects() {
					strip.Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.30))
				}
				strip.Children(func() {
					for i := start; i < end; i++ {
						i := i
						itemPath := v.items[i]
						active := i == v.idx
						thumb := v.filmstripThumbnail(itemPath)

						borderColor := stripBorder
						borderW := float32(1)
						if active {
							borderColor = pal.Accent
							borderW = 2
						}

						btn := ui.ButtonBase(c.Key("fs-" + itemPath)).
							Size(filmstripTileW, filmstripTileH).
							Radius(6).
							Background(tileBg).
							Border(borderW, borderColor).
							Clip().
							Center().
							Label(filepath.Base(itemPath)).
							Tooltip(filepath.Base(itemPath))
						if !active {
							btn.Opacity(0.76)
							if v.elemHovered(btn) {
								btn.Opacity(1.0)
								btn.Border(1.5, pal.TextSecondary)
							}
						}
						btn.Children(func() {
							if thumb != nil {
								ui.Image(c, thumb).Fit(ui.Cover).Fill().PassThrough()
							} else {
								ui.Icon(c, iconOpenFile).Size(16, 16).TextColor(pal.TextMuted)
							}
						})
						if btn.Clicked() {
							v.jumpToIndex(i)
						}
					}
				})
			})
	})
}
