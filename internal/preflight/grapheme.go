package preflight

import (
	"iter"
	"sort"
	"unicode"
)

type runeRanges [][2]rune

func (ranges runeRanges) has(r rune) bool {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i][1] >= r })
	return i < len(ranges) && r >= ranges[i][0]
}

func hangulClass(r rune) byte {
	switch {
	case 0x1100 <= r && r <= 0x115f, 0xa960 <= r && r <= 0xa97c:
		return 'L'
	case hangulVowel.has(r):
		return 'V'
	case 0x11a8 <= r && r <= 0x11ff, 0xd7cb <= r && r <= 0xd7fb:
		return 'T'
	case 0xac00 <= r && r <= 0xd7a3:
		if (r-0xac00)%28 == 0 {
			return 'A' // LV
		}
		return 'B' // LVT
	}
	return 0
}

func joinHangul(a, b byte) bool {
	switch a {
	case 'L':
		return b == 'L' || b == 'V' || b == 'A' || b == 'B'
	case 'V', 'A':
		return b == 'V' || b == 'T'
	case 'T', 'B':
		return b == 'T'
	}
	return false
}

// graphemes yields slices of the original bytes at extended grapheme
// boundaries (UAX #29). No conversion or normalization of retained text.
func graphemes(s string) iter.Seq[string] {
	return func(yield func(string) bool) {
		const zwj = '\u200d'
		var prev rune
		var prevHangul byte
		var prevControl, pict, pictZWJ, consonant, linked bool
		start, regional := 0, 0
		for i, r := range s {
			control := clusterControl.has(r)
			hangul := hangulClass(r)
			extend := unicode.In(r, unicode.Mn, unicode.Me, unicode.Other_Grapheme_Extend) || 0x1f3fb <= r && r <= 0x1f3ff
			spacing := r == 0xe33 || r == 0xeb3 || unicode.Is(unicode.Mc, r) && !excludedSpacingMark.has(r)
			ri := unicode.Is(unicode.Regional_Indicator, r)
			isPict, isConsonant := extendedPictographic.has(r), indicConsonant.has(r)
			join := prev == '\r' && r == '\n' || !prevControl && !control && (joinHangul(prevHangul, hangul) || extend || r == zwj || spacing || clusterPrepend.has(prev) ||
				linked && isConsonant || pictZWJ && isPict || ri && regional%2 == 1)
			if i > 0 && !join {
				if !yield(s[start:i]) {
					return
				}
				start = i
			}
			if ri {
				regional++
			} else {
				regional = 0
			}
			pictZWJ = pict && r == zwj
			if !extend {
				pict = isPict
			}
			switch {
			case isConsonant:
				consonant, linked = true, false
			case indicLinker.has(r):
				linked = consonant
			case r == '\u200c' || !extend && r != zwj:
				consonant, linked = false, false
			}
			prev, prevControl, prevHangul = r, control, hangul
		}
		if start < len(s) {
			yield(s[start:])
		}
	}
}
