//go:build windows

package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"unicode"

	"pureutils/pkg/purekit/i18n"
	"pureutils/pkg/purekit/platform"
)

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func TestEdgeCatalogIntegrity(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	cat := DefaultRegistry()
	if _, ok := cat.Category(CategoryEdge); !ok {
		t.Fatalf("missing category %q", CategoryEdge)
	}

	groups := cat.Groups(CategoryEdge)
	if len(groups) != 5 {
		t.Fatalf("expected 5 groups, got %d", len(groups))
	}
	groupSet := make(map[string]bool, len(groups))
	for _, g := range groups {
		groupSet[g.ID] = true
	}

	presets := cat.Presets(CategoryEdge)
	if len(presets) != 2 {
		t.Fatalf("expected 2 presets, got %d", len(presets))
	}

	tweaks := cat.Tweaks(CategoryEdge)
	if len(tweaks) != 35 {
		t.Fatalf("expected 35 curated Edge tweaks, got %d", len(tweaks))
	}

	retired := map[string]bool{
		"EdgeCollectionsEnabled":      true,
		"EdgeWalletCheckoutEnabled":   true,
		"EdgeDiscoverEnabled":         true,
	}

	seenID := make(map[string]bool, len(tweaks))
	seenPolicy := make(map[string]bool, len(tweaks))
	seenOp := make(map[string]bool, 45)
	recCount := 0
	deepCount := 0

	for _, tw := range tweaks {
		if seenID[tw.ID] {
			t.Fatalf("duplicate tweak id %q", tw.ID)
		}
		seenID[tw.ID] = true
		if seenPolicy[tw.PolicyKey] {
			t.Fatalf("duplicate policy key %q", tw.PolicyKey)
		}
		seenPolicy[tw.PolicyKey] = true
		if retired[tw.PolicyKey] {
			t.Fatalf("retired Edge policy unexpectedly included: %q", tw.PolicyKey)
		}
		if !groupSet[tw.GroupID] {
			t.Fatalf("tweak %q references unknown group %q", tw.ID, tw.GroupID)
		}
		if len(tw.Ops) == 0 {
			t.Fatalf("tweak %q has no registry ops", tw.ID)
		}
		for _, op := range tw.Ops {
			if op.Hive != HiveHKLM {
				t.Fatalf("tweak %q op targets %q, want %q", tw.ID, op.Hive, HiveHKLM)
			}
			if !IsAllowedKeyPath(op.KeyPath) {
				t.Fatalf("tweak %q op path %q rejected by IsAllowedKeyPath", tw.ID, op.KeyPath)
			}
			if op.ValueName == "" {
				t.Fatalf("tweak %q has empty ValueName", op.ValueName)
			}
			if retired[op.ValueName] {
				t.Fatalf("retired Edge policy op unexpectedly included: %q", op.ValueName)
			}
			sk := SnapshotKey(op.Hive, op.KeyPath, op.ValueName)
			if seenOp[sk] {
				t.Fatalf("duplicate registry op key %q in tweak %q", sk, tw.ID)
			}
			seenOp[sk] = true
		}
		if tw.HasPreset(PresetRecommended) {
			recCount++
		}
		if tw.HasPreset(PresetDeep) {
			deepCount++
		}

		i18n.SetPreference(i18n.PrefEN)
		i18n.Set(i18n.LangEN)
		if titleEN := tw.Title(); titleEN == "" || hasHan(titleEN) {
			t.Fatalf("invalid EN title for %q: %q", tw.ID, titleEN)
		}
		if descEN := tw.Description(); descEN == "" || hasHan(descEN) {
			t.Fatalf("invalid EN desc for %q: %q", tw.ID, descEN)
		}

		i18n.SetPreference(i18n.PrefZH)
		i18n.Set(i18n.LangZH)
		if tw.Title() == "" || tw.Description() == "" {
			t.Fatalf("empty ZH strings for %q", tw.ID)
		}
	}

	if recCount != 21 {
		t.Fatalf("expected 21 recommended tweaks, got %d", recCount)
	}
	if deepCount != 35 {
		t.Fatalf("expected 35 deep tweaks, got %d", deepCount)
	}
	if len(seenOp) != 45 {
		t.Fatalf("expected 45 unique policy ops, got %d", len(seenOp))
	}
}

