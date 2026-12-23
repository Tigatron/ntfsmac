package preflight

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

const (
	InputUTF16Limit     = 65536
	RowLimit            = 500
	MaxComponentsPerRow = 256
	OldPathUTF16Limit   = 260
)

type Finding struct {
	Severity string `json:"severity"`
	Rule     string `json:"rule"`
	Text     string `json:"text"`
	Part     int    `json:"part,omitempty"`
}

type PathRow struct {
	Line       int       `json:"line"`
	Raw        string    `json:"raw"`
	Suggestion *string   `json:"suggestion"`
	Issues     []Finding `json:"issues"`
	Severity   string    `json:"severity"`
}

type Analysis struct {
	Rows                 []PathRow `json:"rows"`
	Preview              *string   `json:"preview"`
	Changed              int       `json:"changed"`
	Errors               int       `json:"errors"`
	Warnings             int       `json:"warnings"`
	Longest              int       `json:"longest"`
	LongestBytes         int       `json:"longest_bytes"`
	NFSRows              int       `json:"nfs_rows"`
	NFSPreviewRows       int       `json:"nfs_preview_rows"`
	NFSPrefixRows        int       `json:"nfs_prefix_rows"`
	NFSPreviewPrefixRows int       `json:"nfs_preview_prefix_rows"`
	Limit                string    `json:"limit"`
}

func warning(rule, text string) Finding { return Finding{Severity: "warning", Rule: rule, Text: text} }
func problem(rule, text string) Finding { return Finding{Severity: "error", Rule: rule, Text: text} }

var (
	deviceName  = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|(COM|LPT)[1-9¹²³])$`)
	consoleName = regexp.MustCompile(`(?i)^CON(IN|OUT)\$$`)
	absolute    = regexp.MustCompile(`^([\\/]|[a-zA-Z]:|[a-zA-Z][a-zA-Z0-9+.-]*://)`)
)

const forbidden = `<>:"|?*`

