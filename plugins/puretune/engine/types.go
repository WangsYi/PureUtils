package engine

import (
	"fmt"
	"strings"
)

// RegHive identifies a Windows registry root hive.
type RegHive string

const (
	HiveHKLM RegHive = "HKLM"
	HiveHKCU RegHive = "HKCU"
)

// Win32 registry value type constants aligned with golang.org/x/sys/windows/registry.
const (
	RegTypeNone     uint32 = 0
	RegTypeSZ       uint32 = 1
	RegTypeExpandSZ uint32 = 2
	RegTypeBinary   uint32 = 3
	RegTypeDWORD    uint32 = 4
	RegTypeMultiSZ  uint32 = 7
	RegTypeQWORD    uint32 = 11
)

// RegValueType identifies the simplified typed target value used in declarative tweak rules.
type RegValueType string

const (
	RegDWORD  RegValueType = "dword"
	RegString RegValueType = "string"
)

// RegAction specifies whether applying a rule writes or deletes a registry value.
type RegAction string

const (
	RegSet    RegAction = "set"
	RegDelete RegAction = "delete"
)

// RegOp describes a single registry operation required by a tweak rule.
type RegOp struct {
	Hive      RegHive
	KeyPath   string
	ValueName string
	Action    RegAction
	Type      RegValueType
	DWORD     uint32
	String    string
}

// TargetValue converts a declarative RegOp into a concrete RegValue.
func (op RegOp) TargetValue() RegValue {
	if op.Action == RegDelete {
		return RegValue{Existed: false}
	}
	switch op.Type {
	case RegString:
		return RegValue{
			Existed: true,
			RawType: RegTypeSZ,
			String:  op.String,
		}
	default:
		return RegValue{
			Existed: true,
			RawType: RegTypeDWORD,
			DWORD:   op.DWORD,
		}
	}
}

// RegValue captures either the absence or exact typed payload of a registry value.
type RegValue struct {
	Existed  bool   `json:"existed"`
	RawType  uint32 `json:"rawType,omitempty"`
	DWORD    uint32 `json:"dword,omitempty"`
	String   string `json:"string,omitempty"`
	RawBytes []byte `json:"rawBytes,omitempty"`
}

// EqualTarget reports whether v currently matches op's desired target state.
func (v RegValue) EqualTarget(op RegOp) bool {
	if op.Action == RegDelete {
		return !v.Existed
	}
	if !v.Existed {
		return false
	}
	switch op.Type {
	case RegString:
		return (v.RawType == RegTypeSZ || v.RawType == RegTypeExpandSZ) && v.String == op.String
	default:
		return v.RawType == RegTypeDWORD && v.DWORD == op.DWORD
	}
}

// FormatSummary returns a compact non-localized representation for diagnostics.
func (v RegValue) FormatSummary() string {
	if !v.Existed {
		return "unset"
	}
	switch v.RawType {
	case RegTypeDWORD:
		return fmt.Sprintf("DWORD(%d)", v.DWORD)
	case RegTypeSZ, RegTypeExpandSZ:
		return fmt.Sprintf("SZ(%q)", v.String)
	default:
		return fmt.Sprintf("type=%d(%dB)", v.RawType, len(v.RawBytes))
	}
}

// TweakState describes the live registry state of a tweak rule.
type TweakState string

const (
	StateDefault  TweakState = "default"  // matches unconfigured OS/app default
	StateApplied  TweakState = "applied"  // target optimization is currently active
	StateExternal TweakState = "external" // modified externally to another explicit value
	StatePartial  TweakState = "partial"  // multi-op tweak is partially applied
)

// PresetID identifies a curated bundle of tweaks within a category.
type PresetID string

const (
	PresetRecommended PresetID = "recommended"
	PresetDeep        PresetID = "deep"
	PresetCustom      PresetID = "custom"
)

// CategorySpec registers one top-level optimization area (e.g. "edge", future Windows tweaks).
type CategorySpec struct {
	ID       string
	Title    func() string
	Subtitle func() string
	Notice   func() string
}

// GroupSpec defines a display group inside a category.
type GroupSpec struct {
	ID         string
	CategoryID string
	Title      func() string
}

// PresetSpec describes a selectable preset bundle inside a category.
type PresetSpec struct {
	ID         PresetID
	CategoryID string
	Title      func() string
	Summary    func() string
}

// TweakSpec declares a single reversible optimization toggle.
type TweakSpec struct {
	ID            string
	CategoryID    string
	GroupID       string
	Title         func() string
	Description   func() string
	PolicyKey     string
	Presets       []PresetID
	RequiresAdmin bool
	RestartHint   func() string
	Ops           []RegOp
}

// HasPreset reports whether tweak t is included in presetID.
func (t TweakSpec) HasPreset(presetID PresetID) bool {
	for _, p := range t.Presets {
		if p == presetID {
			return true
		}
	}
	return false
}

// TweakStatus pairs a static TweakSpec with live registry inspection results.
type TweakStatus struct {
	Spec           TweakSpec
	State          TweakState
	HasBackup      bool
	CurrentSummary string
}

