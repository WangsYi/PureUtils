package host

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Fluent 2 motion choreography presets shared across host desktop windows.
var (
	// hostHoverTransition gives buttons, sidebar items, menu rows, and hotkey
	// chips crisp, tactile color/border feedback.
	hostHoverTransition = ui.ElementTransition{
		Colors:   true,
		Duration: 115 * time.Millisecond,
		Ease:     ui.EaseOut,
	}

	// hostSelectionSpring drives matched sliding selection pills and accent bars
	// across Settings navigation, Quick Launcher rows, action menus, and tray menus.
	hostSelectionSpring = ui.Animation{
		Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.12},
	}

	// hostPopoverSpring drives floating popovers (Launcher Alt+Enter menu, tray
	// popup, floating Save Bar) with a calm Fluent 2 settle.
	hostPopoverSpring = ui.Animation{
		Spring: ui.SpringOptions{Duration: 230 * time.Millisecond, Bounce: 0.08},
	}

	// hostPanelSpring drives top-level floating command panels (Quick Launcher).
	hostPanelSpring = ui.Animation{
		Spring: ui.SpringOptions{Duration: 250 * time.Millisecond, Bounce: 0.06},
	}

	// hostToastSpring drives notification toast slide-in entrance.
	hostToastSpring = ui.Animation{
		Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.10},
	}

	// hostPageEnterTransition provides Windows 11 drill-in / crossfade motion
	// when navigating between Settings pages or Onboarding steps.
	hostPageEnterTransition = ui.ElementTransition{
		Enter:     &ui.Motion{Y: 12, Opacity: 0},
		Animation: &ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut},
	}

	// hostSaveBarTransition glides the floating Settings Save Bar into view when
	// dirty/recording/status state activates and eases it out when dismissed.
	hostSaveBarTransition = ui.ElementTransition{
		Enter:     &ui.Motion{Y: 14, Scale: 0.98, Opacity: 0},
		Exit:      &ui.Motion{Y: 10, Scale: 0.98, Opacity: 0},
		Animation: &hostPopoverSpring,
	}

	// hostRibbonTransition smoothly slides and collapses contextual ribbons.
	hostRibbonTransition = ui.ElementTransition{
		Enter:    &ui.Motion{Y: -6, Collapse: true, Opacity: 0},
		Exit:     &ui.Motion{Y: -6, Collapse: true, Opacity: 0},
		Duration: 200 * time.Millisecond,
		Ease:     ui.EaseOut,
	}

	// hostPopoverTransition animates floating popovers (e.g. Launcher Alt+Enter
	// action menu) in and out with spring scale and vertical glide.
	hostPopoverTransition = ui.ElementTransition{
		Enter:     &ui.Motion{Y: 8, Scale: 0.96, Opacity: 0},
		Exit:      &ui.Motion{Y: 6, Scale: 0.96, Opacity: 0},
		Animation: &hostPopoverSpring,
	}

	// hostBackdropTransition gently fades overlay click-dismiss backdrops.
	hostBackdropTransition = ui.ElementTransition{
		Enter:    &ui.Motion{Opacity: 0},
		Exit:     &ui.Motion{Opacity: 0},
		Duration: 150 * time.Millisecond,
		Ease:     ui.EaseOut,
	}

	// hostCardTransition smoothly reveals and collapses inline status/details
	// blocks (update release notes, download progress, validation errors).
	hostCardTransition = ui.ElementTransition{
		Enter:    &ui.Motion{Y: 6, Collapse: true, Opacity: 0},
		Exit:     &ui.Motion{Y: 4, Collapse: true, Opacity: 0},
		Duration: 200 * time.Millisecond,
		Ease:     ui.EaseOut,
	}

	// hostInlineFadeTransition smoothly fades small inline action icons (clear
	// button, hotkey reset button) in and out.
	hostInlineFadeTransition = ui.ElementTransition{
		Enter:    &ui.Motion{Scale: 0.88, Opacity: 0},
		Exit:     &ui.Motion{Scale: 0.88, Opacity: 0},
		Duration: 150 * time.Millisecond,
		Ease:     ui.EaseOut,
	}

	// hostToastExitTransition slides and fades a dismissed toast toward the
	// screen edge before its native window closes.
	hostToastExitTransition = ui.ElementTransition{
		Exit:     &ui.Motion{X: 24, Scale: 0.97, Opacity: 0},
		Duration: 170 * time.Millisecond,
		Ease:     ui.EaseIn,
	}
)

// hostStaggerCardTransition returns a calm staggered entrance transition for
// sequential cards inside Onboarding or overview grids.
func hostStaggerCardTransition(index int) ui.ElementTransition {
	delay := time.Duration(index) * 26 * time.Millisecond
	if delay > 130*time.Millisecond {
		delay = 130 * time.Millisecond
	}
	return ui.ElementTransition{
		Colors: true,
		Enter:  &ui.Motion{Y: 10, Opacity: 0},
		Animation: &ui.Animation{
			Duration: 230 * time.Millisecond,
			Ease:     ui.EaseOut,
			Delay:    delay,
		},
	}
}

// hostEnterProgress drives a one-shot 0 -> 1 spring entrance on a freshly
// opened floating window (Quick Launcher, Tray Menu, Notification Toast).
// When active is false (headless single-frame layout tests), it returns 1
// immediately so views render settled without requiring clock advancement.
func hostEnterProgress(el ui.Element, active bool, anim ui.Animation, started *bool) float32 {
	if !active {
		return 1
	}
	if !*started {
		*started = true
		el.Jump("host-enter", 0)
	}
	return el.AnimateTo("host-enter", 1, anim)
}
