package engine

import (
	"slices"
	"strings"
	"sync"
)

// RegStore abstracts Windows registry reads, writes, value deletions, and empty-key cleanup
// so unit, UI, and executor tests never mutate the host OS registry.
type RegStore interface {
	ReadValue(hive RegHive, keyPath, valueName string) (RegValue, error)
	WriteValue(hive RegHive, keyPath, valueName string, val RegValue) error
	DeleteValue(hive RegHive, keyPath, valueName string) error
	DeleteKeyIfEmpty(hive RegHive, keyPath string) (bool, error)
}

// MemoryRegStore is a thread-safe in-memory RegStore implementation for isolated tests.
type MemoryRegStore struct {
	mu   sync.RWMutex
	keys map[string]struct{}
	vals map[string]map[string]RegValue
}

// NewMemoryRegStore initializes an empty in-memory RegStore.
func NewMemoryRegStore() *MemoryRegStore {
	return &MemoryRegStore{
		keys: make(map[string]struct{}),
		vals: make(map[string]map[string]RegValue),
	}
}

func memKeyID(hive RegHive, keyPath string) string {
	return string(normalizeHive(hive)) + `\` + strings.ToLower(normalizeKeyPath(keyPath))
}

func memValID(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// SeedKey explicitly creates keyPath without any values inside MemoryRegStore.
func (m *MemoryRegStore) SeedKey(hive RegHive, keyPath string) {
	id := memKeyID(hive, keyPath)
	m.mu.Lock()
	m.ensureKeyLocked(hive, keyPath, id)
	m.mu.Unlock()
}

// HasKey reports whether keyPath currently exists inside MemoryRegStore.
func (m *MemoryRegStore) HasKey(hive RegHive, keyPath string) bool {
	id := memKeyID(hive, keyPath)
	m.mu.RLock()
	_, ok := m.keys[id]
	m.mu.RUnlock()
	return ok
}

func (m *MemoryRegStore) ensureKeyLocked(hive RegHive, keyPath, leafID string) {
	parts := strings.Split(strings.ToLower(normalizeKeyPath(keyPath)), `\`)
	cur := string(normalizeHive(hive))
	for _, p := range parts {
		if p == "" {
			continue
		}
		cur += `\` + p
		m.keys[cur] = struct{}{}
	}
	m.keys[leafID] = struct{}{}
	if m.vals[leafID] == nil {
		m.vals[leafID] = make(map[string]RegValue)
	}
}

func (m *MemoryRegStore) ReadValue(hive RegHive, keyPath, valueName string) (RegValue, error) {
	id := memKeyID(hive, keyPath)
	vn := memValID(valueName)
	m.mu.RLock()
	defer m.mu.RUnlock()
	vm, ok := m.vals[id]
	if !ok {
		return RegValue{Existed: false}, nil
	}
	v, ok := vm[vn]
	if !ok {
		return RegValue{Existed: false}, nil
	}
	cp := v
	if len(v.RawBytes) > 0 {
		cp.RawBytes = slices.Clone(v.RawBytes)
	}
	return cp, nil
}

func (m *MemoryRegStore) WriteValue(hive RegHive, keyPath, valueName string, val RegValue) error {
	id := memKeyID(hive, keyPath)
	vn := memValID(valueName)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureKeyLocked(hive, keyPath, id)
	cp := val
	cp.Existed = true
	if cp.RawType == RegTypeNone {
		if cp.String != "" {
			cp.RawType = RegTypeSZ
		} else {
			cp.RawType = RegTypeDWORD
		}
	}
	if len(val.RawBytes) > 0 {
		cp.RawBytes = slices.Clone(val.RawBytes)
	}
	m.vals[id][vn] = cp
	return nil
}

func (m *MemoryRegStore) DeleteValue(hive RegHive, keyPath, valueName string) error {
	id := memKeyID(hive, keyPath)
	vn := memValID(valueName)
	m.mu.Lock()
	defer m.mu.Unlock()
	if vm, ok := m.vals[id]; ok {
		delete(vm, vn)
	}
	return nil
}

func (m *MemoryRegStore) DeleteKeyIfEmpty(hive RegHive, keyPath string) (bool, error) {
	id := memKeyID(hive, keyPath)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.keys[id]; !exists {
		return false, nil
	}
	if vm := m.vals[id]; len(vm) > 0 {
		return false, nil
	}
	prefix := id + `\`
	for k := range m.keys {
		if strings.HasPrefix(k, prefix) {
			return false, nil
		}
	}
	delete(m.keys, id)
	delete(m.vals, id)
	return true, nil
}
