package preflight

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

func TestComponentBoundaries(t *testing.T) {
	for _, tt := range []struct {
		glyph        string
		bytes, units int
	}{
		{"中", 3, 1}, {"臺", 3, 1}, {"𠮷", 4, 2}, {"📷", 4, 2}, {"é", 2, 1}, {"e\u0301", 3, 2},
		{"A", 1, 1}, {" ", 1, 1}, {"🇹🇼", 8, 4}, {"🧑‍💻", 11, 5},
	} {
		for i := 1; i <= 260; i++ {
			name := strings.Repeat(tt.glyph, i)
			w := MeasureComponent(name)
			f := flags(name, w)
			if w.RawUTF8 != tt.bytes*i || w.UTF16Units != tt.units*i || f["bytes"] != (tt.bytes*i > 255) || f["boundary"] != (tt.bytes*i == 255) || f["units"] != (tt.units*i > 255) {
				t.Fatalf("%q × %d: %+v, %v", tt.glyph, i, w, f)
			}
		}
	}
}

func TestCanonicalMeasurements(t *testing.T) {
	for _, tc := range []struct {
		name string
		want ComponentWidths
	}{
		{"", ComponentWidths{}}, {"abc.txt", ComponentWidths{7, 7, 7, 7}},
		{strings.Repeat("é", 86), ComponentWidths{172, 172, 258, 86}},
		{strings.Repeat("e\u0301", 86), ComponentWidths{258, 172, 258, 172}},
		{strings.Repeat("각", 29), ComponentWidths{87, 87, 261, 29}},
		{strings.Repeat("\u0344", 64), ComponentWidths{128, 256, 256, 64}},
		{strings.Repeat("\u0344", 30) + "\u034f" + strings.Repeat("\u0344", 30), ComponentWidths{122, 242, 242, 61}},
		{"e" + strings.Repeat("\u0301", 31) + "\u0327", ComponentWidths{65, 64, 65, 33}},
		{"x" + strings.Repeat("\u0301", 400) + ".txt", ComponentWidths{805, 805, 805, 405}},
	} {
		if got := MeasureComponent(tc.name); got != tc.want {
			t.Fatalf("%q: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func picker(seed uint32) func(int) int {
	return func(n int) int {
		seed = seed*1664525 + 1013904223
		return int(seed % uint32(n))
	}
}

func TestSeededNodeWidths(t *testing.T) {
	pick := picker(0x1320aa05)
	glyphs := []string{"中", "文", "𠮷", "a", " ", ".", "é", "e\u0301", "각", "ô", "🇨🇳", "👨‍👩‍👧‍👦", "㍿", "\u212b", "\u0344", "📷"}
	digest := sha256.New()
	risky := 0
	for n := 0; n < 1200; n++ {
		var text strings.Builder
		for range 1 + pick(100) {
			text.WriteString(glyphs[pick(len(glyphs))])
		}
		raw := text.String() + "x"
		w := MeasureComponent(raw)
		want := ComponentWidths{len(raw), len(norm.NFC.Bytes([]byte(raw))), len(norm.NFD.Bytes([]byte(raw))), len(utf16.Encode([]rune(raw)))}
		if w != want {
			t.Fatalf("case %d: got %v, want %v", n, w, want)
		}
		fmt.Fprintf(digest, "%d,%d,%d,%d\n", w.RawUTF8, w.NFCUTF8, w.NFDUTF8, w.UTF16Units)
		path := "目录/" + raw
		a := AnalyzeLines(path)
		if a.NFSRows != boolCount(max(want.RawUTF8, want.NFCUTF8, want.NFDUTF8) > 255) || a.LongestBytes != max(6, len(raw)) || want.UTF16Units <= 255 && (a.Preview == nil || *a.Preview != path) {
			t.Fatalf("case %d: %v, %+v", n, w, a)
		}
		risky += a.NFSRows
	}
	// Independent Node/ICU oracle for all 1,200 tuples in order. Each line is
	// Buffer.byteLength(raw), byteLength(NFC), byteLength(NFD), raw.length.
	if got := fmt.Sprintf("%x", digest.Sum(nil)); got != "d322fa02b927f52f2deb31e7092dbf86d9067e776b2a69912a55cb4aadcef19c" || risky != 588 {
		t.Fatalf("Node widths disagree: %s, %d at risk", got, risky)
	}
}

func TestGraphemeBoundaries(t *testing.T) {
	for _, cluster := range []string{"📷", "𠮷", "👨‍👩‍👧‍👦", "🇨🇳", "👍🏽", "👁️‍🗨️", "🌤️", "⚙︎", "e\u0301\u0302\u0303", "a\u20dd", "1️⃣", "👩🏽‍💻", "❤️‍🔥", "🍄‍🟫", "한", "क्क", "\r\n"} {
		if got := slices.Collect(graphemes(cluster + cluster)); !slices.Equal(got, []string{cluster, cluster}) {
			t.Errorf("split %q into %q", cluster, got)
		}
		start := strings.Repeat("字", 252-utf16Length(cluster))
		if got := fitWindows(start+cluster+".jpg", ""); got != start+".jpg" {
			t.Errorf("split cluster %q at Windows limit: %q", cluster, got)
		}
	}
	if got := slices.Collect(graphemes("🇨🇳🇹🇼🇯")); !slices.Equal(got, []string{"🇨🇳", "🇹🇼", "🇯"}) {
		t.Fatalf("regional pairs: %q", got)
	}
}
