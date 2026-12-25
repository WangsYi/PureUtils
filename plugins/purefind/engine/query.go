package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type termOp uint8

const (
	termNameSub termOp = iota
	termNameGlob
	termNameRegex
	termPathSub
	termPathGlob
	termPathRegex
)

// QueryOptions controls Everything-compatible matching modifiers for a query.
type QueryOptions struct {
	MatchCase      bool
	MatchWholeWord bool
	MatchPath      bool
	UseRegex       bool
}

type queryTerm struct {
	op         termOp
	value      string
	re         *regexp.Regexp
	matchCase  bool
	wholeWord  bool
}

type queryClause struct {
	alts []queryTerm // OR alternatives; all clauses are ANDed together
}

type intRangeFilter struct {
	min    int64
	max    int64
	hasMin bool
	hasMax bool
	neg    bool
}

func (f intRangeFilter) matches(v int64) bool {
	ok := true
	if f.hasMin && v < f.min {
		ok = false
	}
	if f.hasMax && v > f.max {
		ok = false
	}
	if f.neg {
		return !ok
	}
	return ok
}

type timeRangeFilter struct {
	after    time.Time
	before   time.Time
	hasAfter bool
	hasBefore bool
	neg      bool
}

func (f timeRangeFilter) matches(t time.Time) bool {
	if t.IsZero() {
		return f.neg
	}
	ok := true
	if f.hasAfter && t.Before(f.after) {
		ok = false
	}
	if f.hasBefore && !t.Before(f.before) {
		ok = false
	}
	if f.neg {
		return !ok
	}
	return ok
}

// ParsedQuery captures tokenized Everything-style filters and positive/negative terms.
type ParsedQuery struct {
	Raw          string
	Clauses      []queryClause
	Negatives    []queryTerm
	Exts         map[string]struct{}
	SizeFilters  []intRangeFilter
	DateFilters  []timeRangeFilter
	LenFilters   []intRangeFilter
	WantFolders  bool
	WantFiles    bool
	NeedFullPath bool
	NeedRawCase  bool
	HasFilter    bool
	Err          string
}

// NeedsMeta reports whether the query requires on-disk Size or ModTime metadata.
func (pq *ParsedQuery) NeedsMeta() bool {
	return len(pq.SizeFilters) > 0 || len(pq.DateFilters) > 0
}

// ParseQuery parses Everything-like search syntax with default options.
func ParseQuery(raw string) ParsedQuery {
	return ParseQueryWithOptions(raw, QueryOptions{})
}

