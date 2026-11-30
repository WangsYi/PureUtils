//go:build !windows

package purezip

const hasNativeZipDrag = false

func (v *zipView) runNativeDrag(zipDragPlan) {
	v.dragActive.Store(false)
}