func bidi(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

func trimTail(s string) string { return strings.TrimRight(s, " .") }

func stem(s string) string {
	base, _, _ := strings.Cut(s, ".")
	return trimTail(base)
}

func reserved(s string) bool {
	base := stem(s)
	return deviceName.MatchString(base) || consoleName.MatchString(base)
}

func windowsKey(s string) string {
	return canonical(cases.Upper(language.Und).String(canonical(s, norm.NFC)), norm.NFC)
}

// Only the Windows UTF-16 limit may shorten a pasted name. The transport
// check runs later and must not affect this preview.
func fitWindows(value, suffix string) string {
	head, ext := value, ""
	if i := strings.LastIndexByte(value, '.'); i > 0 && utf16Length(value[i:]) <= 32 {
		head, ext = value[:i], value[i:]
	}
	budget := UTF16ComponentLimit - utf16Length(suffix) - utf16Length(ext)
	if utf16Length(head) > budget {
		end := 0
		for cluster := range graphemes(head) {
			budget -= utf16Length(cluster)
			if budget < 0 {
				break
			}
			end += len(cluster)
		}
		head = trimTail(head[:end])
		if head == "" {
			head = "_"
		}
	}
	result := head + suffix + ext
	if reserved(result) {
		return fitWindows("_"+result, "")
	}
	return result
}

// One node per distinct raw component in a parent. The ordered slice keeps
// first-seen spelling and peer selection deterministic across map iterations.
type branch struct {
	byName map[string]*part
	items  []*part
}

type part struct {
	raw, fixed                         string
	line, terminal                     int
	widths                             ComponentWidths
	issues                             []Finding
	previewRisk, prefix, previewPrefix bool
	children                           branch
}

func (b *branch) child(raw string, line int) *part {
	if p := b.byName[raw]; p != nil {
		return p
	}
	if b.byName == nil {
		b.byName = make(map[string]*part)
	}
	p := &part{raw: raw, line: line, widths: MeasureComponent(raw)}
	b.byName[raw] = p
	b.items = append(b.items, p)
	var symbols []string
	var seen [128]bool
	direction := false
	clean := strings.Map(func(r rune) rune {
		switch {
		case r < 32 || strings.ContainsRune(forbidden, r):
			if !seen[r] {
				seen[r] = true
				label := string(r)
				if r < 32 {
					label = fmt.Sprintf("U+%04X", r)
				}
				symbols = append(symbols, label)
			}
			return '_'
		case bidi(r):
			direction = true
			return -1
		}
		return r
	}, raw)
	if len(symbols) != 0 {
		p.issues = append(p.issues, problem("symbol", "Windows 普通名称不能包含 "+strings.Join(symbols, "、")+"。"))
	}
	if trimTail(raw) != raw {
		p.issues = append(p.issues, problem("trailing", "末尾含空格或点，Windows 资源管理器无法保留原名。"))
	}
	if deviceName.MatchString(stem(raw)) {
		p.issues = append(p.issues, problem("device", stem(raw)+" 是 Windows 保留设备名，加扩展名也需要避开。"))
	}
	if consoleName.MatchString(stem(raw)) {
		p.issues = append(p.issues, warning("console", "与 Windows 的控制台设备同名，部分工具会特殊处理。"))
	}
	if n := p.widths.UTF16Units; n > UTF16ComponentLimit {
		p.issues = append(p.issues, problem("length", fmt.Sprintf("长度为 %d 个 UTF-16 单元，超过单个名称的 255 上限。预览会建议截短。", n)))
	}
	if direction {
		p.issues = append(p.issues, warning("bidi", "含文字方向控制符，显示顺序可能与实际名称不同。"))
	}
	clean = trimTail(clean)
	if clean == "" || reserved(clean) {
		clean = "_" + clean
	}
	p.fixed = fitWindows(clean, "")
	return p
}

func (b *branch) separateSiblings() {
	groups := make(map[string][]*part)
	var keys []string
	taken := make(map[string]bool)
	for _, item := range b.items {
		key := windowsKey(item.fixed)
		if !taken[key] {
			keys = append(keys, key)
			taken[key] = true
		}
		groups[key] = append(groups[key], item)
	}
	for _, key := range keys {
		group := groups[key]
		if len(group) < 2 {
			continue
		}
		// Reserve all existing names before assigning any numbered suffix.
		slices.SortStableFunc(group, func(a, b *part) int {
			if (a.raw == a.fixed) == (b.raw == b.fixed) {
				return 0
			}
			if a.raw == a.fixed {
				return -1
			}
			return 1
		})
		number := 2
		for i, item := range group {
			peer := group[0]
			if i == 0 {
				peer = group[1]
			}
			var issue Finding
			switch {
			case canonical(item.raw, norm.NFC) == canonical(peer.raw, norm.NFC):
				issue = warning("unicode", fmt.Sprintf("与第 %d 行的 Unicode 组合形式不同，规范化后可能重名。", peer.line))
			case windowsKey(item.raw) == windowsKey(peer.raw):
				issue = warning("case", fmt.Sprintf("忽略大小写时可能与第 %d 行重名。", peer.line))
			default:
				issue = warning("repair", fmt.Sprintf("修正后可能与第 %d 行重名，预览已区分。", peer.line))
			}
			item.issues = append(item.issues, issue)
			if i == 0 {
				continue
			}
			for {
				candidate := fitWindows(item.fixed, fmt.Sprintf(" (%d)", number))
				number++
				k := windowsKey(candidate)
				if !taken[k] {
					item.fixed, taken[k] = candidate, true
					break
				}
			}
		}
	}
}

func transportNotice(w ComponentWidths, preview bool) Finding {
	rule, label := "nfs", "原名"
	note := "超出 NFS 中转参考值 255 字节，可能传输失败。"
	if w.RawUTF8 <= NFSByteLimit {
		rule, note = "nfs-normalization", "若发生 Unicode 规范化，可能超出 NFS 中转参考值 255 字节。"
	}
	if preview {
		rule, label = "nfs-preview", "预览"
	}
	variants := ""
	if w.NFCUTF8 != w.RawUTF8 || w.NFDUTF8 != w.RawUTF8 {
		variants = fmt.Sprintf("（NFC %d、NFD %d 字节）", w.NFCUTF8, w.NFDUTF8)
	}
	return warning(rule, fmt.Sprintf("%s %d 个 UTF-8 字节%s。%s", label, w.RawUTF8, variants, note))
}

func (b *branch) inspectPrefixes(preview bool) {
	groups := make(map[string][]*part)
	for _, item := range b.items {
		name := item.raw
		if preview {
			name = item.fixed
		}
		if key, ok := prefixKey(name); ok {
			groups[key] = append(groups[key], item)
		}
	}
	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		for i, item := range group {
			peer := group[0]
			if i == 0 {
				peer = group[1]
			}
			rule, label := "nfs-prefix", "原名"
			if preview {
				item.previewPrefix = true
				if item.prefix && item.fixed == item.raw && peer.fixed == peer.raw {
					continue
				}
				rule, label = "nfs-preview-prefix", "预览名"
			} else {
				item.prefix = true
			}
			item.issues = append(item.issues, warning(rule, fmt.Sprintf("高风险。%s与第 %d 行同目录名称的前 255 个 UTF-8 字节相同，NFS 中转时可能指向同一份数据。", label, peer.line)))
		}
	}
}

