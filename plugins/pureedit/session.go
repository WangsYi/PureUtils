package pureedit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MarkdownMode selects how Markdown documents are viewed and edited.
type MarkdownMode string

const (
	MDModeSource  MarkdownMode = "source"
	MDModeSplit   MarkdownMode = "split"
	MDModePreview MarkdownMode = "preview"
	MDModeFocus   MarkdownMode = "focus"
)

// NormalizeMDMode returns a valid MarkdownMode, defaulting to MDModeSplit.
func NormalizeMDMode(s string) MarkdownMode {
	switch MarkdownMode(strings.ToLower(strings.TrimSpace(s))) {
	case MDModeSource, MDModeSplit, MDModePreview, MDModeFocus:
		return MarkdownMode(strings.ToLower(strings.TrimSpace(s)))
	default:
		return MDModeSplit
	}
}

// SessionTab stores metadata for one open tab persisted across restarts.
type SessionTab struct {
	ID           string       `json:"id"`
	Path         string       `json:"path,omitempty"`
	Title        string       `json:"title"`
	DraftFile    string       `json:"draftFile,omitempty"`
	Encoding     Encoding     `json:"encoding"`
	EOL          string       `json:"eol"`
	LanguageName string       `json:"language,omitempty"`
	MDMode       MarkdownMode `json:"mdMode,omitempty"`
	ReadOnly     bool         `json:"readOnly,omitempty"`
	Bookmarks    []int        `json:"bookmarks,omitempty"`
	CursorLine   int          `json:"cursorLine,omitempty"`
	CursorCol    int          `json:"cursorCol,omitempty"`
	Dirty        bool         `json:"dirty,omitempty"`
}

// SessionData captures the full editor tab session.
type SessionData struct {
	ActiveTabID string       `json:"activeTabId,omitempty"`
	Tabs        []SessionTab `json:"tabs,omitempty"`
}

// SessionStore handles atomic persistence of open tabs and unsaved scratchpad drafts.
type SessionStore struct {
	baseDir string
}

// NewSessionStore creates a SessionStore rooted at pluginDir.
func NewSessionStore(pluginDir string) *SessionStore {
	return &SessionStore{baseDir: pluginDir}
}

func (s *SessionStore) sessionPath() string {
	return filepath.Join(s.baseDir, "session.json")
}

func (s *SessionStore) draftsDir() string {
	return filepath.Join(s.baseDir, "drafts")
}

// Load reads session.json; missing or corrupt files return an empty session cleanly.
func (s *SessionStore) Load() SessionData {
	if s == nil || s.baseDir == "" {
		return SessionData{}
	}
	data, err := os.ReadFile(s.sessionPath())
	if err != nil {
		return SessionData{}
	}
	var out SessionData
	if err := json.Unmarshal(data, &out); err != nil {
		return SessionData{}
	}
	return out
}

// ReadDraft reads a persisted draft text file for a tab.
func (s *SessionStore) ReadDraft(draftFile string) (string, error) {
	if s == nil || s.baseDir == "" || strings.TrimSpace(draftFile) == "" {
		return "", os.ErrNotExist
	}
	data, err := os.ReadFile(filepath.Join(s.draftsDir(), filepath.Base(draftFile)))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// WriteDraft writes a tab's unsaved content atomically under drafts/.
func (s *SessionStore) WriteDraft(tabID, text string) (string, error) {
	if s == nil || s.baseDir == "" {
		return "", nil
	}
	dir := s.draftsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := sanitizeDraftName(tabID) + ".txt"
	target := filepath.Join(dir, name)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("pureedit: save draft: %w", err)
	}
	return name, nil
}

// Save atomically persists session.json and removes orphaned files in drafts/.
func (s *SessionStore) Save(data SessionData) error {
	if s == nil || s.baseDir == "" {
		return nil
	}
	if err := os.MkdirAll(s.baseDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	target := s.sessionPath()
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("pureedit: save session: %w", err)
	}
	s.pruneDrafts(data)
	return nil
}

func (s *SessionStore) pruneDrafts(data SessionData) {
	dir := s.draftsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keep := make(map[string]bool, len(data.Tabs))
	for _, t := range data.Tabs {
		if t.DraftFile != "" {
			keep[strings.ToLower(filepath.Base(t.DraftFile))] = true
		}
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		if !keep[strings.ToLower(ent.Name())] {
			_ = os.Remove(filepath.Join(dir, ent.Name()))
		}
	}
}

func sanitizeDraftName(id string) string {
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return "draft"
	}
	return b.String()
}

// ClosedTabSnapshot stores enough info to reopen a closed tab with Ctrl+Shift+T.
type ClosedTabSnapshot struct {
	Path         string
	Title        string
	Text         string
	Encoding     Encoding
	EOL          string
	LanguageName string
	MDMode       MarkdownMode
	Bookmarks    []int
	CursorLine   int
	CursorCol    int
	Dirty        bool
}
