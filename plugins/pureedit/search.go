package pureedit

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// SearchOptions configures Find in Open Tabs / Find in Folder.
type SearchOptions struct {
	Query         string
	Folder        string
	GlobFilter    string // semicolon- or comma-separated globs, e.g. "*.go;*.md"
	Scope         string // "tabs" | "folder"
	CaseSensitive bool
	WholeWord     bool
	Regex         bool
	MaxMatches    int
}

// SearchMatch identifies a single hit in a tab or file.
type SearchMatch struct {
	TabID       string
	Path        string
	DisplayName string
	Line        int // 0-based
	Col         int // byte offset within line
	EndCol      int
	LineText    string
}

// TabSearchInput supplies open tab text snapshots for scope="tabs".
type TabSearchInput struct {
	ID    string
	Path  string
	Title string
	Text  string
}

// SearchMatcher compiles search options once for fast scanning.
type SearchMatcher struct {
	re *regexp.Regexp
}

func compileSearchMatcher(opts SearchOptions) (*SearchMatcher, error) {
	if opts.Query == "" {
		return nil, nil
	}
	pat := opts.Query
	if !opts.Regex {
		pat = regexp.QuoteMeta(pat)
	}
	if opts.WholeWord {
		pat = `\b(?:` + pat + `)\b`
	}
	if !opts.CaseSensitive {
		pat = `(?i)` + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, err
	}
	return &SearchMatcher{re: re}, nil
}

// SearchTabs searches across open tab snapshots.
func SearchTabs(ctx context.Context, tabs []TabSearchInput, opts SearchOptions) ([]SearchMatch, error) {
	m, err := compileSearchMatcher(opts)
	if err != nil || m == nil {
		return nil, err
	}
	limit := opts.MaxMatches
	if limit <= 0 {
		limit = 2000
	}
	var out []SearchMatch
	for _, t := range tabs {
		if ctx.Err() != nil {
			break
		}
		out = appendTextMatches(out, m, t.ID, t.Path, t.Title, t.Text, opts.WholeWord, limit)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

var skipSearchDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	".cache":       true,
}

// SearchFolder walks opts.Folder and collects matches across text files.
func SearchFolder(ctx context.Context, opts SearchOptions) ([]SearchMatch, error) {
	m, err := compileSearchMatcher(opts)
	if err != nil || m == nil {
		return nil, err
	}
	root := strings.TrimSpace(opts.Folder)
	if root == "" {
		return nil, nil
	}
	limit := opts.MaxMatches
	if limit <= 0 {
		limit = 2000
	}
	globs := parseGlobFilters(opts.GlobFilter)
	const maxFileBytes = 10 * 1024 * 1024

	var out []SearchMatch
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil || len(out) >= limit {
			return fs.SkipAll
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && skipSearchDirs[strings.ToLower(name)] {
				return fs.SkipDir
			}
			return nil
		}
		if len(globs) > 0 && !matchesAnyGlob(name, globs) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxFileBytes || info.Size() == 0 {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		text, _, isBinary, err := DetectAndDecode(raw)
		if err != nil || isBinary {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		display := rel
		if rerr != nil || display == "" {
			display = name
		}
		out = appendTextMatches(out, m, "", p, display, text, opts.WholeWord, limit)
		if len(out) >= limit {
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && walkErr != fs.SkipAll {
		return out, walkErr
	}
	return out, nil
}

func appendTextMatches(out []SearchMatch, m *SearchMatcher, tabID, filePath, display, text string, wholeWord bool, limit int) []SearchMatch {
	lines := strings.Split(text, "\n")
	for lineIdx, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		if line == "" {
			continue
		}
		locs := m.re.FindAllStringIndex(line, -1)
		for _, loc := range locs {
			if wholeWord && !isWordBoundary(line, loc[0], loc[1]) {
				continue
			}
			snippet := line
			if len(snippet) > 220 {
				snippet = snippet[:220] + "…"
			}
			out = append(out, SearchMatch{
				TabID:       tabID,
				Path:        filePath,
				DisplayName: display,
				Line:        lineIdx,
				Col:         loc[0],
				EndCol:      loc[1],
				LineText:    strings.TrimSpace(snippet),
			})
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func isWordBoundary(line string, start, end int) bool {
	if start > 0 && isWordRune(rune(line[start-1])) {
		return false
	}
	if end < len(line) && isWordRune(rune(line[end])) {
		return false
	}
	return true
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func parseGlobFilters(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ';' || r == ',' || r == ' '
	})
	var out []string
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func matchesAnyGlob(name string, globs []string) bool {
	low := strings.ToLower(name)
	for _, g := range globs {
		if ok, _ := path.Match(g, low); ok {
			return true
		}
	}
	return false
}
