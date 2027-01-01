package pureedit

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui/editor"
)

var (
	allLangsOnce sync.Once
	allLangs     []*editor.Language
	extraLangs   []*editor.Language
)

func initExtraLanguages() {
	psBrackets := []editor.BracketPair{{Open: "(", Close: ")"}, {Open: "[", Close: "]"}, {Open: "{", Close: "}"}}
	psAuto := []editor.BracketPair{
		{Open: "(", Close: ")"},
		{Open: "[", Close: "]"},
		{Open: "{", Close: "}"},
		{Open: "\"", Close: "\"", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
		{Open: "'", Close: "'", NotIn: []editor.TokenKind{editor.TokenString, editor.TokenComment}},
	}
	ps := &editor.Language{
		Name:        "PowerShell",
		Extensions:  []string{".ps1", ".psm1", ".psd1"},
		LineComment: "#",
		BlockComment: [2]string{
			"<#", "#>",
		},
		Brackets:  psBrackets,
		AutoClose: psAuto,
		TabSize:   4,
		Tokenizer: editor.TokenizerFunc(tokenizePowerShell),
	}
	bat := &editor.Language{
		Name:        "Batch",
		Extensions:  []string{".bat", ".cmd"},
		LineComment: "REM ",
		TabSize:     4,
		Tokenizer:   editor.TokenizerFunc(tokenizeBatch),
	}
	reg := &editor.Language{
		Name:        "Registry",
		Extensions:  []string{".reg"},
		LineComment: ";",
		TabSize:     2,
		Tokenizer:   editor.TokenizerFunc(tokenizeReg),
	}
	logLang := &editor.Language{
		Name:       "Log",
		Extensions: []string{".log"},
		TabSize:    2,
		Tokenizer:  editor.TokenizerFunc(tokenizeLog),
	}
	iss := &editor.Language{
		Name:        "Inno Setup",
		Extensions:  []string{".iss"},
		LineComment: ";",
		TabSize:     2,
		Tokenizer:   editor.TokenizerFunc(tokenizeInnoSetup),
	}
	extraLangs = []*editor.Language{ps, bat, reg, logLang, iss}
}

// AllLanguages returns built-in mygo languages merged with Windows dev/ops languages.
func AllLanguages() []*editor.Language {
	allLangsOnce.Do(func() {
		initExtraLanguages()
		base := editor.Languages()
		allLangs = make([]*editor.Language, 0, len(base)+len(extraLangs))
		allLangs = append(allLangs, base...)
		allLangs = append(allLangs, extraLangs...)
	})
	return allLangs
}

// LookupLanguageForFile resolves a file path or name to its syntax Language.
func LookupLanguageForFile(path string) *editor.Language {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	base := filepath.Base(path)
	ext := strings.ToLower(filepath.Ext(base))
	for _, l := range extraLangList() {
		if slices.Contains(l.Extensions, ext) {
			return l
		}
		if slices.Contains(l.Filenames, base) {
			return l
		}
	}
	if l := editor.LanguageFor(base); l != nil {
		return l
	}
	return nil
}

// LookupLanguageByName finds a language by name or extension alias.
func LookupLanguageByName(name string) *editor.Language {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" || n == "plain" || n == "plain text" {
		return nil
	}
	for _, l := range AllLanguages() {
		if strings.ToLower(l.Name) == n {
			return l
		}
		for _, ext := range l.Extensions {
			if strings.TrimPrefix(ext, ".") == n {
				return l
			}
		}
	}
	return editor.LanguageNamed(n)
}

func extraLangList() []*editor.Language {
	_ = AllLanguages()
	return extraLangs
}

// IsMarkdownFile reports whether a tab represents a Markdown document.
func IsMarkdownFile(path string, lang *editor.Language) bool {
	if lang != nil && strings.EqualFold(lang.Name, "Markdown") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	switch ext {
	case ".md", ".markdown", ".mdx", ".mkd", ".mkdn":
		return true
	}
	return false
}