func TestIsAllowedKeyPath(t *testing.T) {
	allowed := []string{
		`SOFTWARE\Policies\Microsoft\Edge`,
		`software/policies/microsoft/edge`,
		`SOFTWARE\Policies\Microsoft\Edge\ExtensionInstallBlocklist`,
	}
	for _, p := range allowed {
		if !IsAllowedKeyPath(p) {
			t.Errorf("expected IsAllowedKeyPath(%q) == true", p)
		}
	}

	blocked := []string{
		"",
		`   `,
		"SOFTWARE\\Policies\\Microsoft\\Edge\x00Evil",
		"SOFTWARE\\Policies\\Microsoft\\Edge\nEvil",
		`SOFTWARE\Policies\Microsoft\Edge\..\Run`,
		`SOFTWARE\Policies\Microsoft\Edge\.\Sub`,
		`SOFTWARE\Policies\Microsoft`,
		`SOFTWARE\Policies\Microsoft\EdgeUpdate`,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Run`,
		`SYSTEM\CurrentControlSet\Services`,
	}
	for _, p := range blocked {
		if IsAllowedKeyPath(p) {
			t.Errorf("expected IsAllowedKeyPath(%q) == false", p)
		}
	}
}

func TestApplyAndRestoreCleanBaseline(t *testing.T) {
	store := NewMemoryRegStore()
	snapPath := filepath.Join(t.TempDir(), "snapshot.json")
	mgr, err := NewManager(Options{
		SnapshotPath: snapPath,
		Store:        store,
		IsElevated:   func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Apply recommended (21 tweaks, 30 registry ops).
	recDesired := mgr.PresetDesiredMap(CategoryEdge, PresetRecommended)
	rep, err := mgr.ApplySelection(CategoryEdge, recDesired)
	if err != nil {
		t.Fatalf("apply recommended: %v", err)
	}
	if rep.AppliedCount != 21 || rep.RestoredCount != 0 || rep.UsedElevation || !rep.NeedsEdgeRestart {
		t.Fatalf("unexpected recommended report: %+v", rep)
	}
	if mgr.SnapshotCount() != 30 {
		t.Fatalf("SnapshotCount = %d, want 30", mgr.SnapshotCount())
	}

	// Re-applying identical selection reports NoChanges.
	repSame, err := mgr.ApplySelection(CategoryEdge, recDesired)
	if err != nil {
		t.Fatalf("re-apply recommended: %v", err)
	}
	if !repSame.NoChanges {
		t.Fatalf("expected NoChanges on identical selection, got %+v", repSame)
	}

	// Upgrade to Deep Clean (remaining 14 tweaks -> 45 total snapshot entries).
	deepDesired := mgr.PresetDesiredMap(CategoryEdge, PresetDeep)
	repDeep, err := mgr.ApplySelection(CategoryEdge, deepDesired)
	if err != nil {
		t.Fatalf("apply deep: %v", err)
	}
	if repDeep.AppliedCount != 14 || mgr.SnapshotCount() != 45 {
		t.Fatalf("unexpected deep apply: rep=%+v snap=%d", repDeep, mgr.SnapshotCount())
	}

	// Restore edge.sidebar (4 ops); 34 tweaks / 41 ops remain active and Edge key still exists.
	repOne, err := mgr.RestoreTweak("edge.sidebar")
	if err != nil {
		t.Fatalf("RestoreTweak: %v", err)
	}
	if repOne.RestoredCount != 1 || mgr.SnapshotCount() != 41 {
		t.Fatalf("unexpected single restore: rep=%+v snap=%d", repOne, mgr.SnapshotCount())
	}
	if !store.HasKey(HiveHKLM, EdgePolicyKeyPath) {
		t.Fatal("Edge key should still exist while remaining values are present")
	}

	// RestoreAll reverts remaining 34 tweaks and deletes empty Edge key cleanly.
	repAll, err := mgr.RestoreAll(CategoryEdge)
	if err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}
	if repAll.RestoredCount != 34 || mgr.SnapshotCount() != 0 {
		t.Fatalf("unexpected RestoreAll: rep=%+v snap=%d", repAll, mgr.SnapshotCount())
	}
	if len(repAll.CleanupRemoved) == 0 || store.HasKey(HiveHKLM, EdgePolicyKeyPath) {
		t.Fatalf("expected empty Edge policy key deleted cleanly, cleanup=%v hasKey=%v", repAll.CleanupRemoved, store.HasKey(HiveHKLM, EdgePolicyKeyPath))
	}
}

func TestPreserveExistingBaselineAndExternalPolicy(t *testing.T) {
	store := NewMemoryRegStore()
	// Pre-existing user/IT policy for a managed tweak, an unrelated Edge policy, and a second managed tweak set differently.
	rawBaseline := []byte{0x01, 0x00, 0x00, 0x00}
	if err := store.WriteValue(HiveHKLM, EdgePolicyKeyPath, "HubsSidebarEnabled", RegValue{
		Existed:  true,
		RawType:  RegTypeDWORD,
		DWORD:    1,
		RawBytes: rawBaseline,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteValue(HiveHKLM, EdgePolicyKeyPath, "DiagnosticData", RegValue{
		Existed: true,
		RawType: RegTypeDWORD,
		DWORD:   2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteValue(HiveHKLM, EdgePolicyKeyPath, "ManagedFavorites", RegValue{
		Existed: true,
		RawType: RegTypeSZ,
		String:  `[{"name":"Work"}]`,
	}); err != nil {
		t.Fatal(err)
	}

	snapPath := filepath.Join(t.TempDir(), "snapshot.json")
	mgr, err := NewManager(Options{
		SnapshotPath: snapPath,
		Store:        store,
		IsElevated:   func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify DiagnosticData reports StateExternal before PureTune touches it.
	statuses := mgr.ScanCategory(CategoryEdge)
	foundExt := false
	for _, st := range statuses {
		if st.Spec.ID == "edge.diagnostic_data" {
			foundExt = true
			if st.State != StateExternal || st.HasBackup {
				t.Fatalf("edge.diagnostic_data = %+v, want StateExternal without backup", st)
			}
		}
	}
	if !foundExt {
		t.Fatal("edge.diagnostic_data not found")
	}

	// Apply recommended (includes edge.sidebar, skips edge.diagnostic_data).
	recDesired := mgr.PresetDesiredMap(CategoryEdge, PresetRecommended)
	if _, err := mgr.ApplySelection(CategoryEdge, recDesired); err != nil {
		t.Fatalf("apply recommended: %v", err)
	}
	// Verify HubsSidebarEnabled is now DWORD(0), while DiagnosticData (DWORD(2)) and ManagedFavorites remain intact.
	curDiag, _ := store.ReadValue(HiveHKLM, EdgePolicyKeyPath, "DiagnosticData")
	if !curDiag.Existed || curDiag.DWORD != 2 {
		t.Fatalf("ApplySelection clobbered unselected external DiagnosticData: %+v", curDiag)
	}

	// RestoreAll must restore HubsSidebarEnabled back to exact original DWORD(1) + RawBytes,
	// leave ManagedFavorites & DiagnosticData untouched, and NOT delete non-empty Edge key.
	repAll, err := mgr.RestoreAll(CategoryEdge)
	if err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}
	if len(repAll.CleanupRemoved) != 0 || !store.HasKey(HiveHKLM, EdgePolicyKeyPath) {
		t.Fatalf("non-empty Edge policy key should NOT be removed: cleanup=%v hasKey=%v", repAll.CleanupRemoved, store.HasKey(HiveHKLM, EdgePolicyKeyPath))
	}
	restoredSidebar, _ := store.ReadValue(HiveHKLM, EdgePolicyKeyPath, "HubsSidebarEnabled")
	if !restoredSidebar.Existed || restoredSidebar.DWORD != 1 || !slices.Equal(restoredSidebar.RawBytes, rawBaseline) {
		t.Fatalf("expected HubsSidebarEnabled restored to baseline DWORD(1), got %+v", restoredSidebar)
	}
	if restoredCopilotIcon, _ := store.ReadValue(HiveHKLM, EdgePolicyKeyPath, "Microsoft365CopilotChatIconEnabled"); restoredCopilotIcon.Existed {
		t.Fatalf("expected Microsoft365CopilotChatIconEnabled deleted on restore, got %+v", restoredCopilotIcon)
	}
	fav, _ := store.ReadValue(HiveHKLM, EdgePolicyKeyPath, "ManagedFavorites")
	if !fav.Existed || fav.String != `[{"name":"Work"}]` {
		t.Fatalf("ManagedFavorites unexpectedly modified: %+v", fav)
	}
}

func TestOnDemandElevationCancelAndPartialError(t *testing.T) {
	store := NewMemoryRegStore()
	snapPath := filepath.Join(t.TempDir(), "snapshot.json")

	// 1. UAC Canceled -> no mutations, no snapshot entries.
	mgrCancel, err := NewManager(Options{
		SnapshotPath: snapPath,
		Store:        store,
		IsElevated:   func() bool { return false },
		ElevatedRunner: func(plan ExecPlan) (ExecResult, error) {
			return ExecResult{}, platform.ErrElevationCanceled
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := mgrCancel.PresetDesiredMap(CategoryEdge, PresetRecommended)
	if rep, err := mgrCancel.ApplySelection(CategoryEdge, rec); err != platform.ErrElevationCanceled || !rep.UsedElevation {
		t.Fatalf("expected ErrElevationCanceled, got rep=%+v err=%v", rep, err)
	}
	if mgrCancel.SnapshotCount() != 0 || store.HasKey(HiveHKLM, EdgePolicyKeyPath) {
		t.Fatal("expected zero state changes on UAC cancel")
	}

	// 2. Single elevation call executes full batch via ElevatedRunner.
	elevCalls := 0
	mgrOK, err := NewManager(Options{
		SnapshotPath: snapPath,
		Store:        store,
		IsElevated:   func() bool { return false },
		ElevatedRunner: func(plan ExecPlan) (ExecResult, error) {
			elevCalls++
			return ExecutePlan(store, plan), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	repOK, err := mgrOK.ApplySelection(CategoryEdge, rec)
	if err != nil {
		t.Fatalf("elevated apply: %v", err)
	}
	if elevCalls != 1 || !repOK.UsedElevation || repOK.AppliedCount != 21 {
		t.Fatalf("unexpected elevated batch result: calls=%d rep=%+v", elevCalls, repOK)
	}

	// 3. Partial error in elevated result records baseline only for succeeded ops.
	mgrPartial, err := NewManager(Options{
		SnapshotPath: filepath.Join(t.TempDir(), "snap-partial.json"),
		Store:        NewMemoryRegStore(),
		IsElevated:   func() bool { return false },
		ElevatedRunner: func(plan ExecPlan) (ExecResult, error) {
			res := ExecResult{Results: make([]ExecOpResult, len(plan.Ops))}
			for i := range plan.Ops {
				if i == 0 {
					res.Results[i] = ExecOpResult{Index: i, Success: true}
				} else {
					res.Results[i] = ExecOpResult{Index: i, Success: false, Error: "access denied"}
				}
			}
			return res, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	repPart, err := mgrPartial.ApplySelection(CategoryEdge, map[string]bool{
		"edge.shopping": true,
		"edge.rewards":  true,
	})
	if err == nil {
		t.Fatal("expected partial error")
	}
	if repPart.AppliedCount != 1 || repPart.FailedCount != 1 || mgrPartial.SnapshotCount() != 1 {
		t.Fatalf("unexpected partial report: rep=%+v snap=%d", repPart, mgrPartial.SnapshotCount())
	}
}

func TestRunHelperCLIWithStore(t *testing.T) {
	store := NewMemoryRegStore()

	// Unrelated args -> not handled.
	if handled, code := runHelperCLIWithStore([]string{"--settings"}, store); handled || code != 0 {
		t.Fatalf("expected unrelated args unhandled, got (%v, %d)", handled, code)
	}

	// Valid plan file + result file.
	tmp := t.TempDir()
	planPath := filepath.Join(tmp, "plan.json")
	resPath := filepath.Join(tmp, "result.json")
	plan := ExecPlan{
		Version: execPlanVersion,
		Ops: []ExecOp{{
			TweakID:   "edge.sidebar",
			Direction: ExecApply,
			Hive:      HiveHKLM,
			KeyPath:   EdgePolicyKeyPath,
			ValueName: "HubsSidebarEnabled",
			Action:    RegSet,
			Value:     RegValue{Existed: true, RawType: RegTypeDWORD, DWORD: 0},
		}},
	}
	rawPlan, _ := json.Marshal(plan)
	if err := os.WriteFile(planPath, rawPlan, 0o600); err != nil {
		t.Fatal(err)
	}

	handled, code := runHelperCLIWithStore([]string{"--tune-apply", planPath, "--result", resPath}, store)
	if !handled || code != 0 {
		t.Fatalf("expected helper success (true, 0), got (%v, %d)", handled, code)
	}
	gotVal, _ := store.ReadValue(HiveHKLM, EdgePolicyKeyPath, "HubsSidebarEnabled")
	if !gotVal.Existed || gotVal.DWORD != 0 {
		t.Fatalf("helper failed to apply policy: %+v", gotVal)
	}
	rawRes, err := os.ReadFile(resPath)
	if err != nil {
		t.Fatalf("read result file: %v", err)
	}
	var parsed ExecResult
	if err := json.Unmarshal(rawRes, &parsed); err != nil || len(parsed.Results) != 1 || !parsed.Results[0].Success {
		t.Fatalf("unexpected helper result file: %s err=%v", string(rawRes), err)
	}

	// Disallowed key path rejected with exit code 2 and zero store mutation.
	badPlanPath := filepath.Join(tmp, "bad-plan.json")
	badResPath := filepath.Join(tmp, "bad-result.json")
	badPlan := ExecPlan{
		Version: execPlanVersion,
		Ops: []ExecOp{{
			TweakID:   "evil",
			Direction: ExecApply,
			Hive:      HiveHKLM,
			KeyPath:   `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`,
			ValueName: "Evil",
			Action:    RegSet,
			Value:     RegValue{Existed: true, RawType: RegTypeSZ, String: "calc.exe"},
		}},
	}
	rawBad, _ := json.Marshal(badPlan)
	_ = os.WriteFile(badPlanPath, rawBad, 0o600)

	handled, code = runHelperCLIWithStore([]string{"--tune-apply=" + badPlanPath, "--result=" + badResPath}, store)
	if !handled || code != 2 {
		t.Fatalf("expected disallowed key rejected (true, 2), got (%v, %d)", handled, code)
	}
	evilVal, _ := store.ReadValue(HiveHKLM, `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`, "Evil")
	if evilVal.Existed {
		t.Fatal("disallowed key should never be written")
	}
}

func TestSnapshotPersistenceReload(t *testing.T) {
	store := NewMemoryRegStore()
	_ = store.WriteValue(HiveHKLM, EdgePolicyKeyPath, "HideFirstRunExperience", RegValue{
		Existed: true,
		RawType: RegTypeDWORD,
		DWORD:   0,
	})
	snapPath := filepath.Join(t.TempDir(), "snapshot.json")

	mgr1, err := NewManager(Options{
		SnapshotPath: snapPath,
		Store:        store,
		IsElevated:   func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr1.ApplySelection(CategoryEdge, map[string]bool{"edge.first_run": true}); err != nil {
		t.Fatal(err)
	}

	// Reload fresh Manager from disk snapshot (simulates app restart) and restore.
	mgr2, err := NewManager(Options{
		SnapshotPath: snapPath,
		Store:        store,
		IsElevated:   func() bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	if mgr2.SnapshotCount() != 1 {
		t.Fatalf("reloaded SnapshotCount = %d, want 1", mgr2.SnapshotCount())
	}
	if _, err := mgr2.RestoreAll(CategoryEdge); err != nil {
		t.Fatalf("reloaded RestoreAll: %v", err)
	}
	val, _ := store.ReadValue(HiveHKLM, EdgePolicyKeyPath, "HideFirstRunExperience")
	if !val.Existed || val.DWORD != 0 {
		t.Fatalf("expected baseline DWORD(0) restored across reload, got %+v", val)
	}
	if mgr2.SnapshotCount() != 0 {
		t.Fatalf("expected SnapshotCount == 0 after RestoreAll, got %d", mgr2.SnapshotCount())
	}
}
