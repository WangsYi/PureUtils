package pinyin

import kitpinyin "pureutils/pkg/purekit/pinyin"

// HasHan reports whether s contains at least one CJK Unified Ideograph.
func HasHan(s string) bool { return kitpinyin.HasHan(s) }

// Lookup returns the lowercase Pinyin syllable for a single Han rune, if known.
func Lookup(r rune) (string, bool) { return kitpinyin.Lookup(r) }

// Convert extracts concatenated full Pinyin and first-letter initials for s.
func Convert(s string) (full string, initials string, hasHan bool) {
	return kitpinyin.Convert(s)
}