// ParseQueryWithOptions parses Everything-like search syntax (`ext:`, `folder:`, `dir:`, `file:`,
// `path:`, `size:`, `dm:`, `len:`, `case:`, `ww:`, `regex:`, `|`, `!exclude`, quotes, wildcards).
func ParseQueryWithOptions(raw string, opts QueryOptions) ParsedQuery {
	pq := ParsedQuery{Raw: strings.TrimSpace(raw)}
	if pq.Raw == "" {
		return pq
	}

	// Whole-query regex mode matches directly as one regex clause.
	if opts.UseRegex {
		pat := pq.Raw
		if !opts.MatchCase {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			pq.Err = fmt.Sprintf("regex: %v", err)
			return pq
		}
		op := termNameRegex
		if opts.MatchPath {
			op = termPathRegex
			pq.NeedFullPath = true
		}
		if opts.MatchCase {
			pq.NeedRawCase = true
		}
		pq.Clauses = append(pq.Clauses, queryClause{
			alts: []queryTerm{{op: op, value: pq.Raw, re: re, matchCase: opts.MatchCase}},
		})
		pq.HasFilter = true
		return pq
	}

	rawFields := splitQueryArgs(pq.Raw)
	// Join spaced OR tokens (`foo | bar` -> `foo|bar`) cleanly.
	fields := mergeSpacedOrTokens(rawFields)
	now := time.Now()

	for _, rawTok := range fields {
		tok := strings.TrimSpace(rawTok)
		if tok == "" || tok == "|" {
			continue
		}
		neg := false
		if strings.HasPrefix(tok, "!") && len(tok) > 1 {
			neg = true
			tok = tok[1:]
		}
		lower := strings.ToLower(strings.TrimSpace(tok))
		if lower == "" {
			continue
		}

		// ext:pdf;docx or ext:png,jpg
		if strings.HasPrefix(lower, "ext:") {
			rawExts := strings.TrimPrefix(lower, "ext:")
			if rawExts != "" {
				if !neg && pq.Exts == nil {
					pq.Exts = make(map[string]struct{})
				}
				for _, part := range strings.FieldsFunc(rawExts, func(r rune) bool { return r == ';' || r == ',' || r == '|' }) {
					e := strings.TrimPrefix(strings.TrimSpace(part), ".")
					if e != "" {
						if neg {
							addSingleTerm(&pq, true, "*."+e, false, false, false, false)
						} else {
							pq.Exts["."+e] = struct{}{}
							pq.HasFilter = true
						}
					}
				}
			}
			continue
		}

		if lower == "folder:" || lower == "dir:" {
			if !neg {
				pq.WantFolders = true
			} else {
				pq.WantFiles = true
			}
			pq.HasFilter = true
			continue
		}
		if strings.HasPrefix(lower, "folder:") || strings.HasPrefix(lower, "dir:") {
			prefixLen := len("folder:")
			if strings.HasPrefix(lower, "dir:") {
				prefixLen = len("dir:")
			}
			val := tok[prefixLen:]
			if !neg {
				pq.WantFolders = true
				pq.HasFilter = true
			}
			addClauseOrNeg(&pq, neg, val, opts.MatchPath, opts.MatchCase, opts.MatchWholeWord)
			continue
		}

		if lower == "file:" {
			if !neg {
				pq.WantFiles = true
			} else {
				pq.WantFolders = true
			}
			pq.HasFilter = true
			continue
		}
		if strings.HasPrefix(lower, "file:") {
			val := tok[len("file:"):]
			if !neg {
				pq.WantFiles = true
				pq.HasFilter = true
			}
			addClauseOrNeg(&pq, neg, val, opts.MatchPath, opts.MatchCase, opts.MatchWholeWord)
			continue
		}

		if lower == "empty:" {
			pq.SizeFilters = append(pq.SizeFilters, intRangeFilter{min: 0, max: 0, hasMin: true, hasMax: true, neg: neg})
			pq.HasFilter = true
			continue
		}

		if strings.HasPrefix(lower, "size:") {
			expr := strings.TrimSpace(lower[len("size:"):])
			if sf, ok := parseSizeFilter(expr, neg); ok {
				pq.SizeFilters = append(pq.SizeFilters, sf)
				pq.HasFilter = true
			}
			continue
		}

		if strings.HasPrefix(lower, "dm:") || strings.HasPrefix(lower, "datemodified:") {
			prefixLen := len("dm:")
			if strings.HasPrefix(lower, "datemodified:") {
				prefixLen = len("datemodified:")
			}
			expr := strings.TrimSpace(lower[prefixLen:])
			if df, ok := parseDateFilter(expr, now, neg); ok {
				pq.DateFilters = append(pq.DateFilters, df)
				pq.HasFilter = true
			}
			continue
		}

		if strings.HasPrefix(lower, "len:") {
			expr := strings.TrimSpace(lower[len("len:"):])
			if lf, ok := parseIntRange(expr, neg, 1); ok {
				pq.LenFilters = append(pq.LenFilters, lf)
				pq.HasFilter = true
			}
			continue
		}

		if strings.HasPrefix(lower, "regex:") {
			val := tok[len("regex:"):]
			if val != "" {
				addSingleTerm(&pq, neg, val, opts.MatchPath, opts.MatchCase, false, true)
			}
			continue
		}

		if strings.HasPrefix(lower, "case:") {
			val := tok[len("case:"):]
			addClauseOrNeg(&pq, neg, val, opts.MatchPath, true, opts.MatchWholeWord)
			continue
		}
		if strings.HasPrefix(lower, "nocase:") {
			val := tok[len("nocase:"):]
			addClauseOrNeg(&pq, neg, val, opts.MatchPath, false, opts.MatchWholeWord)
			continue
		}
		if strings.HasPrefix(lower, "ww:") || strings.HasPrefix(lower, "wholeword:") {
			prefixLen := len("ww:")
			if strings.HasPrefix(lower, "wholeword:") {
				prefixLen = len("wholeword:")
			}
			val := tok[prefixLen:]
			addClauseOrNeg(&pq, neg, val, opts.MatchPath, opts.MatchCase, true)
			continue
		}

		if strings.HasPrefix(lower, "path:") {
			val := strings.ReplaceAll(tok[len("path:"):], "/", `\`)
			addClauseOrNeg(&pq, neg, val, true, opts.MatchCase, opts.MatchWholeWord)
			continue
		}

		addClauseOrNeg(&pq, neg, tok, opts.MatchPath, opts.MatchCase, opts.MatchWholeWord)
	}
	return pq
}

func mergeSpacedOrTokens(tokens []string) []string {
	if len(tokens) < 3 {
		return tokens
	}
	out := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		if tokens[i] == "|" && len(out) > 0 && i+1 < len(tokens) {
			out[len(out)-1] = out[len(out)-1] + "|" + tokens[i+1]
			i++
			continue
		}
		out = append(out, tokens[i])
	}
	return out
}

func buildTerm(pq *ParsedQuery, rawVal string, forcePath, matchCase, wholeWord, isRegex bool) (queryTerm, bool) {
	val := strings.TrimSpace(rawVal)
	if val == "" {
		return queryTerm{}, false
	}
	if isRegex {
		pat := val
		if !matchCase {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			if pq.Err == "" {
				pq.Err = fmt.Sprintf("regex: %v", err)
			}
			return queryTerm{}, false
		}
		op := termNameRegex
		if forcePath {
			op = termPathRegex
			pq.NeedFullPath = true
		}
		if matchCase {
			pq.NeedRawCase = true
		}
		return queryTerm{op: op, value: val, re: re, matchCase: matchCase}, true
	}

	if strings.ContainsAny(val, `\/`) {
		forcePath = true
		val = strings.ReplaceAll(val, "/", `\`)
	}
	if !matchCase {
		val = strings.ToLower(val)
	} else {
		pq.NeedRawCase = true
	}
	isGlob := strings.ContainsAny(val, "*?")
	var op termOp
	switch {
	case forcePath && isGlob:
		op = termPathGlob
		pq.NeedFullPath = true
	case forcePath:
		op = termPathSub
		pq.NeedFullPath = true
	case isGlob:
		op = termNameGlob
	default:
		op = termNameSub
	}
	return queryTerm{
		op:        op,
		value:     val,
		matchCase: matchCase,
		wholeWord: wholeWord,
	}, true
}

func addSingleTerm(pq *ParsedQuery, neg bool, val string, forcePath, matchCase, wholeWord, isRegex bool) {
	t, ok := buildTerm(pq, val, forcePath, matchCase, wholeWord, isRegex)
	if !ok {
		return
	}
	if neg {
		pq.Negatives = append(pq.Negatives, t)
	} else {
		pq.Clauses = append(pq.Clauses, queryClause{alts: []queryTerm{t}})
	}
	pq.HasFilter = true
}

func addClauseOrNeg(pq *ParsedQuery, neg bool, val string, forcePath, matchCase, wholeWord bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	if strings.Contains(val, "|") {
		parts := strings.Split(val, "|")
		if neg {
			for _, p := range parts {
				addSingleTerm(pq, true, p, forcePath, matchCase, wholeWord, false)
			}
			return
		}
		var alts []queryTerm
		for _, p := range parts {
			if t, ok := buildTerm(pq, p, forcePath, matchCase, wholeWord, false); ok {
				alts = append(alts, t)
			}
		}
		if len(alts) > 0 {
			pq.Clauses = append(pq.Clauses, queryClause{alts: alts})
			pq.HasFilter = true
		}
		return
	}
	addSingleTerm(pq, neg, val, forcePath, matchCase, wholeWord, false)
}

func splitQueryArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '"':
			inQuote = !inQuote
		case (ch == ' ' || ch == '\t') && !inQuote:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func (t queryTerm) isPathTerm() bool {
	return t.op == termPathSub || t.op == termPathGlob || t.op == termPathRegex
}

func (t queryTerm) matchName(rawName, lowerName, pyFull, pyInit string) int {
	target := lowerName
	if t.matchCase {
		target = rawName
	}
	switch t.op {
	case termNameRegex:
		if t.re != nil && t.re.MatchString(target) {
			return 650
		}
		return 0
	case termNameGlob:
		if matchGlob(t.value, target) {
			return 700
		}
		if !t.matchCase && pyFull != "" && matchGlob(t.value, pyFull) {
			return 360
		}
		return 0
	case termNameSub:
		if t.wholeWord {
			if containsWholeWord(target, t.value) {
				if len(t.value) == len(target) {
					return 1200
				}
				return 800
			}
			return 0
		}
		if t.matchCase {
			if idx := strings.Index(target, t.value); idx >= 0 {
				if len(t.value) == len(target) {
					return 1200
				}
				if idx == 0 {
					return 900
				}
				return 500
			}
			return 0
		}
		return scoreTokenOnName(t.value, lowerName, pyFull, pyInit)
	default:
		return 0
	}
}

func (t queryTerm) matchPath(rawFullPath, lowerFullPath string) int {
	target := lowerFullPath
	if t.matchCase {
		target = rawFullPath
	}
	switch t.op {
	case termPathRegex:
		if t.re != nil && t.re.MatchString(target) {
			return 280
		}
		return 0
	case termPathGlob:
		if matchGlob(t.value, target) {
			return 250
		}
		return 0
	case termPathSub:
		if t.wholeWord {
			if containsWholeWord(target, t.value) {
				return 280
			}
			return 0
		}
		if strings.Contains(target, t.value) {
			return 250
		}
		return 0
	default:
		return 0
	}
}

// MatchNameTerms checks non-path terms and computes relevance score against
// lowercased filename and optional "\x00"-delimited Pinyin forms.
func (pq *ParsedQuery) MatchNameTerms(lowerName, pyCombined string, enablePinyin bool) (score int, matched bool) {
	return pq.MatchNameTermsWithRaw(lowerName, lowerName, pyCombined, enablePinyin)
}

// MatchNameTermsWithRaw evaluates filename filters, length filters, and non-path clauses,
// preserving case when rawName is needed.
func (pq *ParsedQuery) MatchNameTermsWithRaw(rawName, lowerName, pyCombined string, enablePinyin bool) (score int, matched bool) {
	if len(pq.Exts) > 0 {
		var ext string
		if dot := strings.LastIndexByte(lowerName, '.'); dot >= 0 {
			ext = lowerName[dot:]
		}
		if _, ok := pq.Exts[ext]; !ok {
			return 0, false
		}
		score += 80
	}

	if len(pq.LenFilters) > 0 {
		n := int64(utf8.RuneCountInString(rawName))
		for _, lf := range pq.LenFilters {
			if !lf.matches(n) {
				return 0, false
			}
		}
		score += 40
	}

	var pyFull, pyInit string
	if enablePinyin && pyCombined != "" {
		if sep := strings.IndexByte(pyCombined, 0); sep >= 0 {
			pyFull = pyCombined[:sep]
			pyInit = pyCombined[sep+1:]
		} else {
			pyFull = pyCombined
		}
	}

	for _, nt := range pq.Negatives {
		if !nt.isPathTerm() && nt.matchName(rawName, lowerName, pyFull, pyInit) > 0 {
			return 0, false
		}
	}

	if len(pq.Clauses) == 0 {
		return score + 100, true
	}

	for _, cl := range pq.Clauses {
		hasPathAlt := false
		best := 0
		for _, alt := range cl.alts {
			if alt.isPathTerm() {
				hasPathAlt = true
				continue
			}
			if ts := alt.matchName(rawName, lowerName, pyFull, pyInit); ts > best {
				best = ts
			}
		}
		if best > 0 {
			score += best
			continue
		}
		if hasPathAlt {
			// Deferred to MatchPathTermsWithRaw where full path is available.
			continue
		}
		return 0, false
	}
	return score, true
}

// MatchPathTerms validates path-scoped positive and negative terms against a lowercased full path.
func (pq *ParsedQuery) MatchPathTerms(lowerFullPath string) (score int, matched bool) {
	return pq.MatchPathTermsWithRaw(lowerFullPath, lowerFullPath, "", "", "", false)
}

// MatchPathTermsWithRaw validates path-scoped negatives and clauses (including mixed OR clauses).
func (pq *ParsedQuery) MatchPathTermsWithRaw(rawFullPath, lowerFullPath, rawName, lowerName, pyCombined string, enablePinyin bool) (score int, matched bool) {
	for _, nt := range pq.Negatives {
		if nt.isPathTerm() && nt.matchPath(rawFullPath, lowerFullPath) > 0 {
			return 0, false
		}
	}
	var pyFull, pyInit string
	if enablePinyin && pyCombined != "" {
		if sep := strings.IndexByte(pyCombined, 0); sep >= 0 {
			pyFull = pyCombined[:sep]
			pyInit = pyCombined[sep+1:]
		} else {
			pyFull = pyCombined
		}
	}
	for _, cl := range pq.Clauses {
		hasPathAlt := false
		for _, alt := range cl.alts {
			if alt.isPathTerm() {
				hasPathAlt = true
				break
			}
		}
		if !hasPathAlt {
			continue
		}
		best := 0
		for _, alt := range cl.alts {
			var ts int
			if alt.isPathTerm() {
				ts = alt.matchPath(rawFullPath, lowerFullPath)
			} else if rawName != "" || lowerName != "" {
				ts = alt.matchName(rawName, lowerName, pyFull, pyInit)
			}
			if ts > best {
				best = ts
			}
		}
		if best == 0 {
			return 0, false
		}
		score += best
	}
	return score, true
}

// MatchMeta validates size: and dm: filters against loaded file metadata.
func (pq *ParsedQuery) MatchMeta(meta FileMeta, isDir bool) bool {
	if !pq.NeedsMeta() {
		return true
	}
	if !meta.OK {
		return false
	}
	for _, sf := range pq.SizeFilters {
		if isDir {
			// size:empty can match 0-byte files; folders have no NTFS stream size unless explicitly 0.
			if sf.hasMin && sf.min > 0 {
				if !sf.neg {
					return false
				}
				continue
			}
		}
		if !sf.matches(meta.Size) {
			return false
		}
	}
	for _, df := range pq.DateFilters {
		if !df.matches(meta.ModTime) {
			return false
		}
	}
	return true
}

func scoreTokenOnName(tok, lowerName, pyFull, pyInit string) int {
	if idx := strings.Index(lowerName, tok); idx >= 0 {
		switch {
		case len(tok) == len(lowerName):
			return 1200
		case idx == 0:
			return 900
		case isWordBoundary(lowerName[idx-1]):
			return 650
		default:
			return 450
		}
	}
	if pyFull != "" {
		if idx := strings.Index(pyFull, tok); idx >= 0 {
			if idx == 0 {
				return 420
			}
			return 380
		}
	}
	if pyInit != "" {
		if idx := strings.Index(pyInit, tok); idx >= 0 {
			if idx == 0 {
				return 360
			}
			return 320
		}
	}
	return 0
}

func isWordBoundary(b byte) bool {
	return b == ' ' || b == '_' || b == '-' || b == '.' || b == '(' || b == '[' || b == '\\' || b == '/'
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func containsWholeWord(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	offset := 0
	for offset <= len(haystack)-len(needle) {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(haystack[:start])
			leftOK = !isWordRune(r)
		}
		rightOK := end == len(haystack)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(haystack[end:])
			rightOK = !isWordRune(r)
		}
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}

// matchGlob evaluates standard * and ? wildcards without regex allocation.
func matchGlob(pattern, str string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(str) {
		switch {
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == str[si]):
			pi++
			si++
		case pi < len(pattern) && pattern[pi] == '*':
			starIdx = pi
			matchIdx = si
			pi++
		case starIdx != -1:
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func parseSizeFilter(expr string, neg bool) (intRangeFilter, bool) {
	switch expr {
	case "empty":
		return intRangeFilter{min: 0, max: 0, hasMin: true, hasMax: true, neg: neg}, true
	case "tiny":
		return intRangeFilter{min: 1, max: 10 << 10, hasMin: true, hasMax: true, neg: neg}, true
	case "small":
		return intRangeFilter{min: (10 << 10) + 1, max: 100 << 10, hasMin: true, hasMax: true, neg: neg}, true
	case "medium":
		return intRangeFilter{min: (100 << 10) + 1, max: 1 << 20, hasMin: true, hasMax: true, neg: neg}, true
	case "large":
		return intRangeFilter{min: (1 << 20) + 1, max: 16 << 20, hasMin: true, hasMax: true, neg: neg}, true
	case "huge":
		return intRangeFilter{min: (16 << 20) + 1, max: 128 << 20, hasMin: true, hasMax: true, neg: neg}, true
	case "gigantic":
		return intRangeFilter{min: (128 << 20) + 1, hasMin: true, neg: neg}, true
	}
	if i := strings.Index(expr, ".."); i >= 0 {
		left, right := strings.TrimSpace(expr[:i]), strings.TrimSpace(expr[i+2:])
		var f intRangeFilter
		f.neg = neg
		if left != "" {
			v, ok := parseByteSize(left)
			if !ok {
				return intRangeFilter{}, false
			}
			f.min, f.hasMin = v, true
		}
		if right != "" {
			v, ok := parseByteSize(right)
			if !ok {
				return intRangeFilter{}, false
			}
			f.max, f.hasMax = v, true
		}
		if !f.hasMin && !f.hasMax {
			return intRangeFilter{}, false
		}
		return f, true
	}
	switch {
	case strings.HasPrefix(expr, ">="):
		v, ok := parseByteSize(expr[2:])
		return intRangeFilter{min: v, hasMin: true, neg: neg}, ok
	case strings.HasPrefix(expr, "<="):
		v, ok := parseByteSize(expr[2:])
		return intRangeFilter{max: v, hasMax: true, neg: neg}, ok
	case strings.HasPrefix(expr, ">"):
		v, ok := parseByteSize(expr[1:])
		return intRangeFilter{min: v + 1, hasMin: true, neg: neg}, ok
	case strings.HasPrefix(expr, "<"):
		v, ok := parseByteSize(expr[1:])
		return intRangeFilter{max: v - 1, hasMax: true, neg: neg}, ok
	default:
		v, ok := parseByteSize(expr)
		return intRangeFilter{min: v, max: v, hasMin: true, hasMax: true, neg: neg}, ok
	}
}

func parseByteSize(s string) (int64, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, false
	}
	unit := int64(1)
	suffixes := []struct {
		suf  string
		mult int64
	}{
		{"tb", 1 << 40}, {"tib", 1 << 40}, {"t", 1 << 40},
		{"gb", 1 << 30}, {"gib", 1 << 30}, {"g", 1 << 30},
		{"mb", 1 << 20}, {"mib", 1 << 20}, {"m", 1 << 20},
		{"kb", 1 << 10}, {"kib", 1 << 10}, {"k", 1 << 10},
		{"b", 1},
	}
	for _, sf := range suffixes {
		if strings.HasSuffix(s, sf.suf) {
			unit = sf.mult
			s = strings.TrimSpace(strings.TrimSuffix(s, sf.suf))
			break
		}
	}
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, false
	}
	return int64(f * float64(unit)), true
}

func parseIntRange(expr string, neg bool, mult int64) (intRangeFilter, bool) {
	if i := strings.Index(expr, ".."); i >= 0 {
		left, right := strings.TrimSpace(expr[:i]), strings.TrimSpace(expr[i+2:])
		var f intRangeFilter
		f.neg = neg
		if left != "" {
			v, err := strconv.ParseInt(left, 10, 64)
			if err != nil {
				return intRangeFilter{}, false
			}
			f.min, f.hasMin = v*mult, true
		}
		if right != "" {
			v, err := strconv.ParseInt(right, 10, 64)
			if err != nil {
				return intRangeFilter{}, false
			}
			f.max, f.hasMax = v*mult, true
		}
		return f, f.hasMin || f.hasMax
	}
	switch {
	case strings.HasPrefix(expr, ">="):
		v, err := strconv.ParseInt(strings.TrimSpace(expr[2:]), 10, 64)
		return intRangeFilter{min: v * mult, hasMin: true, neg: neg}, err == nil
	case strings.HasPrefix(expr, "<="):
		v, err := strconv.ParseInt(strings.TrimSpace(expr[2:]), 10, 64)
		return intRangeFilter{max: v * mult, hasMax: true, neg: neg}, err == nil
	case strings.HasPrefix(expr, ">"):
		v, err := strconv.ParseInt(strings.TrimSpace(expr[1:]), 10, 64)
		return intRangeFilter{min: v*mult + 1, hasMin: true, neg: neg}, err == nil
	case strings.HasPrefix(expr, "<"):
		v, err := strconv.ParseInt(strings.TrimSpace(expr[1:]), 10, 64)
		return intRangeFilter{max: v*mult - 1, hasMax: true, neg: neg}, err == nil
	default:
		v, err := strconv.ParseInt(expr, 10, 64)
		return intRangeFilter{min: v * mult, max: v * mult, hasMin: true, hasMax: true, neg: neg}, err == nil
	}
}

func parseDateFilter(expr string, now time.Time, neg bool) (timeRangeFilter, bool) {
	loc := now.Location()
	startOfToday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	switch expr {
	case "today":
		return timeRangeFilter{after: startOfToday, before: startOfToday.AddDate(0, 0, 1), hasAfter: true, hasBefore: true, neg: neg}, true
	case "yesterday":
		return timeRangeFilter{after: startOfToday.AddDate(0, 0, -1), before: startOfToday, hasAfter: true, hasBefore: true, neg: neg}, true
	case "thisweek":
		wd := int(startOfToday.Weekday())
		if wd == 0 {
			wd = 7
		}
		mon := startOfToday.AddDate(0, 0, -(wd - 1))
		return timeRangeFilter{after: mon, hasAfter: true, neg: neg}, true
	case "thismonth":
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		return timeRangeFilter{after: first, hasAfter: true, neg: neg}, true
	case "thisyear":
		first := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, loc)
		return timeRangeFilter{after: first, hasAfter: true, neg: neg}, true
	}
	if strings.HasPrefix(expr, "last") {
		rest := strings.TrimPrefix(expr, "last")
		switch {
		case strings.HasSuffix(rest, "days") || strings.HasSuffix(rest, "day") || strings.HasSuffix(rest, "d"):
			numStr := strings.TrimRight(rest, "days")
			if n, err := strconv.Atoi(numStr); err == nil && n > 0 {
				return timeRangeFilter{after: now.AddDate(0, 0, -n), hasAfter: true, neg: neg}, true
			}
		case strings.HasSuffix(rest, "hours") || strings.HasSuffix(rest, "hour") || strings.HasSuffix(rest, "h"):
			numStr := strings.TrimRight(rest, "hours")
			if n, err := strconv.Atoi(numStr); err == nil && n > 0 {
				return timeRangeFilter{after: now.Add(-time.Duration(n) * time.Hour), hasAfter: true, neg: neg}, true
			}
		}
	}
	if i := strings.Index(expr, ".."); i >= 0 {
		left, right := strings.TrimSpace(expr[:i]), strings.TrimSpace(expr[i+2:])
		var f timeRangeFilter
		f.neg = neg
		if left != "" {
			s, _, ok := parseDateBounds(left, loc)
			if !ok {
				return timeRangeFilter{}, false
			}
			f.after, f.hasAfter = s, true
		}
		if right != "" {
			_, e, ok := parseDateBounds(right, loc)
			if !ok {
				return timeRangeFilter{}, false
			}
			f.before, f.hasBefore = e, true
		}
		return f, f.hasAfter || f.hasBefore
	}
	switch {
	case strings.HasPrefix(expr, ">="):
		s, _, ok := parseDateBounds(expr[2:], loc)
		return timeRangeFilter{after: s, hasAfter: true, neg: neg}, ok
	case strings.HasPrefix(expr, "<="):
		_, e, ok := parseDateBounds(expr[2:], loc)
		return timeRangeFilter{before: e, hasBefore: true, neg: neg}, ok
	case strings.HasPrefix(expr, ">"):
		_, e, ok := parseDateBounds(expr[1:], loc)
		return timeRangeFilter{after: e, hasAfter: true, neg: neg}, ok
	case strings.HasPrefix(expr, "<"):
		s, _, ok := parseDateBounds(expr[1:], loc)
		return timeRangeFilter{before: s, hasBefore: true, neg: neg}, ok
	default:
		s, e, ok := parseDateBounds(expr, loc)
		return timeRangeFilter{after: s, before: e, hasAfter: true, hasBefore: true, neg: neg}, ok
	}
}

func parseDateBounds(s string, loc *time.Location) (start, end time.Time, ok bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "/", "-"))
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		return t, t.AddDate(0, 0, 1), true
	}
	if t, err := time.ParseInLocation("2006-01", s, loc); err == nil {
		return t, t.AddDate(0, 1, 0), true
	}
	if t, err := time.ParseInLocation("2006", s, loc); err == nil {
		return t, t.AddDate(1, 0, 0), true
	}
	return time.Time{}, time.Time{}, false
}
