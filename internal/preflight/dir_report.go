package preflight

import (
	"errors"
	"slices"
	"strings"
)

var (
	ErrUnsafeRoot     = errors.New("请使用普通用户运行，避免管理员权限。")
	ErrInvalidRoot    = errors.New("请选择本机实际目录的绝对路径，根目录、符号链接、离线目录和上级路径不可用。")
	ErrExternalVolume = errors.New("网络卷不能作为检查源，请从能够显示完整名称的本机来源检查。")
	ErrChanged        = errors.New("目录在扫描过程中发生变化，结果已弃用。等待拷贝结束后重试。")
	ErrLimitExceeded  = errors.New("超出检查上限，请分批检查。")
	ErrUnreadable     = errors.New("无法读取输入，请检查权限和连接。")
	ErrUnsupported    = errors.New("本机目录预检仅支持 macOS。")
)

const (
	MaxEntries   = 100_000
	MaxPathBytes = 32 << 20
	MaxDepth     = 96
)

type Kind string

const (
	File      Kind = "file"
	Directory Kind = "directory"
	Link      Kind = "link"
	Special   Kind = "special"
	Unknown   Kind = "unknown"
)

// Path is a relative POSIX path stored byte-for-byte, including invalid UTF-8.
// The zero Kind defaults to a regular file for supplied inventories.
type InputEntry struct {
	Path    string
	Kind    Kind
	Problem string
}

type DirRow struct {
	ID                 int              `json:"id"`
	Kind               Kind             `json:"kind"`
	Relative           string           `json:"relative"`
	Component          string           `json:"component"`
	RawComponentBase64 string           `json:"raw_component_base64"`
	Counts             *ComponentWidths `json:"counts"`
	Findings           []string         `json:"findings"`
	Proposed           *string          `json:"proposed"`
	PeerIDs            []int            `json:"peer_ids"`
	PeerCount          int              `json:"peer_count"`
}

func (r DirRow) Incomplete() bool {
	return slices.ContainsFunc(r.Findings, func(f string) bool {
		switch f {
		case "invalid", "changed", "offline", "mount", "linked", "special", "inaccessible":
			return true
		}
		return false
	})
}

func (r DirRow) Risky() bool {
	return len(r.Findings) > 1 || len(r.Findings) == 1 && r.Findings[0] != "boundary"
}

type Summary struct {
	Scanned       int `json:"scanned"`
	Directories   int `json:"directories"`
	Risk          int `json:"risk"`
	Long          int `json:"long"`
	ChangedLength int `json:"changed_length"`
	SamePrefix    int `json:"same_prefix"`
	Review        int `json:"review"`
	OnLimit       int `json:"on_limit"`
	Planned       int `json:"planned"`
	MaxBytes      int `json:"max_bytes"`
	Regular       int `json:"regular"`
}

func (s *Summary) add(row DirRow, rawBytes int) {
	s.Scanned++
	s.MaxBytes = max(s.MaxBytes, rawBytes)
	if row.Kind == Directory {
		s.Directories++
	}
	if row.Risky() {
		s.Risk++
	}
	if row.Incomplete() {
		s.Review++
	}
	if len(row.Findings) == 0 {
		s.Regular++
	}
	if row.Proposed != nil {
		s.Planned++
	}
	for _, f := range row.Findings {
		switch f {
		case "bytes":
			s.Long++
		case "normalization":
			s.ChangedLength++
		case "prefix":
			s.SamePrefix++
		case "boundary":
			s.OnLimit++
		}
	}
}

type Plan struct {
	Rows    []DirRow `json:"rows"`
	Summary Summary  `json:"summary"`
	Sample  bool     `json:"sample"`
}

type DirReport struct {
	Format        string   `json:"format"`
	Scope         string   `json:"scope"`
	Example       bool     `json:"example"`
	ThresholdUTF8 int      `json:"threshold_utf8"`
	Summary       Summary  `json:"summary"`
	Rows          []DirRow `json:"rows"`
	Annotation    string   `json:"annotation"`
}

// Report hides only rows with no findings. It never renumbers peer IDs.
func (p Plan) Report(includeSafe bool) DirReport {
	rows := p.Rows
	if !includeSafe {
		rows = []DirRow{}
		for _, r := range p.Rows {
			if len(r.Findings) > 0 {
				rows = append(rows, r)
			}
		}
	}
	return DirReport{
		Format: "ntfs-name-preflight.1", Scope: "descendants-only", Example: p.Sample,
		ThresholdUTF8: NFSByteLimit, Summary: p.Summary, Rows: rows,
		Annotation: "文件名预检。仅本级单段建议，未改名。名称以相对路径显示，控制符已转义。未验证实际磁盘可访问性。",
	}
}

func SampleEntries() []InputEntry {
	c := strings.Repeat("中", 85)
	return []InputEntry{
		{Path: "山海图集", Kind: Directory},
		{Path: "山海图集/西湖 100% %20 📷.jpg"},
		{Path: "山海图集/" + c},
		{Path: "山海图集/" + c + "甲.jpg"},
		{Path: "山海图集/" + c + "乙.jpg"},
		{Path: "山海图集/" + strings.Repeat("📷", 64) + ".png"},
		{Path: "设计稿", Kind: Directory},
		{Path: "设计稿/Logo.pdf"},
		{Path: "设计稿/logo.pdf"},
		{Path: "设计稿/" + strings.Repeat("é", 86) + ".txt"},
		{Path: "备份", Kind: Directory},
		{Path: "备份/CON.txt"},
		{Path: "备份/预告片?.mov"},
		{Path: "备份/收藏手册.md"},
		{Path: "备份/相簿快捷方式", Kind: Link, Problem: "linked"},
		{Path: "备份/草稿. "},
		{Path: "配乐", Kind: Directory},
		{Path: "配乐/日光流转 🎹.wav"},
		{Path: "配乐/清晨 列车.aiff"},
		{Path: "配乐/" + strings.Repeat("河", 85)},
	}
}

func AnalyzeSample() (Plan, error) {
	plan, err := AnalyzeEntries(SampleEntries())
	plan.Sample = true
	return plan, err
}
