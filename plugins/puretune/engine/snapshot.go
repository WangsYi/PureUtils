package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const currentSnapshotVersion = 1

// SnapshotStore tracks pre-PureTune registry baselines atomically on disk.
type SnapshotStore struct {
	path string
	mu   sync.Mutex
	file SnapshotFile
}

// SnapshotKey produces a canonical case-normalized key for one registry value.
func SnapshotKey(hive RegHive, keyPath, valueName string) string {
	return strings.ToUpper(string(normalizeHive(hive))) + `\` +
		strings.ToLower(normalizeKeyPath(keyPath)) + `\` +
		strings.ToLower(strings.TrimSpace(valueName))
}

// LoadSnapshotStore loads an existing snapshot.json or initializes an empty in-memory store.
func LoadSnapshotStore(path string) (*SnapshotStore, error) {
	st := &SnapshotStore{
		path: path,
		file: SnapshotFile{
			Version: currentSnapshotVersion,
			Entries: make(map[string]SnapshotEntry),
		},
	}
	if strings.TrimSpace(path) == "" {
		return st, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	var loaded SnapshotFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return st, fmt.Errorf("puretune: parse snapshot %s: %w", path, err)
	}
	if loaded.Entries == nil {
		loaded.Entries = make(map[string]SnapshotEntry)
	}
	if loaded.Version <= 0 {
		loaded.Version = currentSnapshotVersion
	}
	st.file = loaded
	return st, nil
}

// RecordBaselineIfAbsent captures baseline once for a registry value before PureTune modifies it.
// An existing entry is never overwritten so subsequent re-applies preserve the true original state.
func (s *SnapshotStore) RecordBaselineIfAbsent(tweakID string, hive RegHive, keyPath, valueName string, baseline RegValue) {
	key := SnapshotKey(hive, keyPath, valueName)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file.Entries == nil {
		s.file.Entries = make(map[string]SnapshotEntry)
	}
	if _, exists := s.file.Entries[key]; exists {
		return
	}
	cp := baseline
	if len(baseline.RawBytes) > 0 {
		cp.RawBytes = slices.Clone(baseline.RawBytes)
	}
	s.file.Entries[key] = SnapshotEntry{
		Key:        key,
		TweakID:    tweakID,
		Hive:       normalizeHive(hive),
		KeyPath:    normalizeKeyPath(keyPath),
		ValueName:  strings.TrimSpace(valueName),
		Baseline:   cp,
		RecordedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// Entry looks up a saved baseline entry by canonical key.
func (s *SnapshotStore) Entry(key string) (SnapshotEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ent, ok := s.file.Entries[key]
	if ok && len(ent.Baseline.RawBytes) > 0 {
		ent.Baseline.RawBytes = slices.Clone(ent.Baseline.RawBytes)
	}
	return ent, ok
}

// HasTweakBackup reports whether any op belonging to tweak has a recorded baseline entry.
func (s *SnapshotStore) HasTweakBackup(tweak TweakSpec) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, op := range tweak.Ops {
		if _, ok := s.file.Entries[SnapshotKey(op.Hive, op.KeyPath, op.ValueName)]; ok {
			return true
		}
	}
	return false
}

// Remove deletes a canonical baseline entry after a successful restore.
func (s *SnapshotStore) Remove(key string) {
	s.mu.Lock()
	delete(s.file.Entries, key)
	s.mu.Unlock()
}

// Count returns the total number of backed-up registry value baselines.
func (s *SnapshotStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.file.Entries)
}

// AllEntries returns a copy of all saved baseline entries.
func (s *SnapshotStore) AllEntries() []SnapshotEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SnapshotEntry, 0, len(s.file.Entries))
	for _, ent := range s.file.Entries {
		if len(ent.Baseline.RawBytes) > 0 {
			ent.Baseline.RawBytes = slices.Clone(ent.Baseline.RawBytes)
		}
		out = append(out, ent)
	}
	return out
}

// Save writes snapshot.json atomically to disk.
func (s *SnapshotStore) Save() error {
	if strings.TrimSpace(s.path) == "" {
		return nil
	}
	s.mu.Lock()
	snap := SnapshotFile{
		Version: currentSnapshotVersion,
		Entries: make(map[string]SnapshotEntry, len(s.file.Entries)),
	}
	for k, v := range s.file.Entries {
		snap.Entries[k] = v
	}
	s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
