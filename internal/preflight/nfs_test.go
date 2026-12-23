package preflight

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestNFSByteAndUnitLimits(t *testing.T) {
	for _, tc := range []struct {
		name         string
		bytes, units int
	}{
		{strings.Repeat("中", 85), 255, 85}, {strings.Repeat("中", 86), 258, 86},
		{strings.Repeat("📷", 63), 252, 126}, {strings.Repeat("📷", 64), 256, 128},
		{strings.Repeat("𠮷", 64), 256, 128}, {strings.Repeat("a", 255), 255, 255},
		{strings.Repeat("中", 255), 765, 255},
	} {
		a := checkPreview(t, tc.name, tc.name)
		risk := boolCount(tc.bytes > 255)
		if a.Errors != 0 || a.Warnings != risk || a.Longest != tc.units || a.LongestBytes != tc.bytes || a.NFSRows != risk || a.NFSPreviewRows != risk || a.Changed != 0 {
			t.Fatal(a)
		}
		if risk == 1 {
			f := a.Rows[0].Issues[0]
			if f.Rule != "nfs" || f.Part != 1 || f.Severity != "warning" || !strings.Contains(f.Text, fmt.Sprintf("%d 个 UTF-8 字节", tc.bytes)) {
				t.Fatal(f)
			}
		}
	}
}

func TestNFSComponentLiterals(t *testing.T) {
	h := strings.Repeat("中", 84)
	cam := strings.Repeat("📷", 63)
	for name, bytes := range map[string]int{
		strings.Repeat("中", 83) + ".txt": 253, h + ".md": 255, h + ".txt": 256,
		cam + ".md": 255, cam + ".jpg": 256, strings.Repeat("中", 83) + ".中文": 256,
		"." + h + "中": 256, h + "%20": 255, h + "%20x": 256, h + " .a": 255,
	} {
		a := checkPreview(t, name, name)
		if a.LongestBytes != bytes || a.NFSRows != boolCount(bytes > 255) {
			t.Fatalf("%q: %+v", name, a)
		}
	}
}