// SupportedTextExtensions returns lowercase dot-prefixed extensions recognized by PureEdit.
func SupportedTextExtensions() []string {
	seen := map[string]bool{}
	var out []string
	add := func(ext string) {
		e := strings.ToLower(strings.TrimSpace(ext))
		if e == "" {
			return
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	for _, e := range []string{".txt", ".text", ".md", ".markdown", ".log", ".csv", ".tsv", ".env", ".gitignore", ".gitattributes", ".nfo"} {
		add(e)
	}
	for _, l := range AllLanguages() {
		for _, e := range l.Extensions {
			add(e)
		}
	}
	slices.Sort(out)
	return out
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentChar(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func emitTok(tokens []editor.Token, end int, kind editor.TokenKind) []editor.Token {
	if end <= 0 {
		return tokens
	}
	if n := len(tokens); n > 0 && tokens[n-1].End == end {
		return tokens
	}
	if n := len(tokens); n > 0 && tokens[n-1].Kind == kind {
		tokens[n-1].End = end
		return tokens
	}
	return append(tokens, editor.Token{End: end, Kind: kind})
}

var psKeywords = map[string]bool{
	"begin": true, "break": true, "catch": true, "class": true, "continue": true,
	"data": true, "do": true, "dynamicparam": true, "else": true, "elseif": true,
	"end": true, "enum": true, "exit": true, "filter": true, "finally": true,
	"for": true, "foreach": true, "from": true, "function": true, "if": true,
	"in": true, "inline": true, "param": true, "process": true, "return": true,
	"switch": true, "throw": true, "trap": true, "try": true, "until": true,
	"using": true, "var": true, "while": true, "workflow": true,
}

func tokenizePowerShell(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	i := 0
	if state == 1 {
		if idx := strings.Index(line, "#>"); idx >= 0 {
			i = idx + 2
			tokens = emitTok(tokens, i, editor.TokenComment)
			state = 0
		} else {
			return emitTok(tokens, n, editor.TokenComment), 1
		}
	}
	for i < n {
		c := line[i]
		if c == '<' && i+1 < n && line[i+1] == '#' {
			if idx := strings.Index(line[i+2:], "#>"); idx >= 0 {
				i = i + 2 + idx + 2
				tokens = emitTok(tokens, i, editor.TokenComment)
				continue
			}
			return emitTok(tokens, n, editor.TokenComment), 1
		}
		if c == '#' {
			return emitTok(tokens, n, editor.TokenComment), 0
		}
		if c == '"' || c == '\'' {
			q := c
			i++
			for i < n {
				if q == '"' && line[i] == '`' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == q {
					i++
					break
				}
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenString)
			continue
		}
		if c == '$' {
			i++
			for i < n && (isIdentChar(line[i]) || line[i] == ':' || line[i] == '?') {
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenVariable)
			continue
		}
		if c == '-' && i+1 < n && isIdentStart(line[i+1]) {
			start := i
			i++
			for i < n && isIdentChar(line[i]) {
				i++
			}
			w := strings.ToLower(line[start:i])
			switch w {
			case "-eq", "-ne", "-gt", "-ge", "-lt", "-le", "-like", "-notlike", "-match", "-notmatch",
				"-contains", "-notcontains", "-in", "-notin", "-replace", "-split", "-join",
				"-and", "-or", "-xor", "-not", "-is", "-isnot", "-as", "-f":
				tokens = emitTok(tokens, i, editor.TokenOperator)
			default:
				tokens = emitTok(tokens, i, editor.TokenAttribute)
			}
			continue
		}
		if c >= '0' && c <= '9' {
			for i < n && ((line[i] >= '0' && line[i] <= '9') || line[i] == '.' || line[i] == 'x' || line[i] == 'X' || (line[i] >= 'a' && line[i] <= 'f') || (line[i] >= 'A' && line[i] <= 'F')) {
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenNumber)
			continue
		}
		if isIdentStart(c) {
			start := i
			hasDash := false
			for i < n && (isIdentChar(line[i]) || line[i] == '-') {
				if line[i] == '-' {
					hasDash = true
				}
				i++
			}
			word := strings.ToLower(line[start:i])
			switch {
			case psKeywords[word]:
				tokens = emitTok(tokens, i, editor.TokenKeyword)
			case hasDash:
				tokens = emitTok(tokens, i, editor.TokenFunction)
			default:
				tokens = emitTok(tokens, i, editor.TokenText)
			}
			continue
		}
		i++
		tokens = emitTok(tokens, i, editor.TokenText)
	}
	return tokens, state
}

var batKeywords = map[string]bool{
	"call": true, "cd": true, "cls": true, "copy": true, "del": true, "dir": true,
	"do": true, "echo": true, "else": true, "endlocal": true, "exist": true, "exit": true,
	"for": true, "goto": true, "if": true, "in": true, "md": true, "mkdir": true,
	"move": true, "not": true, "pause": true, "popd": true, "pushd": true, "rd": true,
	"ren": true, "rmdir": true, "set": true, "setlocal": true, "shift": true, "start": true,
	"type": true, "xcopy": true, "robocopy": true, "errorlevel": true, "defined": true,
}

func tokenizeBatch(line string, _ uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	trimmed := strings.TrimLeft(line, " \t")
	lead := n - len(trimmed)
	lowTrim := strings.ToLower(trimmed)
	if strings.HasPrefix(lowTrim, "::") || strings.HasPrefix(lowTrim, "rem ") || lowTrim == "rem" {
		if lead > 0 {
			tokens = emitTok(tokens, lead, editor.TokenText)
		}
		return emitTok(tokens, n, editor.TokenComment), 0
	}
	if strings.HasPrefix(trimmed, ":") && len(trimmed) > 1 {
		if lead > 0 {
			tokens = emitTok(tokens, lead, editor.TokenText)
		}
		return emitTok(tokens, n, editor.TokenHeading), 0
	}
	i := 0
	for i < n {
		c := line[i]
		if c == '"' {
			i++
			for i < n && line[i] != '"' {
				i++
			}
			if i < n {
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenString)
			continue
		}
		if c == '%' || c == '!' {
			q := c
			i++
			if q == '%' && i < n && line[i] == '~' {
				i++
				for i < n && (isIdentChar(line[i])) {
					i++
				}
				tokens = emitTok(tokens, i, editor.TokenVariable)
				continue
			}
			for i < n && line[i] != q && line[i] != ' ' && line[i] != '\t' {
				i++
			}
			if i < n && line[i] == q {
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenVariable)
			continue
		}
		if isIdentStart(c) {
			start := i
			for i < n && isIdentChar(line[i]) {
				i++
			}
			if batKeywords[strings.ToLower(line[start:i])] {
				tokens = emitTok(tokens, i, editor.TokenKeyword)
			} else {
				tokens = emitTok(tokens, i, editor.TokenText)
			}
			continue
		}
		i++
		tokens = emitTok(tokens, i, editor.TokenText)
	}
	return tokens, 0
}

func tokenizeReg(line string, _ uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, ";") {
		return emitTok(tokens, n, editor.TokenComment), 0
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(strings.TrimRight(trimmed, " \t"), "]") {
		return emitTok(tokens, n, editor.TokenHeading), 0
	}
	if strings.HasPrefix(trimmed, "Windows Registry Editor") || strings.HasPrefix(trimmed, "REGEDIT") {
		return emitTok(tokens, n, editor.TokenMeta), 0
	}
	eq := strings.IndexByte(line, '=')
	if eq > 0 {
		tokens = emitTok(tokens, eq, editor.TokenProperty)
		tokens = emitTok(tokens, eq+1, editor.TokenOperator)
		val := strings.TrimLeft(line[eq+1:], " \t")
		if strings.HasPrefix(val, "\"") {
			return emitTok(tokens, n, editor.TokenString), 0
		}
		if colon := strings.IndexByte(val, ':'); colon > 0 {
			pos := n - len(val) + colon + 1
			tokens = emitTok(tokens, pos, editor.TokenType)
			return emitTok(tokens, n, editor.TokenNumber), 0
		}
		return emitTok(tokens, n, editor.TokenText), 0
	}
	return emitTok(tokens, n, editor.TokenText), 0
}

func tokenizeLog(line string, _ uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	i := 0
	// Highlight leading ISO-like timestamp (e.g. 2027-01-01 23:30:00.123 or [2027/...])
	if n >= 10 && (line[0] >= '0' && line[0] <= '9' || line[0] == '[') {
		j := 0
		if line[0] == '[' {
			j = 1
		}
		for j < n && ((line[j] >= '0' && line[j] <= '9') || line[j] == '-' || line[j] == ':' || line[j] == '/' || line[j] == '.' || line[j] == 'T' || line[j] == 'Z' || line[j] == '+') {
			j++
		}
		if j < n && line[j] == ' ' {
			k := j + 1
			for k < n && ((line[k] >= '0' && line[k] <= '9') || line[k] == ':' || line[k] == '.' || line[k] == ',' || line[k] == 'Z' || line[k] == '+') {
				k++
			}
			if k > j+1 {
				j = k
			}
		}
		if line[0] == '[' && j < n && line[j] == ']' {
			j++
		}
		if j >= 8 {
			tokens = emitTok(tokens, j, editor.TokenNumber)
			i = j
		}
	}
	for i < n {
		c := line[i]
		if c == '"' || c == '\'' {
			q := c
			i++
			for i < n && line[i] != q {
				i++
			}
			if i < n {
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenString)
			continue
		}
		if isIdentStart(c) {
			start := i
			for i < n && isIdentChar(line[i]) {
				i++
			}
			up := strings.ToUpper(line[start:i])
			switch up {
			case "ERROR", "ERR", "FATAL", "PANIC", "CRITICAL", "EXCEPTION", "FAIL", "FAILED":
				tokens = emitTok(tokens, i, editor.TokenInvalid)
			case "WARN", "WARNING":
				tokens = emitTok(tokens, i, editor.TokenType)
			case "INFO", "NOTICE", "OK", "SUCCESS":
				tokens = emitTok(tokens, i, editor.TokenFunction)
			case "DEBUG", "TRACE", "VERBOSE":
				tokens = emitTok(tokens, i, editor.TokenComment)
			default:
				if i < n && line[i] == '=' {
					tokens = emitTok(tokens, i, editor.TokenProperty)
				} else {
					tokens = emitTok(tokens, i, editor.TokenText)
				}
			}
			continue
		}
		if c >= '0' && c <= '9' {
			for i < n && ((line[i] >= '0' && line[i] <= '9') || line[i] == '.' || line[i] == '%') {
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenNumber)
			continue
		}
		i++
		tokens = emitTok(tokens, i, editor.TokenText)
	}
	return tokens, 0
}

func tokenizeInnoSetup(line string, _ uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	n := len(line)
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, ";") {
		return emitTok(tokens, n, editor.TokenComment), 0
	}
	if strings.HasPrefix(trimmed, "#") {
		return emitTok(tokens, n, editor.TokenMeta), 0
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(strings.TrimRight(trimmed, " \t"), "]") {
		return emitTok(tokens, n, editor.TokenHeading), 0
	}
	i := 0
	for i < n {
		c := line[i]
		if c == '"' {
			i++
			for i < n && line[i] != '"' {
				i++
			}
			if i < n {
				i++
			}
			tokens = emitTok(tokens, i, editor.TokenString)
			continue
		}
		if c == '{' {
			if closeIdx := strings.IndexByte(line[i:], '}'); closeIdx > 0 {
				i += closeIdx + 1
				tokens = emitTok(tokens, i, editor.TokenConstant)
				continue
			}
		}
		if isIdentStart(c) {
			for i < n && isIdentChar(line[i]) {
				i++
			}
			if i < n && (line[i] == ':' || line[i] == '=') {
				tokens = emitTok(tokens, i, editor.TokenProperty)
			} else {
				tokens = emitTok(tokens, i, editor.TokenText)
			}
			continue
		}
		i++
		tokens = emitTok(tokens, i, editor.TokenText)
	}
	return tokens, 0
}
