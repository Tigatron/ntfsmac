package preflight

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}

func rules(row PathRow) []string {
	var result []string
	for _, f := range row.Issues {
		result = append(result, f.Rule)
	}
	return result
}

func checkPreview(t *testing.T, input, want string) Analysis {
	t.Helper()
	a := AnalyzeLines(input)
	if a.Preview == nil || *a.Preview != want {
		t.Fatalf("input %q: %+v, want preview %q", input, a, want)
	}
	return a
}

func TestRelativeNames(t *testing.T) {
	input := "相册/中文 路径/我家 👨‍👩‍👧‍👦.jpg\n資料\\藍天 2026\\工作檔案.pdf\n📷/夏の写真 100%20.png\n.hidden\n leading.name\n文件\u00a0"
	a := checkPreview(t, input, input)
	if len(a.Rows) != 6 || a.Errors+a.Warnings+a.Changed != 0 {
		t.Fatalf("clean paths: %+v", a)
	}
	input = "./中文\\2026/图 表.png\n.\\临时\\\n订货/2026/四月/\n./.\\./原文"
	checkPreview(t, input, input)
	checkPreview(t, "素材\\片头?.mov\n目录/文本*.txt", "素材\\片头_.mov\n目录/文本_.txt")
	a = checkPreview(t, "\r\n\r\n中文\r\n工作/旧文件. \r\n\r\n", "中文\n工作/旧文件")
	if len(a.Rows) != 2 || a.Rows[1].Line != 4 || a.Rows[1].Raw != "工作/旧文件. " || a.Errors != 1 {
		t.Fatalf("line numbering: %+v", a)
	}
}

func TestWindowsDevicesAndConsole(t *testing.T) {
	for _, item := range []string{"CON", "prN", "AUX.txt", "nul.tar.gz", "Com1.dat", "LPT1", "COM9.", "lpt9.bak", "COM¹", "Com².mov", "lpt³.abc", `dir\NUL .txt`, "素材/NUL."} {
		a := AnalyzeLines(item)
		if !slices.Contains(rules(a.Rows[0]), "device") || a.Preview == nil || !strings.Contains(*a.Preview, "_") || AnalyzeLines(*a.Preview).Errors != 0 {
			t.Errorf("device %q: %+v", item, a)
		}
	}
	for _, name := range []string{"auxiliary", "CONTEXT", "com10", "LPT100", "foo.CON", "普通.txt", "LPT⁴", "资料 02", "中.文", ".CON", "%20", "COM⑴"} {
		if a := checkPreview(t, name, name); a.Errors != 0 {
			t.Errorf("false positive: %q", name)
		}
	}
	for _, name := range []string{"CONIN$", "conout$.txt"} {
		if a := checkPreview(t, name, "_"+name); a.Warnings != 1 || a.Rows[0].Issues[0].Rule != "console" {
			t.Errorf("console: %+v", a)
		}
	}
}

func TestWindowsSymbolsControlsAndTail(t *testing.T) {
	for raw, want := range map[string]string{
		"a.": "a", "a .  .": "a", "...": "_", "  ": "_", ".env ": ".env", `目录. \分支. `: `目录\分支`, "中文 。": "中文 。",
	} {
		checkPreview(t, raw, want)
	}
	a := checkPreview(t, "目录/a<>:\"|?*\t\x00\x1f.txt", "目录/a__________.txt")
	if a.Errors != 1 || a.Rows[0].Issues[0].Rule != "symbol" || !strings.Contains(a.Rows[0].Issues[0].Text, "U+0000") {
		t.Fatal(a)
	}
	for _, c := range "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069" {
		a := checkPreview(t, "a"+string(c)+".txt", "a.txt")
		if a.Warnings != 1 || a.Rows[0].Issues[0].Rule != "bidi" {
			t.Errorf("bidi %U: %+v", c, a)
		}
	}
}

func TestRejectedPathShapes(t *testing.T) {
	for _, bad := range []string{"/绝对路径", "/", `\\server\dir`, `Z:\foo`, "X:relative", "file:///Volumes/项目", "https://a/b", "../outside", "dir/../x", ".", "dir/.", "foo//bar", `foo\\bar`, "foo//", "./", "./D:/文档", "x\xed\xa0\x80", "\xed\xbf\xbf", "bad\xff", "\xc0\xaf", "\xf0\x90", strings.Repeat("目录/", 256) + "终点"} {
		a := AnalyzeLines("normal.txt\n" + bad)
		if a.Preview != nil || a.Errors != 1 || a.Rows[1].Issues[0].Rule != "input" || a.Rows[1].Suggestion != nil {
			t.Errorf("accepted %q: %+v", bad, a)
		}
	}
	for _, invalid := range []string{"\xed\xa0\x80", "\xff"} {
		a := AnalyzeLines(strings.Repeat("中", 85) + invalid)
		if a.Errors != 1 || a.NFSRows != 0 || a.LongestBytes != 0 || a.Preview != nil {
			t.Fatal(a)
		}
	}
	if a := AnalyzeLines("a/..//foo"); !strings.Contains(a.Rows[0].Issues[0].Text, "空段") {
		t.Fatal(a)
	}
	checkPreview(t, "�", "�")
}

