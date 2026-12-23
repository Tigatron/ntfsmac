package preflight

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func analyzePaths(t *testing.T, paths ...string) Plan {
	t.Helper()
	entries := make([]InputEntry, len(paths))
	for i, path := range paths {
		entries[i].Path = path
	}
	plan, err := AnalyzeEntries(entries)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestDirectoryReservedAndSyntax(t *testing.T) {
	devices := []string{"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"}
	for _, digit := range "123456789¹²³" {
		devices = append(devices, "COM"+string(digit), "LPT"+string(digit))
	}
	for _, token := range devices {
		for _, suffix := range []string{"", ".txt", " .foo.bar", "...", " .txt"} {
			name := strings.ToLower(token) + suffix
			if !reserved(name) || !flags(name, MeasureComponent(name))["reserved"] {
				t.Errorf("missed device %q", name)
			}
		}
	}
	for _, token := range []string{"COM0", "COM10", "XLPT1", "LPT1-name", "控制台", "CONTOUR", "NUL文件", "Con_", "._CON", "%20", "全角？"} {
		if reserved(token) {
			t.Errorf("false positive %q", token)
		}
	}
	for _, r := range `<>:"\|?*` {
		row := analyzePaths(t, "测"+string(r)+"试").Rows[0]
		if !slices.Equal(row.Findings, []string{"syntax"}) {
			t.Error(row)
		}
	}
}

func TestDirectoryControlDisplay(t *testing.T) {
	for _, ch := range "\n\t\u202e\u2069\u001b\u0085\ufeff\u2028\u2029\u200b\u061c\u007f" {
		name := "a" + string(ch) + "b"
		r := analyzePaths(t, name).Rows[0]
		if !slices.Contains(r.Findings, "control") || strings.ContainsFunc(r.Component, invisible) || r.Relative != fmt.Sprintf(`a\u{%04X}b`, ch) {
			t.Error(r)
		}
	}
	if printable(`x\u{000A}`) == printable("x\n") || printable("文%20 案") != "文%20 案" {
		t.Fatal("lossy display")
	}
}

func TestSampleAndJSON(t *testing.T) {
	plan, err := AnalyzeSample()
	if err != nil {
		t.Fatal(err)
	}
	want := Summary{Scanned: 20, Directories: 4, Risk: 11, Regular: 8, OnLimit: 2, Long: 3, SamePrefix: 3, ChangedLength: 1, Planned: 10, Review: 1, MaxBytes: 262}
	if !plan.Sample || plan.Summary != want {
		t.Fatalf("summary %+v, want %+v", plan.Summary, want)
	}
	for i, r := range plan.Rows {
		if r.ID != i+1 || (r.Proposed != nil) != (r.Risky() && !r.Incomplete()) {
			t.Error(r)
		}
	}
	for includeSafe, count := range map[bool]int{false: 12, true: 20} {
		data, err := json.Marshal(plan.Report(includeSafe))
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Format    string           `json:"format"`
			Scope     string           `json:"scope"`
			Example   bool             `json:"example"`
			Threshold int              `json:"threshold_utf8"`
			Rows      []map[string]any `json:"rows"`
		}
		if err := json.Unmarshal(data, &result); err != nil || len(result.Rows) != count || !result.Example || result.Format != "ntfs-name-preflight.1" || result.Scope != "descendants-only" || result.Threshold != 255 {
			t.Fatalf("unexpected report: %v %s", err, data)
		}
		if _, ok := result.Rows[0]["raw_component_base64"]; !ok {
			t.Fatal("missing raw_component_base64")
		}
	}
}

