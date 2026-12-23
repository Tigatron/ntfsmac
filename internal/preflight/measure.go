// Package preflight checks relative names and local directory inventories without
// changing the source names or reading file contents.
package preflight

import (
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	UTF16ComponentLimit = 255
	NFSByteLimit        = 255
)

type ComponentWidths struct {
	RawUTF8    int `json:"raw_utf8"`
	NFCUTF8    int `json:"nfc_utf8"`
	NFDUTF8    int `json:"nfd_utf8"`
	UTF16Units int `json:"utf16_units"`
}

func (w ComponentWidths) maxBytes() int { return max(w.RawUTF8, w.NFCUTF8, w.NFDUTF8) }
func (w ComponentWidths) atRisk() bool  { return w.maxBytes() > NFSByteLimit }

func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n++
		if _, low := utf16.EncodeRune(r); low != utf8.RuneError {
			n++
		}
	}
	return n
}

// MeasureComponent measures a valid UTF-8 component. Normalized strings are
// used only for measurement and comparison, never as replacement names.
func MeasureComponent(s string) ComponentWidths {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return ComponentWidths{len(s), len(canonical(s, norm.NFC)), len(canonical(s, norm.NFD)), utf16Length(s)}
		}
	}
	return ComponentWidths{len(s), len(s), len(s), len(s)}
}

func canonical(s string, form norm.Form) string {
	value := form.String(s)
	if !strings.Contains(value, norm.GraphemeJoiner) || strings.Count(value, norm.GraphemeJoiner) == strings.Count(s, norm.GraphemeJoiner) {
		return value
	}
	// x/text makes output stream-safe by inserting U+034F after 30
	// non-starters. Keep literal joiners, but restore canonical ordering
	// and composition across the artificial boundaries (UAX #15).
	parts := strings.Split(s, norm.GraphemeJoiner)
	for i, part := range parts {
		d := norm.NFD.String(part)
		if !strings.Contains(d, norm.GraphemeJoiner) {
			parts[i] = form.String(part)
			continue
		}
		runes := []rune(strings.ReplaceAll(d, norm.GraphemeJoiner, ""))
		ccc := func(r rune) uint8 { return norm.NFD.PropertiesString(string(r)).CCC() }
		for start := 0; start < len(runes); {
			end := start
			for end < len(runes) && ccc(runes[end]) != 0 {
				end++
			}
			slices.SortStableFunc(runes[start:end], func(a, b rune) int { return int(ccc(a)) - int(ccc(b)) })
			start = end + 1
		}
		if form == norm.NFC {
			out := runes[:0]
			starter, last := -1, uint8(0)
			for _, r := range runes {
				class := ccc(r)
				if starter >= 0 && (last == 0 || last < class) {
					pair := norm.NFC.String(string(out[starter]) + string(r))
					if composed, size := utf8.DecodeRuneInString(pair); size == len(pair) {
						out[starter] = composed
						continue
					}
				}
				if class == 0 {
					starter = len(out)
				}
				out = append(out, r)
				last = class
			}
			runes = out
		}
		parts[i] = string(runes)
	}
	return strings.Join(parts, norm.GraphemeJoiner)
}

// A Go string key preserves every byte, even a partial final UTF-8 scalar.
func prefixKey(name string) (string, bool) {
	if len(name) < NFSByteLimit {
		return "", false
	}
	return name[:NFSByteLimit], true
}
