package pureedit

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/url"
	"slices"
	"strings"
)

// FormatJSON pretty-prints JSON with 2-space indentation while preserving HTML characters.
func FormatJSON(s string) (string, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return s, nil
	}
	var raw any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(raw); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// MinifyJSON compacts valid JSON onto a single line.
func MinifyJSON(s string) (string, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return s, nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(trimmed)); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// FormatXML pretty-prints XML using streaming stdlib encoding/xml tokens.
func FormatXML(s string) (string, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return s, nil
	}
	dec := xml.NewDecoder(strings.NewReader(trimmed))
	var out strings.Builder
	indent := 0
	lastKind := "" // "start", "end", "text", "other"
	writeIndent := func(level int) {
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		for range level {
			out.WriteString("  ")
		}
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			writeIndent(indent)
			out.WriteByte('<')
			out.WriteString(xmlFormatName(t.Name))
			for _, a := range t.Attr {
				out.WriteByte(' ')
				out.WriteString(xmlFormatName(a.Name))
				out.WriteString(`="`)
				_ = xml.EscapeText(&out, []byte(a.Value))
				out.WriteByte('"')
			}
			out.WriteByte('>')
			indent++
			lastKind = "start"
		case xml.EndElement:
			indent--
			if indent < 0 {
				indent = 0
			}
			if lastKind != "text" && lastKind != "start" {
				writeIndent(indent)
			}
			out.WriteString("</")
			out.WriteString(xmlFormatName(t.Name))
			out.WriteByte('>')
			lastKind = "end"
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" {
				continue
			}
			_ = xml.EscapeText(&out, []byte(text))
			lastKind = "text"
		case xml.Comment:
			writeIndent(indent)
			out.WriteString("<!--")
			out.Write(t)
			out.WriteString("-->")
			lastKind = "other"
		case xml.ProcInst:
			writeIndent(indent)
			out.WriteString("<?")
			out.WriteString(t.Target)
			if len(t.Inst) > 0 {
				out.WriteByte(' ')
				out.Write(t.Inst)
			}
			out.WriteString("?>")
			lastKind = "other"
		case xml.Directive:
			writeIndent(indent)
			out.WriteString("<!")
			out.Write(t)
			out.WriteByte('>')
			lastKind = "other"
		}
	}
	return out.String(), nil
}

func xmlFormatName(n xml.Name) string {
	return n.Local
}

// Base64Encode encodes UTF-8 text into standard Base64.
func Base64Encode(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// Base64Decode decodes standard or raw Base64 text.
func Base64Decode(s string) (string, error) {
	cleaned := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	if out, err := base64.StdEncoding.DecodeString(cleaned); err == nil {
		return string(out), nil
	}
	out, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(cleaned, "="))
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// URLEncode percent-encodes text for query strings.
func URLEncode(s string) string {
	return url.QueryEscape(s)
}

// URLDecode unescapes URL percent-encoded text.
func URLDecode(s string) (string, error) {
	return url.QueryUnescape(s)
}

// JSONEscapeString quotes text as a JSON string literal.
func JSONEscapeString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// JSONUnescapeString unquotes a JSON string literal (adds surrounding quotes if missing).
func JSONUnescapeString(s string) (string, error) {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "\"") {
		trimmed = `"` + trimmed + `"`
	}
	var out string
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return "", err
	}
	return out, nil
}

// HashSummary computes lowercase hex MD5 and SHA-256 digests of s.
func HashSummary(s string) (md5Hex, sha256Hex string) {
	m := md5.Sum([]byte(s))
	sh := sha256.Sum256([]byte(s))
	return hex.EncodeToString(m[:]), hex.EncodeToString(sh[:])
}

// RemoveEmptyLines removes blank/whitespace-only lines from s.
func RemoveEmptyLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// SortLinesDesc sorts lines in descending lexicographical order.
func SortLinesDesc(s string) string {
	lines := strings.Split(s, "\n")
	slices.SortFunc(lines, func(a, b string) int {
		return strings.Compare(b, a)
	})
	return strings.Join(lines, "\n")
}

// DeduplicateLinesPreserveOrder removes duplicate lines while keeping first-seen order.
func DeduplicateLinesPreserveOrder(s string) string {
	lines := strings.Split(s, "\n")
	seen := make(map[string]bool, len(lines))
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// HasLossyMarkdownConstructs reports Markdown constructs that richtext Focus
// mode cannot round-trip losslessly (tables, fenced code language tags, raw
// HTML blocks, and footnotes).
func HasLossyMarkdownConstructs(src string) []string {
	lines := strings.Split(src, "\n")
	var found []string
	add := func(tag string) {
		if !slices.Contains(found, tag) {
			found = append(found, tag)
		}
	}
	inFence := false
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if !inFence {
				inFence = true
				info := strings.TrimSpace(strings.TrimLeft(line, "`~"))
				if info != "" {
					add("code_lang")
				}
			} else {
				inFence = false
			}
			continue
		}
		if inFence {
			continue
		}
		// GFM table separator line right after a pipe row.
		if i > 0 && strings.Contains(lines[i-1], "|") && isTableSeparatorLine(line) {
			add("table")
		}
		// Footnote definition [^id]:
		if strings.HasPrefix(line, "[^") && strings.Contains(line, "]:") {
			add("footnote")
		}
		// Raw HTML block tags.
		if strings.HasPrefix(line, "<div") || strings.HasPrefix(line, "<details") ||
			strings.HasPrefix(line, "<table") || strings.HasPrefix(line, "<img ") ||
			strings.HasPrefix(line, "<iframe") || strings.HasPrefix(line, "<style") ||
			strings.HasPrefix(line, "<script") {
			add("html")
		}
	}
	return found
}

func isTableSeparatorLine(line string) bool {
	if !strings.Contains(line, "-") {
		return false
	}
	s := strings.Trim(line, "| \t")
	if s == "" {
		return false
	}
	parts := strings.Split(s, "|")
	for _, p := range parts {
		cell := strings.TrimSpace(p)
		cell = strings.Trim(cell, ":")
		if len(cell) < 2 {
			return false
		}
		for i := 0; i < len(cell); i++ {
			if cell[i] != '-' {
				return false
			}
		}
	}
	return true
}