// SnapshotEntry records the original state of a registry value before PureTune touched it.
type SnapshotEntry struct {
	Key        string   `json:"key"`
	TweakID    string   `json:"tweakId"`
	Hive       RegHive  `json:"hive"`
	KeyPath    string   `json:"keyPath"`
	ValueName  string   `json:"valueName"`
	Baseline   RegValue `json:"baseline"`
	RecordedAt string   `json:"recordedAt"`
}

// SnapshotFile is the on-disk JSON format stored under PureTune's plugin data directory.
type SnapshotFile struct {
	Version int                      `json:"version"`
	Entries map[string]SnapshotEntry `json:"entries"`
}

// Catalog holds registered optimization categories, groups, presets, and declarative rules.
type Catalog struct {
	categories []CategorySpec
	groups     []GroupSpec
	presets    []PresetSpec
	tweaks     []TweakSpec
	tweakByID  map[string]TweakSpec
}

// NewCatalog constructs an empty Catalog.
func NewCatalog() *Catalog {
	return &Catalog{
		tweakByID: make(map[string]TweakSpec),
	}
}

// RegisterCategory appends a CategorySpec.
func (c *Catalog) RegisterCategory(cat CategorySpec) {
	c.categories = append(c.categories, cat)
}

// RegisterGroup appends a GroupSpec.
func (c *Catalog) RegisterGroup(grp GroupSpec) {
	c.groups = append(c.groups, grp)
}

// RegisterPreset appends a PresetSpec.
func (c *Catalog) RegisterPreset(p PresetSpec) {
	c.presets = append(c.presets, p)
}

// RegisterTweak adds a TweakSpec to the catalog.
func (c *Catalog) RegisterTweak(t TweakSpec) {
	c.tweaks = append(c.tweaks, t)
	c.tweakByID[t.ID] = t
}

// Categories returns all registered optimization categories in display order.
func (c *Catalog) Categories() []CategorySpec {
	return append([]CategorySpec(nil), c.categories...)
}

// Category returns the category matching id, if present.
func (c *Catalog) Category(id string) (CategorySpec, bool) {
	for _, cat := range c.categories {
		if cat.ID == id {
			return cat, true
		}
	}
	return CategorySpec{}, false
}

// Groups returns all groups belonging to categoryID in display order.
func (c *Catalog) Groups(categoryID string) []GroupSpec {
	var out []GroupSpec
	for _, g := range c.groups {
		if g.CategoryID == categoryID {
			out = append(out, g)
		}
	}
	return out
}

// Presets returns all curated presets registered for categoryID.
func (c *Catalog) Presets(categoryID string) []PresetSpec {
	var out []PresetSpec
	for _, p := range c.presets {
		if p.CategoryID == categoryID {
			out = append(out, p)
		}
	}
	return out
}

// Tweaks returns all tweaks registered under categoryID.
func (c *Catalog) Tweaks(categoryID string) []TweakSpec {
	var out []TweakSpec
	for _, t := range c.tweaks {
		if t.CategoryID == categoryID {
			out = append(out, t)
		}
	}
	return out
}

// TweaksByGroup returns all tweaks matching categoryID and groupID.
func (c *Catalog) TweaksByGroup(categoryID, groupID string) []TweakSpec {
	var out []TweakSpec
	for _, t := range c.tweaks {
		if t.CategoryID == categoryID && t.GroupID == groupID {
			out = append(out, t)
		}
	}
	return out
}

// Tweak returns the tweak matching id, if registered.
func (c *Catalog) Tweak(id string) (TweakSpec, bool) {
	t, ok := c.tweakByID[id]
	return t, ok
}

// PresetDesiredMap builds a boolean selection map matching presetID for categoryID.
func (c *Catalog) PresetDesiredMap(categoryID string, presetID PresetID) map[string]bool {
	tweaks := c.Tweaks(categoryID)
	out := make(map[string]bool, len(tweaks))
	for _, t := range tweaks {
		out[t.ID] = t.HasPreset(presetID)
	}
	return out
}

// DetectPreset returns PresetRecommended or PresetDeep when desired matches an exact built-in preset,
// otherwise PresetCustom.
func (c *Catalog) DetectPreset(categoryID string, desired map[string]bool) PresetID {
	tweaks := c.Tweaks(categoryID)
	if len(tweaks) == 0 {
		return PresetCustom
	}
	for _, p := range c.Presets(categoryID) {
		matches := true
		for _, t := range tweaks {
			if desired[t.ID] != t.HasPreset(p.ID) {
				matches = false
				break
			}
		}
		if matches {
			return p.ID
		}
	}
	return PresetCustom
}

func normalizeHive(h RegHive) RegHive {
	switch strings.ToUpper(strings.TrimSpace(string(h))) {
	case string(HiveHKCU):
		return HiveHKCU
	default:
		return HiveHKLM
	}
}

func normalizeKeyPath(keyPath string) string {
	s := strings.ReplaceAll(strings.TrimSpace(keyPath), "/", `\`)
	s = strings.Trim(s, `\`)
	for strings.Contains(s, `\\`) {
		s = strings.ReplaceAll(s, `\\`, `\`)
	}
	return s
}