func TestDirectoryByteGroups(t *testing.T) {
	p := strings.Repeat("中", 85)
	rows := analyzePaths(t, "A/"+p, "A/"+p+"甲", "B/"+p+"乙", "C/"+p).Rows
	for i, want := range [][]string{{"prefix", "boundary"}, {"prefix", "bytes"}, {"bytes"}, {"boundary"}} {
		if !slices.Equal(rows[i].Findings, want) || (rows[i].Proposed == nil) != (i == 3) {
			t.Fatal(rows[i])
		}
	}
	if !slices.Equal(rows[0].PeerIDs, []int{2}) || len(rows[2].PeerIDs) != 0 {
		t.Error(rows)
	}
	p = strings.Repeat("a", 254)
	rows = analyzePaths(t, p+"中", p+"丙", p+"📷", p+"𠮷").Rows
	for i, peer := range []int{2, 1, 4, 3} {
		if !slices.Equal(rows[i].PeerIDs, []int{peer}) {
			t.Fatal(rows[i])
		}
	}
}

func TestDirectoryBoundedPeers(t *testing.T) {
	var names []string
	for i := range 50 {
		names = append(names, "A/"+strings.Repeat("中", 85)+strconv.Itoa(i+1))
	}
	plan := analyzePaths(t, names...)
	if plan.Summary.SamePrefix != 50 || plan.Summary.Planned != 50 {
		t.Fatal(plan.Summary)
	}
	used := map[string]bool{}
	for _, r := range plan.Rows {
		if len(r.PeerIDs) != 8 || r.PeerCount != 49 || slices.Contains(r.PeerIDs, r.ID) || r.Proposed == nil || used[fold(*r.Proposed)] {
			t.Fatal(r)
		}
		used[fold(*r.Proposed)] = true
	}
}

func TestDirectoryCaseFolding(t *testing.T) {
	rows := analyzePaths(t, "logo", "Logo", "LOGO.", "名/Logo", "名/logo", "不同/Logo", "é", "e\u0301").Rows
	for i, ids := range [][]int{{2, 3}, {1, 3}, {1, 2}, {5}, {4}, {}, {8}, {7}} {
		if !slices.Equal(rows[i].PeerIDs, ids) || slices.Contains(rows[i].Findings, "fold") != (len(ids) > 0) {
			t.Error(rows[i])
		}
	}
	if rows[6].RawComponentBase64 == rows[7].RawComponentBase64 || len(rows[5].Findings) != 0 {
		t.Fatal(rows)
	}
}

func TestDirectoryInvalidBytes(t *testing.T) {
	bad := "\xf0\x80\xae"
	row := analyzePaths(t, "目录/"+bad).Rows[0]
	if !row.Incomplete() || !slices.Equal(row.Findings, []string{"invalid"}) || row.Component != "⟨HEX F080AE⟩" || row.Relative != "目录/⟨HEX F080AE⟩" || row.Proposed != nil || row.Counts != nil || row.RawComponentBase64 != base64.StdEncoding.EncodeToString([]byte(bad)) {
		t.Fatal(row)
	}
	prefix := strings.Repeat("a", 255)
	p := analyzePaths(t, prefix, prefix+bad)
	if p.Summary.SamePrefix != 2 || !slices.Equal(p.Rows[1].Findings, []string{"prefix", "invalid"}) || p.Rows[1].Proposed != nil {
		t.Fatal(p)
	}
}

func TestDirectoryUnknownStates(t *testing.T) {
	for _, issue := range []string{"invalid", "changed", "offline", "mount", "linked", "special", "inaccessible"} {
		plan, err := AnalyzeEntries([]InputEntry{{Path: "CON.txt", Kind: File, Problem: issue}})
		if err != nil || plan.Summary.Review != 1 || plan.Summary.Planned != 0 || !slices.Equal(plan.Rows[0].Findings, []string{"reserved", issue}) {
			t.Fatalf("%s: %v %+v", issue, err, plan)
		}
	}
}

