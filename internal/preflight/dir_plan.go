package preflight

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var findingOrder = [...]string{
	"prefix", "bytes", "units", "normalization", "fold", "syntax", "tail", "control", "reserved", "boundary",
	"invalid", "changed", "offline", "mount", "linked", "special", "inaccessible",
}

func invisible(r rune) bool {
	return r < 32 || r >= 127 && r <= 159 || bidi(r) || r == 0x2028 || r == 0x2029 || r == 0xfeff || r == 0x200b
}

func printable(raw string) string {
	if !utf8.ValidString(raw) {
		return fmt.Sprintf("⟨HEX %X⟩", raw)
	}
	var out strings.Builder
	for _, r := range raw {
		if invisible(r) || r == '\\' {
			fmt.Fprintf(&out, `\u{%04X}`, r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func displayPath(path string) string {
	parts := strings.Split(path, "/")
	for i, name := range parts {
		parts[i] = printable(name)
	}
	return strings.Join(parts, "/")
}

func fold(name string) string {
	return canonical(cases.Fold().String(canonical(trimTail(name), norm.NFC)), norm.NFC)
}

const (
	dirForbidden      = forbidden + `/\`
	proposalByteLimit = 244
)

func flags(name string, w ComponentWidths) map[string]bool {
	found := make(map[string]bool)
	if w.RawUTF8 > NFSByteLimit {
		found["bytes"] = true
	} else {
		if w.RawUTF8 == NFSByteLimit {
			found["boundary"] = true
		}
		if w.atRisk() {
			found["normalization"] = true
		}
	}
	if w.UTF16Units > UTF16ComponentLimit {
		found["units"] = true
	}
	if strings.ContainsAny(name, dirForbidden) {
		found["syntax"] = true
	}
	if strings.ContainsFunc(name, invisible) {
		found["control"] = true
	}
	if trimTail(name) != name {
		found["tail"] = true
	}
	if reserved(name) {
		found["reserved"] = true
	}
	return found
}

// Proposals are optional single-component references for a local copy. The
// digest is over the original component bytes, independent of its parent.
func proposal(name string, kind Kind, occupied map[string]bool) *string {
	base := trimTail(strings.Map(func(r rune) rune {
		if invisible(r) || strings.ContainsRune(dirForbidden, r) {
			return '_'
		}
		return r
	}, name))
	if base == "" {
		base = "未命名"
	}
	if reserved(base) {
		base = "_" + base
	}
	ext := ""
	if dot := strings.LastIndexByte(base, '.'); kind == File && dot > 0 && MeasureComponent(base[dot:]).maxBytes() <= 40 {
		base, ext = base[:dot], base[dot:]
	}
	hash := sha256.Sum256([]byte(name))
	marker := fmt.Sprintf("-%x", hash[:5])
	for serial := 1; serial <= 128; serial++ {
		suffix := marker
		if serial > 1 {
			suffix += fmt.Sprintf("-%d", serial)
		}
		suffix += ext
		end := 0
		for cluster := range graphemes(base) {
			next := end + len(cluster)
			if next+len(suffix) > proposalByteLimit || MeasureComponent(base[:next]+suffix).maxBytes() > proposalByteLimit {
				break
			}
			end = next
		}
		head := trimTail(base[:end])
		if head == "" {
			head = "文件"
		}
		candidate := head + suffix
		w := MeasureComponent(candidate)
		if w.maxBytes() > proposalByteLimit || len(flags(candidate, w)) != 0 {
			continue
		}
		key := fold(candidate)
		if !occupied[key] {
			occupied[key] = true
			return &candidate
		}
	}
	return nil
}

func (r *DirRow) note(ids []int, rule string, found map[string]bool) {
	if len(ids) < 2 {
		return
	}
	found[rule] = true
	r.PeerCount = max(r.PeerCount, len(ids)-1)
	// Bound both storage and examination even for a 100,000-name group.
	for _, id := range ids[:min(len(ids), 9)] {
		if id != r.ID && len(r.PeerIDs) < 8 && !slices.Contains(r.PeerIDs, id) {
			r.PeerIDs = append(r.PeerIDs, id)
		}
	}
	r.PeerCount = max(r.PeerCount, len(r.PeerIDs))
}

type member struct {
	id   int
	name string
}

func (p *Plan) analyzeGroup(entries []InputEntry, group []member) {
	folds := make(map[string][]int)
	prefixes := make(map[string][]int)
	occupied := make(map[string]bool)
	for _, m := range group {
		if utf8.ValidString(m.name) {
			key := fold(m.name)
			folds[key] = append(folds[key], m.id)
			occupied[key] = true
		}
		if key, ok := prefixKey(m.name); ok {
			prefixes[key] = append(prefixes[key], m.id)
		}
	}
	// Resolve proposed names in raw byte order but retain input IDs and order.
	slices.SortFunc(group, func(a, b member) int { return strings.Compare(a.name, b.name) })
	for _, m := range group {
		entry := entries[m.id-1]
		row := DirRow{
			ID: m.id, Kind: entry.Kind, Relative: displayPath(entry.Path), Component: printable(m.name),
			RawComponentBase64: base64.StdEncoding.EncodeToString([]byte(m.name)), Findings: []string{}, PeerIDs: []int{},
		}
		if row.Kind == "" {
			row.Kind = File
		}
		var found map[string]bool
		if utf8.ValidString(m.name) {
			widths := MeasureComponent(m.name)
			row.Counts = &widths
			found = flags(m.name, widths)
			row.note(folds[fold(m.name)], "fold", found)
		} else {
			found = map[string]bool{"invalid": true}
		}
		if entry.Problem != "" {
			found[entry.Problem] = true
		}
		if key, ok := prefixKey(m.name); ok {
			row.note(prefixes[key], "prefix", found)
		}
		for _, f := range findingOrder {
			if found[f] {
				row.Findings = append(row.Findings, f)
			}
		}
		if row.Risky() && !row.Incomplete() && (row.Kind == File || row.Kind == Directory) {
			row.Proposed = proposal(m.name, row.Kind, occupied)
		}
		p.Rows[m.id-1] = row
		p.Summary.add(row, len(m.name))
	}
}

// AnalyzeEntries checks descendants only. Parents, duplicates and prefix
// groups use exact path bytes, independent of case and normalization.
func AnalyzeEntries(entries []InputEntry) (Plan, error) {
	if len(entries) > MaxEntries {
		return Plan{}, ErrLimitExceeded
	}
	groups := make(map[string][]member)
	seen := make(map[string]bool)
	budget := MaxPathBytes
	for i, entry := range entries {
		path := entry.Path
		budget -= len(path)
		if budget < 0 {
			return Plan{}, ErrLimitExceeded
		}
		pos := strings.LastIndexByte(path, '/')
		name := path[pos+1:]
		if len(name) > 4096 {
			return Plan{}, ErrLimitExceeded
		}
		if seen[path] || strings.IndexByte(path, 0) >= 0 {
			return Plan{}, ErrChanged
		}
		seen[path] = true
		depth := 0
		for part := range strings.SplitSeq(path, "/") {
			if part == "" || part == "." || part == ".." {
				return Plan{}, ErrChanged
			}
			depth++
			if depth > MaxDepth+1 || depth > MaxDepth && entry.Kind == Directory {
				return Plan{}, ErrLimitExceeded
			}
		}
		parent := path[:max(pos, 0)]
		groups[parent] = append(groups[parent], member{i + 1, name})
	}
	plan := Plan{Rows: make([]DirRow, len(entries))}
	for _, group := range groups {
		plan.analyzeGroup(entries, group)
	}
	return plan, nil
}