func TestNFSSegmentsNotPathTotal(t *testing.T) {
	safe := strings.Repeat("中", 85)
	path := "./" + safe + `\` + safe + "/" + safe + "/"
	if a := checkPreview(t, path, path); a.NFSRows != 0 || a.LongestBytes != 255 {
		t.Fatal(a)
	}
	long := strings.Repeat("📷", 64)
	path = `./根目录\` + long + "/子目录/" + long + ".png"
	a := checkPreview(t, path, path)
	var parts []int
	for _, f := range a.Rows[0].Issues {
		if f.Rule == "nfs" {
			parts = append(parts, f.Part)
		}
	}
	if a.NFSRows != 1 || a.NFSPreviewRows != 1 || a.LongestBytes != 260 || !slices.Equal(parts, []int{2, 4}) {
		t.Fatal(a)
	}
	long = strings.Repeat("中", 86)
	path = long + "/一.txt\n" + long + "\\二.txt\n" + long + "/" + long
	a = checkPreview(t, path, path)
	if a.NFSRows != 3 || a.NFSPreviewRows != 3 || a.Warnings != 3 || a.Changed != 0 || len(a.Rows[2].Issues) != 2 {
		t.Fatal(a)
	}
}

func TestNFSNormalizationOnly(t *testing.T) {
	for name, rule := range map[string]string{
		strings.Repeat("é", 86): "nfs-normalization", strings.Repeat("e\u0301", 86): "nfs",
		strings.Repeat("각", 29): "nfs-normalization", strings.Repeat("\u0344", 64): "nfs-normalization",
	} {
		a := checkPreview(t, name, name)
		if !slices.Equal(rules(a.Rows[0]), []string{rule}) || a.NFSRows != 1 || a.NFSPreviewRows != 1 {
			t.Fatal(a)
		}
		if strings.HasPrefix(name, "é") && !strings.Contains(a.Rows[0].Issues[0].Text, "NFC 172、NFD 258") {
			t.Error(a)
		}
	}
	if AnalyzeLines(strings.Repeat("é", 85)).NFSRows != 0 || AnalyzeLines(strings.Repeat("e\u0301", 85)).NFSRows != 0 {
		t.Fatal("255-byte normalized boundary")
	}
}

func TestNFSWindowsRepair(t *testing.T) {
	a := checkPreview(t, strings.Repeat("中", 255)+".txt", strings.Repeat("中", 251)+".txt")
	if a.Errors != 1 || a.Warnings != 0 || a.NFSRows != 1 || a.NFSPreviewRows != 1 || !slices.Equal(rules(a.Rows[0]), []string{"length", "nfs", "nfs-preview"}) {
		t.Fatal(a)
	}
	a = checkPreview(t, strings.Repeat("a", 256), strings.Repeat("a", 255))
	if a.NFSPreviewRows != 0 || !slices.Equal(rules(a.Rows[0]), []string{"length", "nfs"}) {
		t.Fatal(a)
	}
	clean := strings.Repeat("中", 85)
	for _, suffix := range []string{".", "\u202e"} {
		a = checkPreview(t, clean+suffix, clean)
		if a.NFSRows != 1 || a.NFSPreviewRows != 0 || a.Errors != boolCount(suffix == ".") {
			t.Fatal(a)
		}
	}
}

func TestNFSSuffixIntroducesRisk(t *testing.T) {
	h := strings.Repeat("中", 84)
	raw := h + "A\n" + h + "a"
	a := checkPreview(t, raw, raw+" (2)")
	if a.NFSRows != 0 || a.NFSPreviewRows != 1 || !slices.Equal(rules(a.Rows[1]), []string{"case", "nfs-preview"}) || !strings.Contains(a.Rows[1].Issues[1].Text, "257 个 UTF-8 字节") {
		t.Fatal(a)
	}
	a = AnalyzeLines(h + "A/X\n" + h + "a/Y\n" + h + "a/Z")
	if a.NFSPreviewRows != 2 || a.Rows[2].Issues[1].Part != 1 {
		t.Fatal(a)
	}
}

func TestNFSEmojiClusters(t *testing.T) {
	for cluster, bytes := range map[string]int{"👨‍👩‍👧‍👦": 25, "🇨🇳": 8, "🌤️": 7, "⚙️": 6, "👍🏽": 8} {
		before := strings.Repeat(cluster, 255/bytes)
		if MeasureComponent(cluster).RawUTF8 != bytes || AnalyzeLines(before).NFSRows != 0 || checkPreview(t, before+cluster, before+cluster).NFSRows != 1 {
			t.Fatalf("cluster %q", cluster)
		}
	}
}

func TestNFSPrefixIncludesExactBoundary(t *testing.T) {
	short := strings.Repeat("中", 85)
	raw := "相册/" + short + "\n相册\\" + short + "甲\n./相册/" + short + "乙"
	a := checkPreview(t, raw, raw)
	if a.LongestBytes != 258 || a.NFSRows != 2 || a.NFSPreviewRows != 2 || a.NFSPrefixRows != 3 || a.NFSPreviewPrefixRows != 3 || a.Changed != 0 || a.Errors != 0 || a.Warnings != 3 {
		t.Fatal(a)
	}
	for _, row := range a.Rows {
		f := row.Issues[0]
		if f.Rule != "nfs-prefix" || f.Part != 2 || !strings.Contains(f.Text, "高风险") || slices.ContainsFunc(row.Issues[1:], Finding.highRisk) {
			t.Error(row)
		}
	}
	long := strings.Repeat("📷", 63) + "..."
	a = AnalyzeLines(long + "长.pdf\n" + long + "短.pdf")
	if a.NFSPrefixRows != 2 || a.NFSPreviewPrefixRows != 2 {
		t.Fatal(a)
	}
}

func TestNFSPrefixExactParentAndDistinctNames(t *testing.T) {
	s := strings.Repeat("中", 85)
	b := strings.Repeat("中", 84) + "aa"
	for _, raw := range []string{
		"甲/" + s + "\n乙/" + s + "甲", "甲/目录/" + s + "甲\n甲/其他/" + s + "乙",
		"A/" + s + "甲\na/" + s + "乙", "é/" + s + "甲\ne\u0301/" + s + "乙",
		s + "甲\n" + s + "甲", s + "/a\n" + s + "/b", b + "\n" + b + "乙",
		strings.Repeat("é", 128) + "\n" + strings.Repeat("e\u0301", 128),
	} {
		a := AnalyzeLines(raw)
		if a.NFSPrefixRows != 0 || a.NFSPreviewPrefixRows != 0 {
			t.Fatal(a)
		}
		for _, row := range a.Rows {
			if slices.ContainsFunc(row.Issues, Finding.highRisk) {
				t.Error(row)
			}
		}
	}
}

func TestNFSPrefixPropagationAndPriority(t *testing.T) {
	s := strings.Repeat("中", 85)
	raw := "根/" + s + "/甲\n根/" + s + "/乙\n根/" + s + "甲/子目录/一\n其他/" + s + "甲/子目录/一"
	a := checkPreview(t, strings.Repeat("PRN.txt\n", 26)+raw, strings.Repeat("_PRN.txt\n", 26)+raw)
	if a.NFSPrefixRows != 3 || a.NFSPreviewPrefixRows != 3 || a.Rows[3].Line != 1 || a.Rows[29].Line != 30 {
		t.Fatal(a)
	}
	for i, row := range a.Rows[:3] {
		if row.Line != 27+i || row.Issues[0].Part != 2 || row.Issues[0].Rule != "nfs-prefix" || slices.ContainsFunc(row.Issues[1:], Finding.highRisk) {
			t.Error(row)
		}
	}
}

func TestNestedPrefixIssueOrder(t *testing.T) {
	s := strings.Repeat("中", 85)
	raw := s + "/" + s + "\n" + s + "甲/" + s + "\n" + s + "/" + s + "甲"
	a := checkPreview(t, raw, raw)
	if a.NFSPrefixRows != 3 || a.NFSPreviewPrefixRows != 3 || a.Rows[0].Issues[0].Part != 2 || a.Rows[0].Issues[1].Part != 1 {
		t.Fatal(a)
	}
}

func TestNFSPrefixInsideScalar(t *testing.T) {
	for _, tt := range [][4]string{
		{strings.Repeat("a", 254), "中", "今", "机"},
		{strings.Repeat("a", 253), "中", "丰", "今"},
		{strings.Repeat("中", 84), "📷", "📸", "𠮷"},
	} {
		x, y, z := tt[0]+tt[1], tt[0]+tt[2], tt[0]+tt[3]
		if x[:255] != y[:255] || x[:255] == z[:255] {
			t.Fatal("invalid byte-prefix fixture")
		}
		raw := x + "\n" + y + "\n" + z
		a := checkPreview(t, raw, raw)
		if a.NFSPrefixRows != 2 || a.NFSPreviewPrefixRows != 2 {
			t.Fatal(a)
		}
		for _, row := range a.Rows {
			if slices.Contains(rules(row), "nfs-prefix") != (row.Line <= 2) {
				t.Error(row)
			}
		}
	}
}

func TestNFSPreviewOnlyPrefix(t *testing.T) {
	h := strings.Repeat("中", 85)
	a := AnalyzeLines("?" + h + "甲\n_" + h + "乙")
	if a.NFSPrefixRows != 0 || a.NFSPreviewPrefixRows != 2 {
		t.Fatal(a)
	}
	for _, row := range a.Rows {
		if row.Issues[0].Rule != "nfs-preview-prefix" {
			t.Error(row)
		}
	}
	x := strings.Repeat("x", 255)
	a = AnalyzeLines(x + "\n" + x + "甲")
	if a.NFSPrefixRows != 2 || a.NFSPreviewPrefixRows != 0 {
		t.Fatal(a)
	}
	for _, row := range a.Rows {
		if row.Issues[0].Rule != "nfs-prefix" {
			t.Error(row)
		}
	}
}

func TestNFSLargeCollisionGroup(t *testing.T) {
	var lines []string
	for i := range 500 {
		lines = append(lines, fmt.Sprintf("%s%d", strings.Repeat("中", 85), i))
	}
	raw := strings.Join(lines, "\n")
	a := checkPreview(t, raw, raw)
	if a.NFSPrefixRows != 500 || a.NFSPreviewPrefixRows != 500 || a.Changed != 0 {
		t.Fatal(a.NFSPrefixRows, a.NFSPreviewPrefixRows, a.Changed)
	}
	for _, row := range a.Rows {
		if !slices.Equal(rules(row), []string{"nfs-prefix", "nfs"}) {
			t.Error(row)
		}
	}
}
