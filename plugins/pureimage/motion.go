package pureimage

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// viewerMotion drives 60fps+ framerate-independent exponential smoothing for
// zoom, pan, rotation, prev/next image crossfade+slide transitions, and HUD fade.
type viewerMotion struct {
	initialized bool
	animating   bool
	lastFrameAt time.Time

	displayZoom float32
	displayOff  ui.Point

	rotAnimDeg float32
	hudOpacity float32

	transPrevBmp  *ui.Bitmap
	transPrevW    int
	transPrevH    int
	transPrevZoom float32
	transPrevOff  ui.Point
	transProgress float32
	transDir      float32
	pendingNavDir float32

	lastViewW float32
	lastViewH float32
}

const (
	motionZoomLambda  = 20.0
	motionRotLambda   = 18.0
	motionTransLambda = 18.0
	motionHUDLambda   = 16.0

	motionZoomEps  = 0.0005
	motionOffEps   = 0.25
	motionRotEps   = 0.20
	motionTransEps = 0.005
	motionHUDEps   = 0.008
)

func zoomSettleEps(targetZ float32) float32 {
	eps := targetZ * 0.0005
	if eps < motionZoomEps {
		return motionZoomEps
	}
	return eps
}

func (v *Viewer) resetMotionForNewImage(preserveTransition bool) {
	if !preserveTransition {
		v.releaseTransition()
		v.motion.transProgress = 1
		v.motion.transDir = 0
		v.motion.pendingNavDir = 0
	}
	v.motion.rotAnimDeg = 0
	if v.viewW > 0 && v.viewH > 0 {
		v.motion.displayZoom = v.currentZoom()
		v.motion.displayOff = v.targetOffset()
		v.motion.initialized = true
	} else {
		v.motion.initialized = false
	}
}

func (v *Viewer) captureNavTransition(oldBmp *ui.Bitmap, oldW, oldH int) bool {
	dir := v.motion.pendingNavDir
	v.motion.pendingNavDir = 0
	if dir == 0 || oldBmp == nil || oldW <= 0 || oldH <= 0 || v.viewW <= 0 || v.viewH <= 0 {
		return false
	}
	v.releaseTransition()
	v.motion.transPrevBmp = oldBmp
	v.motion.transPrevW = oldW
	v.motion.transPrevH = oldH
	if v.motion.initialized && v.motion.displayZoom > 0 {
		v.motion.transPrevZoom = v.motion.displayZoom
		v.motion.transPrevOff = v.motion.displayOff
	} else {
		v.motion.transPrevZoom = v.currentZoom()
		v.motion.transPrevOff = v.targetOffset()
	}
	v.motion.transProgress = 0
	v.motion.transDir = dir
	return true
}

func (v *Viewer) triggerRotateAnim(deltaDeg float32) {
	// The newly decoded bitmap is already rotated by +deltaDeg, so offset visual
	// rotation by -deltaDeg and smoothly damp back to 0.
	v.motion.rotAnimDeg -= deltaDeg
	if v.motion.rotAnimDeg > 270 {
		v.motion.rotAnimDeg -= 360
	} else if v.motion.rotAnimDeg < -270 {
		v.motion.rotAnimDeg += 360
	}
}

func (v *Viewer) releaseTransition() {
	if v.motion.transPrevBmp != nil {
		v.motion.transPrevBmp.ReleasePixels()
		v.motion.transPrevBmp = nil
	}
	v.motion.transPrevW = 0
	v.motion.transPrevH = 0
	v.motion.transProgress = 1
	v.motion.transDir = 0
}

func (v *Viewer) snapMotion() {
	v.motion.displayZoom = v.currentZoom()
	v.motion.displayOff = v.targetOffset()
	v.motion.rotAnimDeg = 0
	v.motion.transProgress = 1
	v.releaseTransition()
	v.motion.hudOpacity = v.targetHUDOpacity()
	v.motion.animating = false
	v.motion.initialized = true
}

func (v *Viewer) targetHUDOpacity() float32 {
	if v.hudVisible || v.settingsOpen || v.sortOpen || v.zoomMenuOpen || v.openWithOpen || v.filmstripOpen || v.sliderDragging {
		return 1
	}
	return 0
}

func (v *Viewer) effectiveDisplayZoom() float32 {
	if v.motion.initialized && v.motion.displayZoom > 0 {
		return v.motion.displayZoom
	}
	return v.currentZoom()
}

func (v *Viewer) effectiveDisplayOff() ui.Point {
	if v.motion.initialized {
		return v.motion.displayOff
	}
	return v.targetOffset()
}

