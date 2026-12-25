//go:build windows

package purefind

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/i18n"
	"pureutils/plugins/purefind/engine"
)

func TestSearchViewColumnSortingAndEverythingToggles(t *testing.T) {
	prevPref := i18n.Preference()
	prevLang := i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()
	i18n.SetPreference(i18n.PrefEN)
	i18n.Set(i18n.LangEN)

	h := newTestFindHost(t)
	p := newSeededTestPlugin(t, h)
	p.OpenSearch("")
	v := p.view

	tt := ui.NewTester(v.view, defaultSearchWinW, defaultSearchWinH)
	tt.Frame()

	// Click Name column header: asc -> desc.
	if err := tt.Click("Name"); err != nil {
		t.Fatalf("click Name column: %v", err)
	}
	tt.Frame()
	if v.sortBy != engine.SortName || v.sortDesc {
		t.Fatalf("after 1st Name click: sortBy=%v sortDesc=%v", v.sortBy, v.sortDesc)
	}
	if err := tt.Click("Name"); err != nil {
		t.Fatalf("click Name column 2nd time: %v", err)
	}
	tt.Frame()
	if v.sortBy != engine.SortName || !v.sortDesc {
		t.Fatalf("after 2nd Name click: sortBy=%v sortDesc=%v", v.sortBy, v.sortDesc)
	}

	// Click Ext, Size (defaults desc), Modified (defaults desc), Path, and back to Relevance.
	for _, tc := range []struct {
		col      string
		wantBy   engine.SortField
		wantDesc bool
	}{
		{"Ext", engine.SortExt, false},
		{"Size", engine.SortSize, true},
		{"Modified", engine.SortModTime, true},
		{"Path", engine.SortPath, false},
	} {
		if err := tt.Click(tc.col); err != nil {
			t.Fatalf("click %s column: %v", tc.col, err)
		}
		tt.Frame()
		if v.sortBy != tc.wantBy || v.sortDesc != tc.wantDesc {
			t.Fatalf("after %s click: sortBy=%v sortDesc=%v, want (%v, %v)", tc.col, v.sortBy, v.sortDesc, tc.wantBy, tc.wantDesc)
		}
	}
	if err := tt.Click("Relevance"); err != nil {
		t.Fatalf("click Relevance: %v", err)
	}
	tt.Frame()
	if v.sortBy != engine.SortRelevance {
		t.Fatalf("expected SortRelevance, got %v", v.sortBy)
	}

	// Toggle Match Case, Match Whole Word, Match Path, and Regex buttons.
	for _, lbl := range []string{"Match Case", "Match Whole Word", "Match Path", "Regex"} {
		if err := tt.Click(lbl); err != nil {
			t.Fatalf("click %s toggle: %v", lbl, err)
		}
		tt.Frame()
	}
	if !v.matchCase || !v.matchWholeWord || !v.matchPath || !v.useRegex {
		t.Fatalf("toggles not enabled: case=%v word=%v path=%v regex=%v", v.matchCase, v.matchWholeWord, v.matchPath, v.useRegex)
	}

	// Invalid regex displays QueryError cleanly in footer.
	v.query = "[bad-regex"
	v.scheduleSearch(true)
	tt.Frame()
	if v.queryErr == "" {
		t.Fatal("expected QueryError for invalid regex")
	}
}