func TestDirectoryUnicodeProposals(t *testing.T) {
	for _, part := range []string{"中文 繁體", "𠀀名", "🇬🇧", "👩🏽‍💻", "👨‍👩‍👦", "🍄‍🟫", "❤️‍🔥", "é", "e\u0301", "한", "각", "𝔸", "😀", "字", "𠮷野家", "石𪚥", "हिन्दी", "ภาษาไทย", "العَرَبِيَّةُ", "️🪶", "漢字a\u0301\u0321", "%20", "伊甸·新稿(3)"} {
		for _, count := range []int{1, 2, 5, 10, 20, 32, 63, 64, 80, 85, 86, 128} {
			original := strings.Repeat(part, count) + ".jpg"
			if len(original) > 4096 {
				continue
			}
			r := analyzePaths(t, original).Rows[0]
			decoded, err := base64.StdEncoding.DecodeString(r.RawComponentBase64)
			if err != nil || string(decoded) != original {
				t.Fatalf("lost original bytes: %q", original)
			}
			if r.Proposed == nil {
				if r.Counts.atRisk() || r.Counts.UTF16Units > 255 {
					t.Fatal(r)
				}
				continue
			}
			candidate := *r.Proposed
			w := MeasureComponent(candidate)
			hash := sha256.Sum256([]byte(original))
			suffix := fmt.Sprintf("-%x.jpg", hash[:5])
			head, ok := strings.CutSuffix(candidate, suffix)
			if !ok || w.maxBytes() > 244 || w.UTF16Units > 244 || len(flags(candidate, w)) > 0 || strings.Contains(candidate, "�") || head != "文件" && !strings.HasPrefix(original, head) {
				t.Fatalf("unsafe proposal %q for %q", candidate, original)
			}
		}
	}
}

func TestDirectoryStableProposals(t *testing.T) {
	for _, name := range []string{"NUL.txt", "CON. ", " .", "aux ", "LPT³.dat", "问?号.jpg", "有\u2066控制符", "带\t制表符", `C\.txt`, strings.Repeat("中", 255) + ".md", strings.Repeat("📷", 64), "x" + strings.Repeat("\u0301", 400) + ".txt"} {
		one := analyzePaths(t, name).Rows[0].Proposed
		if one == nil || len(flags(*one, MeasureComponent(*one))) != 0 {
			t.Fatalf("bad proposal for %q", name)
		}
		two := analyzePaths(t, name, *one).Rows[0].Proposed
		three := analyzePaths(t, *one, name).Rows[1].Proposed
		if two == nil || three == nil || *two == *one || *two != *three {
			t.Errorf("collision for %q", name)
		}
	}
	names := []string{"A/CON", ".file", "foo/正常.txt", "foo/Bad?name", "foo/Logo", "foo/logo"}
	byPath := func() map[string]string {
		out := make(map[string]string)
		for _, r := range analyzePaths(t, names...).Rows {
			if r.Proposed != nil {
				out[r.Relative] = *r.Proposed
			}
		}
		return out
	}
	first := byPath()
	slices.Reverse(names)
	if !maps.Equal(first, byPath()) {
		t.Fatal("input ordering changed proposals")
	}
}

func TestDirectoryInputValidation(t *testing.T) {
	for _, path := range []string{"", "/abc", ".", "..", "a/..", "a/./b", "a/b/", "a//b", "ab\x00c"} {
		if _, err := AnalyzeEntries([]InputEntry{{Path: path}}); err != ErrChanged {
			t.Errorf("%q: %v", path, err)
		}
	}
	if _, err := AnalyzeEntries([]InputEntry{{Path: "abc"}, {Path: "abc"}}); err != ErrChanged {
		t.Errorf("duplicate: %v", err)
	}
}

func TestDirectoryInventoryLimits(t *testing.T) {
	for _, entries := range [][]InputEntry{
		{{Path: strings.Repeat("界", 1450)}}, make([]InputEntry, 100001),
		{{Path: strings.Repeat("a/", 96) + "d", Kind: Directory}},
	} {
		if _, err := AnalyzeEntries(entries); err != ErrLimitExceeded {
			t.Fatalf("limit: %v", err)
		}
	}
	entries := make([]InputEntry, 8193)
	base := strings.Repeat("a", 4092)
	for i := range entries {
		entries[i].Path = base + fmt.Sprintf("%04d", i)
	}
	if _, err := AnalyzeEntries(entries); err != ErrLimitExceeded {
		t.Fatalf("32 MiB path budget: %v", err)
	}
}
