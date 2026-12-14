package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

const execPlanVersion = 1

// ExecDirection indicates whether an ExecOp applies an optimization or restores baseline.
type ExecDirection string

const (
	ExecApply   ExecDirection = "apply"
	ExecRestore ExecDirection = "restore"
)

// ExecOp is a single serialized registry mutation executed directly or via elevated helper.
type ExecOp struct {
	TweakID   string        `json:"tweakId"`
	Direction ExecDirection `json:"direction"`
	Hive      RegHive       `json:"hive"`
	KeyPath   string        `json:"keyPath"`
	ValueName string        `json:"valueName"`
	Action    RegAction     `json:"action"`
	Value     RegValue      `json:"value,omitempty"`
	Baseline  RegValue      `json:"baseline,omitempty"`
}

// SnapshotKey returns the canonical snapshot key targeted by op.
func (op ExecOp) SnapshotKey() string {
	return SnapshotKey(op.Hive, op.KeyPath, op.ValueName)
}

// ExecCleanupKey instructs the executor to delete keyPath if it has zero remaining values/subkeys.
type ExecCleanupKey struct {
	Hive    RegHive `json:"hive"`
	KeyPath string  `json:"keyPath"`
}

// ExecPlan is passed from PureTune to ExecutePlan (or via temp JSON file to --tune-apply).
type ExecPlan struct {
	Version          int              `json:"version"`
	Ops              []ExecOp         `json:"ops"`
	CleanupEmptyKeys []ExecCleanupKey `json:"cleanupEmptyKeys,omitempty"`
}

