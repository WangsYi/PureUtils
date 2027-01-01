package pureedit

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Encoding identifies a text file encoding supported by PureEdit.
type Encoding string

const (
	EncodingUTF8    Encoding = "utf-8"
	EncodingUTF8BOM Encoding = "utf-8-bom"
	EncodingUTF16LE Encoding = "utf-16le"
	EncodingUTF16BE Encoding = "utf-16be"
	EncodingGB18030 Encoding = "gb18030"
)

var (
	utf8BOM    = []byte{0xEF, 0xBB, 0xBF}
	utf16LEBOM = []byte{0xFF, 0xFE}
	utf16BEBOM = []byte{0xFE, 0xFF}
)

// AllEncodings lists supported encodings in display order.
var AllEncodings = []Encoding{
	EncodingUTF8,
	EncodingUTF8BOM,
	EncodingGB18030,
	EncodingUTF16LE,
	EncodingUTF16BE,
}

// Label returns the compact human-readable status-bar label for e.
func (e Encoding) Label() string {
	switch e {
	case EncodingUTF8BOM:
		return "UTF-8 BOM"
	case EncodingUTF16LE:
		return "UTF-16 LE"
	case EncodingUTF16BE:
		return "UTF-16 BE"
	case EncodingGB18030:
		return "GB18030"
	default:
		return "UTF-8"
	}
}

// ParseEncoding normalizes an encoding identifier string.
func ParseEncoding(s string) Encoding {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(EncodingUTF8BOM):
		return EncodingUTF8BOM
	case string(EncodingUTF16LE):
		return EncodingUTF16LE
	case string(EncodingUTF16BE):
		return EncodingUTF16BE
	case string(EncodingGB18030), "gbk", "gb2312":
		return EncodingGB18030
	default:
		return EncodingUTF8
	}
}

// DetectAndDecode detects encoding (BOM, UTF-8 validity, GB18030 fallback),
// flags likely binary files, and decodes raw bytes to UTF-8 text.
func DetectAndDecode(raw []byte) (text string, enc Encoding, isBinary bool, err error) {
	if len(raw) == 0 {
		return "", EncodingUTF8, false, nil
	}
	if bytes.HasPrefix(raw, utf8BOM) {
		return string(raw[len(utf8BOM):]), EncodingUTF8BOM, false, nil
	}
	if bytes.HasPrefix(raw, utf16LEBOM) {
		s, derr := decodeUTF16(raw[len(utf16LEBOM):], binary.LittleEndian)
		return s, EncodingUTF16LE, false, derr
	}
	if bytes.HasPrefix(raw, utf16BEBOM) {
		s, derr := decodeUTF16(raw[len(utf16BEBOM):], binary.BigEndian)
		return s, EncodingUTF16BE, false, derr
	}

	if looksBinary(raw) {
		return "", EncodingUTF8, true, nil
	}
	if utf8.Valid(raw) {
		return string(raw), EncodingUTF8, false, nil
	}
	decoded, derr := simplifiedchinese.GB18030.NewDecoder().Bytes(raw)
	if derr == nil {
		return string(decoded), EncodingGB18030, false, nil
	}
	return string(raw), EncodingUTF8, false, nil
}

// DecodeWith decodes raw bytes using an explicitly chosen encoding (e.g. "Reopen with Encoding").
func DecodeWith(raw []byte, enc Encoding) (string, error) {
	switch enc {
	case EncodingUTF8BOM:
		raw = bytes.TrimPrefix(raw, utf8BOM)
		return string(raw), nil
	case EncodingUTF16LE:
		raw = bytes.TrimPrefix(raw, utf16LEBOM)
		return decodeUTF16(raw, binary.LittleEndian)
	case EncodingUTF16BE:
		raw = bytes.TrimPrefix(raw, utf16BEBOM)
		return decodeUTF16(raw, binary.BigEndian)
	case EncodingGB18030:
		decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw)
		if err != nil {
			return "", fmt.Errorf("pureedit: decode GB18030: %w", err)
		}
		return string(decoded), nil
	default:
		raw = bytes.TrimPrefix(raw, utf8BOM)
		return string(raw), nil
	}
}

// EncodeWith normalizes line endings to CRLF or LF and encodes UTF-8 text into enc.
func EncodeWith(text string, enc Encoding, crlf bool) ([]byte, error) {
	norm := normalizeEOL(text, crlf)
	switch enc {
	case EncodingUTF8BOM:
		out := make([]byte, 0, len(utf8BOM)+len(norm))
		out = append(out, utf8BOM...)
		out = append(out, norm...)
		return out, nil
	case EncodingUTF16LE:
		return encodeUTF16(norm, binary.LittleEndian, utf16LEBOM), nil
	case EncodingUTF16BE:
		return encodeUTF16(norm, binary.BigEndian, utf16BEBOM), nil
	case EncodingGB18030:
		encoded, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(norm))
		if err != nil {
			return nil, fmt.Errorf("pureedit: encode GB18030: %w", err)
		}
		return encoded, nil
	default:
		return []byte(norm), nil
	}
}

// DetectEOL returns "\r\n" if CRLF dominates or is present, otherwise "\n".
func DetectEOL(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func normalizeEOL(text string, crlf bool) string {
	lf := strings.ReplaceAll(text, "\r\n", "\n")
	if !crlf {
		return lf
	}
	return strings.ReplaceAll(lf, "\n", "\r\n")
}

func looksBinary(raw []byte) bool {
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	control := 0
	for _, b := range sample {
		if b == 0x00 {
			return true
		}
		if b < 0x20 && b != '\t' && b != '\r' && b != '\n' && b != '\f' && b != '\b' {
			control++
		}
	}
	return len(sample) > 0 && control*10 > len(sample)*3
}

func decodeUTF16(raw []byte, order binary.ByteOrder) (string, error) {
	if len(raw)%2 != 0 {
		raw = raw[:len(raw)-1]
	}
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = order.Uint16(raw[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16)), nil
}

func encodeUTF16(text string, order binary.ByteOrder, bom []byte) []byte {
	u16 := utf16.Encode([]rune(text))
	out := make([]byte, len(bom)+len(u16)*2)
	copy(out, bom)
	for i, v := range u16 {
		order.PutUint16(out[len(bom)+i*2:], v)
	}
	return out
}
