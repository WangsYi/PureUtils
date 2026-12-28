package pureclip

import (
	"regexp"
	"strings"

	"pureutils/pkg/purekit/core"
)

var (
	// Matches http(s):// or ftp:// URLs with a valid host (including localhost,
	// IPv4, and bracketed IPv6). Avoids bare schemes like "https://".
	urlSchemeRE = regexp.MustCompile(`(?i)\b(?:https?|ftp)://(?:\[[0-9a-f:]+\]|[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?)(?::\d{1,5})?(?:/[^\s<>"'\x60]*)?`)
	// Matches bare www.domain.tld links with a >=2-letter TLD.
	urlWWWRE = regexp.MustCompile(`(?i)\bwww\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.[a-z]{2,}(?::\d{1,5})?(?:/[^\s<>"'\x60]*)?`)
	// Matches href="http(s)|ftp://..." inside rich-text HTML payloads while
	// ignoring xmlns/schema boilerplate attributes.
	htmlHrefRE = regexp.MustCompile(`(?i)\bhref\s*=\s*["']\s*(?:https?|ftp)://(?:\[[0-9a-f:]+\]|[a-z0-9])[^"'\s<>]*["']`)
)

func textContainsLink(s string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	hasScheme := strings.Contains(lower, "http://") || strings.Contains(lower, "https://") || strings.Contains(lower, "ftp://")
	hasWWW := strings.Contains(lower, "www.")
	if !hasScheme && !hasWWW {
		return false
	}
	if hasScheme && urlSchemeRE.MatchString(s) {
		return true
	}
	return hasWWW && urlWWWRE.MatchString(s)
}

func recordHasLink(rec Record) bool {
	if rec.Kind != core.KindText && rec.Kind != core.KindRichText {
		return false
	}
	if textContainsLink(rec.Body) || textContainsLink(rec.Preview) {
		return true
	}
	if rec.Kind == core.KindRichText && rec.PayloadJSON != "" {
		payload := DecodePayload(rec.PayloadJSON)
		if payload.HTML != "" && htmlHrefRE.MatchString(payload.HTML) {
			return true
		}
	}
	return false
}