// isMotionSettled reports whether all zoom, pan, rotation, image-transition,
// and HUD opacity animations have converged to their targets.
func (v *Viewer) isMotionSettled() bool {
	if !v.motion.initialized {
		return true
	}
	targetZ := v.currentZoom()
	targetOff := v.targetOffset()
	if float32(math.Abs(float64(v.motion.displayZoom-targetZ))) > zoomSettleEps(targetZ) {
		return false
	}
	if float32(math.Abs(float64(v.motion.displayOff.X-targetOff.X))) > motionOffEps ||
		float32(math.Abs(float64(v.motion.displayOff.Y-targetOff.Y))) > motionOffEps {
		return false
	}
	if float32(math.Abs(float64(v.motion.rotAnimDeg))) > motionRotEps {
		return false
	}
	if v.motion.transPrevBmp != nil || v.motion.transProgress < 1-motionTransEps {
		return false
	}
	if float32(math.Abs(float64(v.motion.hudOpacity-v.targetHUDOpacity()))) > motionHUDEps {
		return false
	}
	return true
}

// stepMotion advances all active animations based on c.Now() frame delta and
// requests another animation frame until settled.
func (v *Viewer) stepMotion(c *ui.Context) {
	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}

	targetZ := v.currentZoom()
	targetOff := v.targetOffset()
	targetHUD := v.targetHUDOpacity()

	if !v.motion.initialized {
		v.motion.displayZoom = targetZ
		v.motion.displayOff = targetOff
		v.motion.hudOpacity = targetHUD
		if v.motion.transPrevBmp == nil {
			v.motion.transProgress = 1
		}
		v.motion.lastFrameAt = now
		v.motion.lastViewW = v.viewW
		v.motion.lastViewH = v.viewH
		v.motion.initialized = true
		v.motion.animating = !v.isMotionSettled()
		if v.motion.animating {
			c.AnimationFrame()
		}
		return
	}

	// Window resize while in fit mode tracks fitScale crisply with no rubberband lag.
	resized := v.motion.lastViewW != v.viewW || v.motion.lastViewH != v.viewH
	v.motion.lastViewW = v.viewW
	v.motion.lastViewH = v.viewH
	if resized && v.fit && v.motion.rotAnimDeg == 0 && v.motion.transPrevBmp == nil {
		v.motion.displayZoom = targetZ
		v.motion.displayOff = targetOff
	}

	if c.Instant() || c.Preferences().ReduceMotion {
		v.snapMotion()
		v.motion.lastFrameAt = now
		return
	}

	var dt float64
	if v.motion.animating {
		dt = now.Sub(v.motion.lastFrameAt).Seconds()
		if dt < 0 {
			dt = 0
		} else if dt > 0.05 {
			dt = 0.05
		}
	}
	v.motion.lastFrameAt = now

	// Direct 1:1 tracking while actively dragging with the pointer.
	if v.panning && v.panMoved {
		v.motion.displayOff = targetOff
	}

	if dt > 0 {
		// Using the exact same interpolation factor k for displayZoom and displayOff
		// keeps center-anchored zoom mathematically locked to the viewport center pixel.
		kz := float32(1 - math.Exp(-dt*motionZoomLambda))
		v.motion.displayZoom += (targetZ - v.motion.displayZoom) * kz
		if !(v.panning && v.panMoved) {
			v.motion.displayOff.X += (targetOff.X - v.motion.displayOff.X) * kz
			v.motion.displayOff.Y += (targetOff.Y - v.motion.displayOff.Y) * kz
		}
		if float32(math.Abs(float64(v.motion.displayZoom-targetZ))) <= zoomSettleEps(targetZ) {
			v.motion.displayZoom = targetZ
		}
		if float32(math.Abs(float64(v.motion.displayOff.X-targetOff.X))) <= motionOffEps {
			v.motion.displayOff.X = targetOff.X
		}
		if float32(math.Abs(float64(v.motion.displayOff.Y-targetOff.Y))) <= motionOffEps {
			v.motion.displayOff.Y = targetOff.Y
		}

		// Smooth rotation damping
		if v.motion.rotAnimDeg != 0 {
			kr := float32(1 - math.Exp(-dt*motionRotLambda))
			v.motion.rotAnimDeg += (0 - v.motion.rotAnimDeg) * kr
			if float32(math.Abs(float64(v.motion.rotAnimDeg))) <= motionRotEps {
				v.motion.rotAnimDeg = 0
			}
		}

		// Crossfade + subtle slide transition on prev/next navigation
		if v.motion.transProgress < 1 {
			kt := float32(1 - math.Exp(-dt*motionTransLambda))
			v.motion.transProgress += (1 - v.motion.transProgress) * kt
			if v.motion.transProgress >= 1-motionTransEps {
				v.motion.transProgress = 1
				v.releaseTransition()
			}
		}

		// Smooth HUD fade
		if v.motion.hudOpacity != targetHUD {
			kh := float32(1 - math.Exp(-dt*motionHUDLambda))
			v.motion.hudOpacity += (targetHUD - v.motion.hudOpacity) * kh
			if float32(math.Abs(float64(v.motion.hudOpacity-targetHUD))) <= motionHUDEps {
				v.motion.hudOpacity = targetHUD
			}
		}
	}

	if !v.isMotionSettled() {
		v.motion.animating = true
		c.AnimationFrame()
	} else {
		v.motion.animating = false
	}
}
