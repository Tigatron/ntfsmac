package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/preflight"
)

var (
	errArgs     = errors.New("参数无效。预检请从 --dir、--stdin 和 --sample 中选择一项。")
	errEncoding = errors.New("标准输入必须是完整的 UTF-8 文本。")
)

func errorCode(err error) string {
	switch {
	case errors.Is(err, errArgs), errors.Is(err, errEncoding), errors.Is(err, preflight.ErrInvalidRoot):
		return "ERR_INVALID_ARGS"
	case errors.Is(err, preflight.ErrUnsafeRoot):
		return "ERR_UNSAFE_ROOT"
	case errors.Is(err, preflight.ErrExternalVolume):
		return "ERR_EXTERNAL_VOLUME"
	case errors.Is(err, preflight.ErrChanged):
		return "ERR_DIR_CHANGED"
	case errors.Is(err, preflight.ErrLimitExceeded):
		return "ERR_LIMIT_EXCEEDED"
	case errors.Is(err, preflight.ErrUnsupported):
		return "ERR_UNSUPPORTED"
	default:
		return "ERR_UNREADABLE"
	}
}

const prefixAdvice = "\n同前缀高风险。请在能显示完整原名的来源备份并核对，勿在可疑挂载中改名、删除或写入。"

func analyzeStdin(in io.Reader, includeSafe bool) (any, string, error) {
	// A valid UTF-16 unit contributes at most three UTF-8 bytes. Read one
	// extra byte to detect overflow without accepting a truncated manifest.
	const maxBytes = 3 * preflight.InputUTF16Limit
	input, err := io.ReadAll(io.LimitReader(in, maxBytes+1))
	if err != nil {
		return nil, "", preflight.ErrUnreadable
	}
	if len(input) > maxBytes {
		return nil, "", preflight.ErrLimitExceeded
	}
	if !utf8.Valid(input) {
		return nil, "", errEncoding
	}
	a := preflight.AnalyzeLines(string(input))
	if a.Limit != "" {
		return nil, "", fmt.Errorf("%w %s", preflight.ErrLimitExceeded, a.Limit)
	}
	scanned := len(a.Rows)
	text := fmt.Sprintf("检查 %d 条路径，错误 %d，提醒 %d，建议调整 %d。NFS 超限风险 %d，预览 %d。同前缀 %d，预览 %d。",
		scanned, a.Errors, a.Warnings, a.Changed, a.NFSRows, a.NFSPreviewRows, a.NFSPrefixRows, a.NFSPreviewPrefixRows)
	if a.NFSPrefixRows+a.NFSPreviewPrefixRows > 0 {
		text += prefixAdvice
	}
	if !includeSafe {
		a.Rows = slices.DeleteFunc(a.Rows, func(row preflight.PathRow) bool { return row.Severity == "ok" })
	}
	return struct {
		Scanned int `json:"scanned"`
		preflight.Analysis
	}{scanned, a}, text, nil
}

func runPreflight(o options, in io.Reader) (any, string, error) {
	var plan preflight.Plan
	var err error
	switch o.source {
	case "--stdin":
		return analyzeStdin(in, o.includeSafe)
	case "--dir":
		plan, err = preflight.AnalyzeDirectory(o.path)
	case "--sample":
		plan, err = preflight.AnalyzeSample()
	}
	if err != nil {
		return nil, "", err
	}
	s := plan.Summary
	text := fmt.Sprintf("检查 %d 项，风险 %d，待复核 %d，超过 255 字节 %d，同前缀 %d，建议 %d。未改名。",
		s.Scanned, s.Risk, s.Review, s.Long, s.SamePrefix, s.Planned)
	if plan.Sample {
		text = "内置示例 · " + text
	}
	if s.SamePrefix > 0 {
		text += prefixAdvice
	}
	return plan.Report(o.includeSafe), text, nil
}