// ExecOpResult records per-operation outcome returned from ExecutePlan.
type ExecOpResult struct {
	Index   int    `json:"index"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// ExecResult aggregates per-op and key-cleanup outcomes.
type ExecResult struct {
	Results        []ExecOpResult `json:"results"`
	CleanupRemoved []string       `json:"cleanupRemoved,omitempty"`
	FatalError     string         `json:"fatalError,omitempty"`
}

// ExecutePlan validates every target path against IsAllowedKeyPath and applies all ops in plan.
func ExecutePlan(store RegStore, plan ExecPlan) ExecResult {
	if store == nil {
		return ExecResult{FatalError: "nil registry store"}
	}
	for _, op := range plan.Ops {
		if !IsAllowedKeyPath(op.KeyPath) {
			return ExecResult{
				FatalError: fmt.Sprintf("disallowed registry key path: %q", op.KeyPath),
			}
		}
		if strings.TrimSpace(op.ValueName) == "" {
			return ExecResult{
				FatalError: fmt.Sprintf("empty value name under %q", op.KeyPath),
			}
		}
	}
	for _, ck := range plan.CleanupEmptyKeys {
		if !IsAllowedKeyPath(ck.KeyPath) {
			return ExecResult{
				FatalError: fmt.Sprintf("disallowed cleanup key path: %q", ck.KeyPath),
			}
		}
	}

	res := ExecResult{
		Results: make([]ExecOpResult, len(plan.Ops)),
	}
	for i, op := range plan.Ops {
		var err error
		switch op.Action {
		case RegDelete:
			err = store.DeleteValue(op.Hive, op.KeyPath, op.ValueName)
		case RegSet:
			err = store.WriteValue(op.Hive, op.KeyPath, op.ValueName, op.Value)
		default:
			err = fmt.Errorf("unknown action %q", op.Action)
		}
		if err != nil {
			res.Results[i] = ExecOpResult{Index: i, Success: false, Error: err.Error()}
		} else {
			res.Results[i] = ExecOpResult{Index: i, Success: true}
		}
	}

	for _, ck := range plan.CleanupEmptyKeys {
		if removed, err := store.DeleteKeyIfEmpty(ck.Hive, ck.KeyPath); err == nil && removed {
			res.CleanupRemoved = append(res.CleanupRemoved, string(normalizeHive(ck.Hive))+`\`+normalizeKeyPath(ck.KeyPath))
		}
	}
	return res
}

// ApplyReport summarizes an ApplySelection, RestoreAll, or RestoreTweak execution.
type ApplyReport struct {
	AppliedCount     int
	RestoredCount    int
	FailedCount      int
	NoChanges        bool
	CleanupRemoved   []string
	UsedElevation    bool
	NeedsEdgeRestart bool
	Err              error
}

// Options allows tests to inject isolated RegStore, SnapshotStore, privilege probe, and elevator.
type Options struct {
	SnapshotPath   string
	Catalog        *Catalog
	Store          RegStore
	IsElevated     func() bool
	ElevatedRunner func(plan ExecPlan) (ExecResult, error)
}

// Manager coordinates status inspection, baseline snapshot persistence, and on-demand elevation.
type Manager struct {
	mu             sync.Mutex
	catalog        *Catalog
	store          RegStore
	snap           *SnapshotStore
	isElevated     func() bool
	elevatedRunner func(plan ExecPlan) (ExecResult, error)
}

// NewManager initializes a PureTune engine Manager.
func NewManager(opts Options) (*Manager, error) {
	cat := opts.Catalog
	if cat == nil {
		cat = DefaultRegistry()
	}
	store := opts.Store
	if store == nil {
		store = NewWindowsRegStore()
	}
	snap, err := LoadSnapshotStore(opts.SnapshotPath)
	if err != nil {
		return nil, err
	}
	elevFn := opts.IsElevated
	if elevFn == nil {
		elevFn = platform.IsElevated
	}
	runner := opts.ElevatedRunner
	if runner == nil {
		runner = runElevatedPlanViaHelper
	}
	return &Manager{
		catalog:        cat,
		store:          store,
		snap:           snap,
		isElevated:     elevFn,
		elevatedRunner: runner,
	}, nil
}

func runElevatedPlanViaHelper(plan ExecPlan) (ExecResult, error) {
	planFile, err := os.CreateTemp("", "puretune-plan-*.json")
	if err != nil {
		return ExecResult{}, fmt.Errorf("create temp tune plan: %w", err)
	}
	planPath := planFile.Name()
	planBytes, merr := json.MarshalIndent(plan, "", "  ")
	if merr != nil {
		_ = planFile.Close()
		_ = os.Remove(planPath)
		return ExecResult{}, merr
	}
	if _, werr := planFile.Write(planBytes); werr != nil {
		_ = planFile.Close()
		_ = os.Remove(planPath)
		return ExecResult{}, werr
	}
	if cerr := planFile.Close(); cerr != nil {
		_ = os.Remove(planPath)
		return ExecResult{}, cerr
	}
	defer os.Remove(planPath)

	resFile, err := os.CreateTemp("", "puretune-result-*.json")
	if err != nil {
		return ExecResult{}, fmt.Errorf("create temp tune result: %w", err)
	}
	resPath := resFile.Name()
	_ = resFile.Close()
	defer os.Remove(resPath)

	args := fmt.Sprintf(`--tune-apply "%s" --result "%s"`, planPath, resPath)
	waitErr := platform.RunElevatedSelfWait(args, 45*time.Second)

	if errors.Is(waitErr, platform.ErrElevationCanceled) {
		return ExecResult{}, waitErr
	}

	rawRes, rerr := os.ReadFile(resPath)
	if rerr == nil && len(rawRes) > 0 {
		var parsed ExecResult
		if jerr := json.Unmarshal(rawRes, &parsed); jerr == nil {
			return parsed, nil
		}
	}
	if waitErr != nil {
		return ExecResult{}, waitErr
	}
	return ExecResult{}, errors.New("elevated helper finished without writing result payload")
}

// Catalog returns the registered optimization Catalog.
func (m *Manager) Catalog() *Catalog { return m.catalog }

// HasElevatedPermissions reports whether the current process already runs elevated.
func (m *Manager) HasElevatedPermissions() bool {
	if m == nil || m.isElevated == nil {
		return false
	}
	return m.isElevated()
}

// SnapshotCount returns how many registry value baselines are currently backed up.
func (m *Manager) SnapshotCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snap == nil {
		return 0
	}
	return m.snap.Count()
}

// PresetDesiredMap returns desired toggle states matching presetID in categoryID.
func (m *Manager) PresetDesiredMap(categoryID string, presetID PresetID) map[string]bool {
	return m.catalog.PresetDesiredMap(categoryID, presetID)
}

// ScanCategory inspects the live state of every tweak in categoryID (never requires elevation).
func (m *Manager) ScanCategory(categoryID string) []TweakStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.scanCategoryLocked(categoryID)
}

func (m *Manager) scanCategoryLocked(categoryID string) []TweakStatus {
	tweaks := m.catalog.Tweaks(categoryID)
	out := make([]TweakStatus, 0, len(tweaks))
	for _, t := range tweaks {
		out = append(out, m.inspectTweakLocked(t))
	}
	return out
}

func (m *Manager) inspectTweakLocked(t TweakSpec) TweakStatus {
	hasBackup := m.snap.HasTweakBackup(t)
	if len(t.Ops) == 0 {
		return TweakStatus{Spec: t, State: StateDefault, HasBackup: hasBackup}
	}
	matched := 0
	anyExisted := false
	var firstSummary string
	for i, op := range t.Ops {
		cur, err := m.store.ReadValue(op.Hive, op.KeyPath, op.ValueName)
		if err != nil {
			continue
		}
		if i == 0 {
			firstSummary = cur.FormatSummary()
		}
		if cur.Existed {
			anyExisted = true
		}
		if cur.EqualTarget(op) {
			matched++
		}
	}

	var state TweakState
	switch {
	case matched == len(t.Ops):
		state = StateApplied
	case matched > 0:
		state = StatePartial
	case anyExisted:
		state = StateExternal
	default:
		state = StateDefault
	}
	return TweakStatus{
		Spec:           t,
		State:          state,
		HasBackup:      hasBackup,
		CurrentSummary: firstSummary,
	}
}

// ApplySelection reconciles categoryID registry state to match desired[tweakID].
func (m *Manager) ApplySelection(categoryID string, desired map[string]bool) (ApplyReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	tweaks := m.catalog.Tweaks(categoryID)
	var ops []ExecOp
	hasRestore := false
	for _, t := range tweaks {
		want := desired[t.ID]
		st := m.inspectTweakLocked(t)
		if want {
			if st.State == StateApplied {
				continue
			}
			for _, regOp := range t.Ops {
				cur, err := m.store.ReadValue(regOp.Hive, regOp.KeyPath, regOp.ValueName)
				if err != nil {
					cur = RegValue{Existed: false}
				}
				if cur.EqualTarget(regOp) {
					continue
				}
				ops = append(ops, ExecOp{
					TweakID:   t.ID,
					Direction: ExecApply,
					Hive:      regOp.Hive,
					KeyPath:   regOp.KeyPath,
					ValueName: regOp.ValueName,
					Action:    regOp.Action,
					Value:     regOp.TargetValue(),
					Baseline:  cur,
				})
			}
			continue
		}

		// Disable / revert if currently applied, partial, or tracked in PureTune's snapshot.
		if st.State == StateApplied || st.State == StatePartial || st.HasBackup {
			hasRestore = true
			for _, regOp := range t.Ops {
				ops = append(ops, m.buildRestoreOpLocked(t.ID, regOp.Hive, regOp.KeyPath, regOp.ValueName))
			}
		}
	}

	return m.runOpsLocked(categoryID, ops, hasRestore)
}

// RestoreAll reverts every backed-up or currently applied tweak in categoryID back to baseline.
func (m *Manager) RestoreAll(categoryID string) (ApplyReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	tweaks := m.catalog.Tweaks(categoryID)
	tweakSet := make(map[string]TweakSpec, len(tweaks))
	seenKeys := make(map[string]struct{})
	var ops []ExecOp

	for _, t := range tweaks {
		tweakSet[t.ID] = t
		st := m.inspectTweakLocked(t)
		if st.State != StateApplied && st.State != StatePartial && !st.HasBackup {
			continue
		}
		for _, regOp := range t.Ops {
			sk := SnapshotKey(regOp.Hive, regOp.KeyPath, regOp.ValueName)
			if _, dup := seenKeys[sk]; dup {
				continue
			}
			seenKeys[sk] = struct{}{}
			ops = append(ops, m.buildRestoreOpLocked(t.ID, regOp.Hive, regOp.KeyPath, regOp.ValueName))
		}
	}

	// Include any orphan snapshot entries tagged for tweaks in this category.
	for _, ent := range m.snap.AllEntries() {
		if _, inCat := tweakSet[ent.TweakID]; !inCat {
			continue
		}
		if _, dup := seenKeys[ent.Key]; dup {
			continue
		}
		seenKeys[ent.Key] = struct{}{}
		ops = append(ops, execOpFromBaseline(ent.TweakID, ent.Hive, ent.KeyPath, ent.ValueName, ent.Baseline))
	}

	return m.runOpsLocked(categoryID, ops, true)
}

// RestoreTweak restores a single tweak rule from its recorded baseline snapshot.
func (m *Manager) RestoreTweak(tweakID string) (ApplyReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.catalog.Tweak(tweakID)
	if !ok {
		return ApplyReport{}, fmt.Errorf("puretune: unknown tweak %q", tweakID)
	}
	st := m.inspectTweakLocked(t)
	if !st.HasBackup && st.State != StateApplied && st.State != StatePartial {
		return ApplyReport{NoChanges: true}, nil
	}
	ops := make([]ExecOp, 0, len(t.Ops))
	for _, regOp := range t.Ops {
		ops = append(ops, m.buildRestoreOpLocked(t.ID, regOp.Hive, regOp.KeyPath, regOp.ValueName))
	}
	return m.runOpsLocked(t.CategoryID, ops, true)
}

func (m *Manager) buildRestoreOpLocked(tweakID string, hive RegHive, keyPath, valueName string) ExecOp {
	sk := SnapshotKey(hive, keyPath, valueName)
	if ent, ok := m.snap.Entry(sk); ok {
		return execOpFromBaseline(tweakID, hive, keyPath, valueName, ent.Baseline)
	}
	return ExecOp{
		TweakID:   tweakID,
		Direction: ExecRestore,
		Hive:      hive,
		KeyPath:   keyPath,
		ValueName: valueName,
		Action:    RegDelete,
	}
}

func execOpFromBaseline(tweakID string, hive RegHive, keyPath, valueName string, base RegValue) ExecOp {
	if base.Existed {
		cp := base
		if len(base.RawBytes) > 0 {
			cp.RawBytes = slices.Clone(base.RawBytes)
		}
		return ExecOp{
			TweakID:   tweakID,
			Direction: ExecRestore,
			Hive:      hive,
			KeyPath:   keyPath,
			ValueName: valueName,
			Action:    RegSet,
			Value:     cp,
		}
	}
	return ExecOp{
		TweakID:   tweakID,
		Direction: ExecRestore,
		Hive:      hive,
		KeyPath:   keyPath,
		ValueName: valueName,
		Action:    RegDelete,
	}
}

func (m *Manager) runOpsLocked(categoryID string, ops []ExecOp, includeCleanup bool) (ApplyReport, error) {
	if len(ops) == 0 {
		return ApplyReport{NoChanges: true}, nil
	}

	plan := ExecPlan{
		Version: execPlanVersion,
		Ops:     ops,
	}
	if includeCleanup && categoryID == CategoryEdge {
		plan.CleanupEmptyKeys = []ExecCleanupKey{{
			Hive:    HiveHKLM,
			KeyPath: EdgePolicyKeyPath,
		}}
	}

	needsHKLM := false
	for _, op := range plan.Ops {
		if normalizeHive(op.Hive) == HiveHKLM {
			needsHKLM = true
			break
		}
	}

	var execRes ExecResult
	usedElevation := false
	if needsHKLM && !m.isElevated() {
		usedElevation = true
		var rerr error
		execRes, rerr = m.elevatedRunner(plan)
		if rerr != nil {
			return ApplyReport{UsedElevation: true, Err: rerr}, rerr
		}
	} else {
		execRes = ExecutePlan(m.store, plan)
	}

	if execRes.FatalError != "" {
		err := errors.New(execRes.FatalError)
		return ApplyReport{UsedElevation: usedElevation, Err: err}, err
	}

	var report ApplyReport
	report.UsedElevation = usedElevation
	report.CleanupRemoved = append([]string(nil), execRes.CleanupRemoved...)

	appliedTweaks := make(map[string]struct{})
	restoredTweaks := make(map[string]struct{})
	var firstErrMsg string

	for i, op := range plan.Ops {
		var ok bool
		var errMsg string
		if i < len(execRes.Results) {
			ok = execRes.Results[i].Success
			errMsg = execRes.Results[i].Error
		} else {
			errMsg = i18n.S("执行结果缺失", "Missing operation result")
		}
		if !ok {
			report.FailedCount++
			if firstErrMsg == "" {
				firstErrMsg = errMsg
			}
			continue
		}
		switch op.Direction {
		case ExecApply:
			m.snap.RecordBaselineIfAbsent(op.TweakID, op.Hive, op.KeyPath, op.ValueName, op.Baseline)
			appliedTweaks[op.TweakID] = struct{}{}
		case ExecRestore:
			m.snap.Remove(op.SnapshotKey())
			restoredTweaks[op.TweakID] = struct{}{}
		}
	}

	report.AppliedCount = len(appliedTweaks)
	report.RestoredCount = len(restoredTweaks)
	report.NeedsEdgeRestart = categoryID == CategoryEdge && (report.AppliedCount > 0 || report.RestoredCount > 0)

	if saveErr := m.snap.Save(); saveErr != nil && firstErrMsg == "" {
		firstErrMsg = saveErr.Error()
	}
	if firstErrMsg != "" {
		report.Err = errors.New(firstErrMsg)
		return report, report.Err
	}
	return report, nil
}
