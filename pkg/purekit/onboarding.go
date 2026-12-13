package purekit

import mygoui "github.com/egoist/mygo/ui"

// SetupItemCategory groups onboarding setup items into structured steps.
type SetupItemCategory string

const (
	SetupCategoryPaths      SetupItemCategory = "paths"
	SetupCategorySystem     SetupItemCategory = "system"
	SetupCategoryComponents SetupItemCategory = "components"
	SetupCategoryShell      SetupItemCategory = "shell"
)

// SetupPathConfig configures an inline default save/extract folder editor on a setup guide item.
type SetupPathConfig struct {
	Current     string
	Default     string
	Placeholder string
	DialogTitle string
	AllowEmpty  bool
	Apply       func(string) error
}

// SetupItemState summarizes the readiness state of an onboarding item.
type SetupItemState string

const (
	SetupStateReady       SetupItemState = "ready"
	SetupStateRecommended SetupItemState = "recommended"
	SetupStateOptional    SetupItemState = "optional"
	SetupStateNeedsAction SetupItemState = "needs_action"
	SetupStateBusy        SetupItemState = "busy"
)

// SetupAction represents an actionable button on a setup guide item.
type SetupAction struct {
	ID       string
	Label    string
	Primary  bool
	Disabled bool
	Run      func() error
}

// SetupGuideItem describes one extra permission, service, optional engine,
// or shell integration item presented by the first-run onboarding guide.
type SetupGuideItem struct {
	ID           string
	PluginID     string
	ModuleName   string
	Category     SetupItemCategory
	Order        int
	Icon         *mygoui.SVG
	Title        string
	Summary      string
	Detail       string
	State        SetupItemState
	StatusText   string
	Progress     float64
	ProgressText string
	ErrorText    string
	SettingsTab  string
	Actions      []SetupAction
	PathConfig   *SetupPathConfig
}

// SetupGuideProvider is an optional interface implemented by plugins that
// expose first-run setup guidance and in-place install/configure actions.
type SetupGuideProvider interface {
	SetupGuideItems(onChange func()) []SetupGuideItem
}
