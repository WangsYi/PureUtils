package engine

import (
	"strings"
)

type termOp uint8

const (
	termNameSub termOp = iota
	termNameGlob
	termPathSub
	termPathGlob
)

type queryTerm struct {
	op    termOp
	value string
}

// ParsedQuery captures tokenized Everything-style filters and positive/negative terms.
type ParsedQuery struct {
	Raw          string
	Tokens       []queryTerm
	Negatives    []queryTerm
	Exts         map[string]struct{}
	WantFolders  bool
	WantFiles    bool
	NeedFullPath bool
	HasFilter    bool
}

// ParseQuery parses Everything-like search syntax (`ext:`, `folder:`, `dir:`, `file:`, `path:`, `!exclude`, quotes, wildcards).
func ParseQuery(raw string) ParsedQuery {
	pq := ParsedQuery{Raw: strings.TrimSpace(raw)}
	fields := splitQueryArgs(pq.Raw)
	for _, tok := range fields {
		neg := false
		if strings.HasPrefix(tok, "!") && len(tok) > 1 {
			neg = true
			tok = tok[1:]
		}
		lower := strings.ToLower(strings.TrimSpace(tok))
		if lower == "" {
			continue
		}

		if strings.HasPrefix(lower, "ext:") {
			rawExts := strings.TrimPrefix(lower, "ext:")
			if rawExts != "" {
				if pq.Exts == nil {
					pq.Exts = make(map[string]struct{})
				}
				for _, part := range strings.FieldsFunc(rawExts, func(r rune) bool { return r == ';' || r == ',' }) {
					e := strings.TrimPrefix(strings.TrimSpace(part), ".")
					if e != "" {
						pq.Exts["."+e] = struct{}{}
						pq.HasFilter = true
					}
				}
			}
			continue
		}

		if lower == "folder:" || lower == "dir:" {
			if !neg {
				pq.WantFolders = true
				pq.HasFilter = true
			} else {
				pq.WantFiles = true
				pq.HasFilter = true
			}
			continue
		}
		if strings.HasPrefix(lower, "folder:") || strings.HasPrefix(lower, "dir:") {
			val := strings.TrimPrefix(strings.TrimPrefix(lower, "folder:"), "dir:")
			if !neg {
				pq.WantFolders = true
				pq.HasFilter = true
			}
			addTerm(&pq, neg, val, false)
			continue
		}

		if lower == "file:" {
			if !neg {
				pq.WantFiles = true
				pq.HasFilter = true
			} else {
				pq.WantFolders = true
				pq.HasFilter = true
			}
			continue
		}
		if strings.HasPrefix(lower, "file:") {
			val := strings.TrimPrefix(lower, "file:")
			if !neg {
				pq.WantFiles = true
				pq.HasFilter = true
			}
			addTerm(&pq, neg, val, false)
			continue
		}

		if strings.HasPrefix(lower, "path:") {
			val := strings.ReplaceAll(strings.TrimPrefix(lower, "path:"), "/", `\`)
			addTerm(&pq, neg, val, true)
			continue
		}

		forcePath := strings.ContainsAny(lower, `\/`)
		if forcePath {
			lower = strings.ReplaceAll(lower, "/", `\`)
		}
		addTerm(&pq, neg, lower, forcePath)
	}
	return pq
}

func addTerm(pq *ParsedQuery, neg bool, val string, forcePath bool) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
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
	if neg {
		if op == termPathSub || op == termPathGlob {
			pq.NeedFullPath = true
		}
		pq.Negatives = append(pq.Negatives, queryTerm{op: op, value: val})
		pq.HasFilter = true
		return
	}
	pq.Tokens = append(pq.Tokens, queryTerm{op: op, value: val})
	pq.HasFilter = true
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

// MatchNameAndPinyin checks non-path terms and computes relevance score against
// lowercased filename and optional "\x00"-delimited Pinyin forms.
func (pq *ParsedQuery) MatchNameTerms(lowerName, pyCombined string, enablePinyin bool) (score int, matched bool) {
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
		if nt.op == termNameSub && strings.Contains(lowerName, nt.value) {
			return 0, false
		}
		if nt.op == termNameGlob && matchGlob(nt.value, lowerName) {
			return 0, false
		}
	}

	if len(pq.Tokens) == 0 {
		return score + 100, true
	}

	for _, tok := range pq.Tokens {
		if tok.op == termPathSub || tok.op == termPathGlob {
			continue
		}
		var ts int
		switch tok.op {
		case termNameGlob:
			if matchGlob(tok.value, lowerName) {
				ts = 700
			} else if pyFull != "" && matchGlob(tok.value, pyFull) {
				ts = 360
			}
		case termNameSub:
			ts = scoreTokenOnName(tok.value, lowerName, pyFull, pyInit)
		}
		if ts == 0 {
			return 0, false
		}
		score += ts
	}
	return score, true
}

// MatchPathTerms validates path-scoped positive and negative terms against a lowercased full path.
func (pq *ParsedQuery) MatchPathTerms(lowerFullPath string) (score int, matched bool) {
	for _, nt := range pq.Negatives {
		if nt.op == termPathSub && strings.Contains(lowerFullPath, nt.value) {
			return 0, false
		}
		if nt.op == termPathGlob && matchGlob(nt.value, lowerFullPath) {
			return 0, false
		}
	}
	for _, tok := range pq.Tokens {
		switch tok.op {
		case termPathSub:
			if !strings.Contains(lowerFullPath, tok.value) {
				return 0, false
			}
			score += 250
		case termPathGlob:
			if !matchGlob(tok.value, lowerFullPath) {
				return 0, false
			}
			score += 250
		}
	}
	return score, true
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
	return b == ' ' || b == '_' || b == '-' || b == '.' || b == '(' || b == '['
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