func TestSiblingRepairs(t *testing.T) {
	for _, tc := range []struct{ input, want, rule string }{
		{"图像/A.PNG\n图像\\a.png\n其他/a.png", "图像/A.PNG\n图像\\a (2).png\n其他/a.png", "case"},
		{"备份/Café.png\n备份/Cafe\u0301.png\n组合/Cafe\u0301.png", "备份/Café.png\n备份/Cafe\u0301 (2).png\n组合/Cafe\u0301.png", "unicode"},
		{"资料/NUL/一.txt\n资料/NUL/二.txt\n资料/_NUL/三.txt\n资料/_NUL (2)/四.txt", "资料/_NUL (3)/一.txt\n资料/_NUL (3)/二.txt\n资料/_NUL/三.txt\n资料/_NUL (2)/四.txt", "repair"},
		{"Root/a.txt\nroot/b.txt\nroot/c.txt", "Root/a.txt\nroot (2)/b.txt\nroot (2)/c.txt", "case"},
		{"foo?.txt\nfoo_.txt\nfoo_ (2).txt\nFoo*.txt", "foo_ (3).txt\nfoo_.txt\nfoo_ (2).txt\nFoo_ (4).txt", "repair"},
		{"Straße\nSTRASSE", "Straße\nSTRASSE (2)", "case"},
	} {
		a := checkPreview(t, tc.input, tc.want)
		if !slices.Contains(rules(a.Rows[0]), tc.rule) {
			t.Fatal(a)
		}
	}
	checkPreview(t, "e\u0301文档.txt", "e\u0301文档.txt")
	dup := "a/b\n.\\a\\b\na/b"
	a := checkPreview(t, dup, dup)
	if a.Warnings != 2 || a.Changed != 0 || a.Rows[1].Issues[0].Rule != "duplicate" {
		t.Fatal(a)
	}
}

func TestInputAndLegacyPathLimits(t *testing.T) {
	if InputUTF16Limit != 65536 || RowLimit != 500 || MaxComponentsPerRow != 256 || OldPathUTF16Limit != 260 || UTF16ComponentLimit != 255 || NFSByteLimit != 255 {
		t.Fatal("unexpected limits")
	}
	if AnalyzeLines("\n\n").Preview != nil || AnalyzeLines(strings.Repeat("a\n", 500)).Limit != "" || !strings.Contains(AnalyzeLines(strings.Repeat("a\n", 501)).Limit, "500") {
		t.Fatal("line limits")
	}
	for _, name := range []string{strings.Repeat("a", 65537), strings.Repeat("📷", 32768) + "b"} {
		if a := AnalyzeLines(name); !strings.Contains(a.Limit, "65,536") || a.Preview != nil || len(a.Rows) != 0 {
			t.Fatalf("input truncated: %+v", a)
		}
	}
	if AnalyzeLines(strings.Repeat(" ", 65535)+"b").Limit != "" || AnalyzeLines(strings.Repeat("目录/", 255)+"终点").Preview == nil {
		t.Fatal("exact limit rejected")
	}
	for _, n := range []int{128, 129} {
		path := strings.Repeat("B", 130) + "/" + strings.Repeat("C", n)
		a := checkPreview(t, path, path)
		if a.Errors != 0 || a.Warnings != n-128 || (n == 129 && !slices.Equal(rules(a.Rows[0]), []string{"oldpath"})) {
			t.Fatal(a)
		}
	}
}

func TestClippingAndNumberedExtensions(t *testing.T) {
	checkPreview(t, strings.Repeat("📷", 128), strings.Repeat("📷", 127))
	checkPreview(t, strings.Repeat("a", 300)+".docx", strings.Repeat("a", 250)+".docx")
	checkPreview(t, "a"+strings.Repeat("\u0301", 300)+".gif", "_.gif")
	for _, cluster := range []string{"👨‍👩‍👧‍👦", "🇨🇳", "👁️‍🗨️", "e\u0301\u0302\u0303"} {
		prefix := strings.Repeat("字", 248)
		checkPreview(t, prefix+cluster+".jpg", prefix+".jpg")
	}
	base := strings.Repeat("杭州", 132)
	a := AnalyzeLines(fmt.Sprintf("%sx.txt\n%sy.txt\n%sz.txt", base, base, base))
	if a.Preview == nil || AnalyzeLines(*a.Preview).Changed != 0 {
		t.Fatal(a)
	}
	unique := map[string]bool{}
	for _, x := range strings.Split(*a.Preview, "\n") {
		if unique[x] || utf16Length(x) > 255 || !strings.HasSuffix(x, ".txt") {
			t.Errorf("bad clip %q", x)
		}
		unique[x] = true
	}
}

func TestSeededMixedPathRepairs(t *testing.T) {
	pick := picker(0x251213)
	names := []string{"档案", "工作 🌐", "Foo", "foo", "foo (2)", "Foo. ", "a*", "a?", "a_", "a_ (2)", "CON", "_CON", "Lpt¹", "b\u202e", "\x18", "📷", "Café", "Cafe\u0301", "...", ".hidden", strings.Repeat("文件", 135)}
	for batch := range 80 {
		var items []string
		for range 34 {
			var parts []string
			for range 1 + pick(3) {
				parts = append(parts, names[pick(len(names))])
			}
			items = append(items, strings.Join(parts, []string{"/", `\`}[pick(2)]))
		}
		a := AnalyzeLines(strings.Join(items, "\n"))
		if a.Preview == nil {
			t.Fatalf("batch %d rejected", batch)
		}
		after := checkPreview(t, *a.Preview, *a.Preview)
		if after.Errors != 0 || after.Changed != 0 {
			t.Fatalf("unstable batch %d: %+v", batch, after)
		}
	}
}