func (b *branch) inspect() {
	if len(b.items) > 1 {
		b.separateSiblings()
		b.inspectPrefixes(false)
		b.inspectPrefixes(true)
	}
	for _, p := range b.items {
		w := p.widths
		if w.atRisk() {
			p.issues = append(p.issues, transportNotice(w, false))
		}
		if p.raw != p.fixed {
			w = MeasureComponent(p.fixed)
		}
		p.previewRisk = w.atRisk()
		if p.previewRisk && (w.RawUTF8 != p.widths.RawUTF8 || w.NFCUTF8 != p.widths.NFCUTF8 || w.NFDUTF8 != p.widths.NFDUTF8) {
			p.issues = append(p.issues, transportNotice(w, true))
		}
		p.children.inspect()
	}
}

type parsedPath struct {
	prefix, separators string
	parts              []*part
}

func parsePath(raw string, line int, root *branch) (parsedPath, string) {
	var path parsedPath
	body := raw
	for strings.HasPrefix(body, "./") || strings.HasPrefix(body, `.\`) {
		body = body[2:]
	}
	path.prefix = raw[:len(raw)-len(body)]
	if absolute.MatchString(body) {
		return path, "请仅粘贴相对路径，去掉盘符、根目录、共享地址或网址。"
	}
	var names []string
	var separators strings.Builder
	for {
		i := strings.IndexAny(body, `/\`)
		if i < 0 {
			i = len(body)
		}
		name := body[:i]
		if name == "" {
			return path, "路径中有空段，请检查重复的分隔符或缺少的名称。"
		}
		names = append(names, name)
		if i == len(body) {
			break
		}
		separators.WriteByte(body[i])
		body = body[i+1:]
		if body == "" {
			break
		}
	}
	if slices.Contains(names, ".") || slices.Contains(names, "..") {
		return path, "请直接列出名称，去掉指向当前或上级目录的 . 和 ..。"
	}
	if len(names) > MaxComponentsPerRow {
		return path, "本工具每行最多检查 256 段，请分组粘贴。"
	}
	if !utf8.ValidString(raw) {
		return path, "有不完整的 Unicode 字符，请从原文重新复制。"
	}
	path.separators = separators.String()
	// A rejected row must never affect sibling collision results.
	for _, name := range names {
		p := root.child(name, line)
		path.parts = append(path.parts, p)
		root = &p.children
	}
	return path, ""
}

func (f Finding) highRisk() bool { return f.Rule == "nfs-prefix" || f.Rule == "nfs-preview-prefix" }

func (a *Analysis) project(row *PathRow, path parsedPath) {
	var rawRisk, previewRisk, prefix, previewPrefix bool
	var priority []Finding
	var result strings.Builder
	result.WriteString(path.prefix)
	for i, p := range path.parts {
		a.Longest = max(a.Longest, p.widths.UTF16Units)
		a.LongestBytes = max(a.LongestBytes, p.widths.RawUTF8)
		rawRisk = rawRisk || p.widths.atRisk()
		previewRisk = previewRisk || p.previewRisk
		prefix = prefix || p.prefix
		previewPrefix = previewPrefix || p.previewPrefix
		for _, f := range p.issues {
			f.Part = i + 1
			if f.highRisk() {
				priority = append(priority, f)
			} else {
				row.Issues = append(row.Issues, f)
			}
		}
		result.WriteString(p.fixed)
		if i < len(path.separators) {
			result.WriteByte(path.separators[i])
		}
	}
	if rawRisk {
		a.NFSRows++
	}
	if previewRisk {
		a.NFSPreviewRows++
	}
	if prefix {
		a.NFSPrefixRows++
	}
	if previewPrefix {
		a.NFSPreviewPrefixRows++
	}
	if len(priority) > 0 {
		// The deepest colliding component comes first. Within a component
		// retain original-prefix before preview-prefix.
		slices.SortStableFunc(priority, func(a, b Finding) int { return b.Part - a.Part })
		row.Issues = append(priority, row.Issues...)
	}
	suggestion := result.String()
	row.Suggestion = &suggestion
	if suggestion != row.Raw {
		a.Changed++
	}
}

// AnalyzeLines checks only the pasted paths. A malformed row suppresses the
// whole preview, while a Windows error can still have a repair suggestion.
func AnalyzeLines(input string) Analysis {
	a := Analysis{Rows: []PathRow{}}
	if utf16Length(input) > InputUTF16Limit {
		a.Limit = "输入超过 65,536 个 UTF-16 单元，请分批检查。未截断或复制内容。"
		return a
	}
	input = strings.ReplaceAll(strings.ReplaceAll(input, "\r\n", "\n"), "\r", "\n")
	line := 0
	for raw := range strings.SplitSeq(input, "\n") {
		line++
		if raw == "" {
			continue
		}
		if len(a.Rows) == RowLimit {
			return Analysis{Rows: []PathRow{}, Limit: "一次可检查 500 条非空路径。请分成几批粘贴。"}
		}
		a.Rows = append(a.Rows, PathRow{Line: line, Raw: raw, Severity: "ok", Issues: []Finding{}})
	}
	var root branch
	paths := make([]parsedPath, len(a.Rows))
	for i := range a.Rows {
		row := &a.Rows[i]
		path, message := parsePath(row.Raw, row.Line, &root)
		if message != "" {
			row.Issues = append(row.Issues, problem("input", message))
			continue
		}
		paths[i] = path
		tail := path.parts[len(path.parts)-1]
		if tail.terminal != 0 {
			row.Issues = append(row.Issues, warning("duplicate", fmt.Sprintf("与第 %d 行是同一路径，可能重复粘贴。", tail.terminal)))
		} else {
			tail.terminal = row.Line
		}
		if utf16Length(row.Raw) >= OldPathUTF16Limit {
			row.Issues = append(row.Issues, warning("oldpath", "整条相对路径已达 260 个 UTF-16 单元，部分旧程序可能受限。"))
		}
	}
	root.inspect()
	var preview []string
	for i, path := range paths {
		row := &a.Rows[i]
		if len(path.parts) != 0 {
			a.project(row, path)
			preview = append(preview, *row.Suggestion)
		}
		if slices.ContainsFunc(row.Issues, func(f Finding) bool { return f.Severity == "error" }) {
			row.Severity = "error"
			a.Errors++
		} else if len(row.Issues) > 0 {
			row.Severity = "warning"
			a.Warnings++
		}
	}
	if len(preview) != 0 && len(preview) == len(a.Rows) {
		text := strings.Join(preview, "\n")
		a.Preview = &text
	}
	// Presentation priority never changes the order of the repair preview.
	if a.NFSPrefixRows+a.NFSPreviewPrefixRows != 0 {
		slices.SortStableFunc(a.Rows, func(x, y PathRow) int {
			first := func(r PathRow) bool { return len(r.Issues) > 0 && r.Issues[0].highRisk() }
			if first(x) == first(y) {
				return 0
			}
			if first(x) {
				return -1
			}
			return 1
		})
	}
	return a
}
