// Command ntfsgo exposes the read-only Go Core checks.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/preflight"
)

const usage = `ntfsgo version [--json]
ntfsgo preflight (--dir <absolute-path> | --stdin | --sample) [--include-safe] [--json]`

var (
	errArgs     = errors.New("参数无效。预检请从 --dir、--stdin 和 --sample 中选择一项。")
	errEncoding = errors.New("标准输入必须是完整的 UTF-8 文本。")
)

type commandError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type envelope struct {
	Schema  int           `json:"schema"`
	OK      bool          `json:"ok"`
	Command string        `json:"command"`
	Data    any           `json:"data"`
	Error   *commandError `json:"error"`
}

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

type options struct {
	command, source, path   string
	json, includeSafe, help bool
}

func parse(args []string) (options, error) {
	o := options{json: slices.Contains(args, "--json")}
	if len(args) == 0 {
		return o, errArgs
	}
	o.command = args[0]
	if o.command == "--help" && len(args) == 1 {
		o.help = true
		return o, nil
	}
	if o.command != "version" && o.command != "preflight" {
		return o, errArgs
	}
	seen := make(map[string]bool)
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if seen[arg] {
			return o, errArgs
		}
		seen[arg] = true
		if arg == "--json" {
			continue
		}
		if arg == "--help" && len(args) == 2 {
			o.help = true
			return o, nil
		}
		if o.command != "preflight" {
			return o, errArgs
		}
		switch arg {
		case "--include-safe":
			o.includeSafe = true
		case "--stdin", "--dir", "--sample":
			if o.source != "" {
				return o, errArgs
			}
			o.source = arg
			if arg == "--dir" {
				i++
				if i == len(args) || args[i] == "" || args[i][0] != '/' {
					return o, errArgs
				}
				o.path = args[i]
			}
		default:
			return o, errArgs
		}
	}
	if o.command == "preflight" && o.source == "" {
		return o, errArgs
	}
	return o, nil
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

func execute(o options, in io.Reader) (any, string, error) {
	if o.command == "version" {
		return struct {
			Product string `json:"product"`
			Version string `json:"version"`
		}{identity.ProductName, identity.Version}, identity.AppDisplayName + " " + identity.Version, nil
	}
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

func run(args []string, in io.Reader, out, stderr io.Writer) int {
	o, err := parse(args)
	if o.help {
		fmt.Fprintln(out, usage)
		return 0
	}
	result := envelope{Schema: 1, Command: o.command}
	var text string
	if err == nil {
		result.Data, text, err = execute(o, in)
	}
	status := 0
	result.OK = err == nil
	if err != nil {
		result.Error = &commandError{Code: errorCode(err), Message: err.Error()}
		status = 1
		if result.Error.Code == "ERR_INVALID_ARGS" {
			status = 2
		}
	}
	if o.json {
		if err := json.NewEncoder(out).Encode(result); err != nil {
			return 1
		}
	} else if err != nil {
		fmt.Fprintln(stderr, err)
		if status == 2 {
			fmt.Fprintln(stderr, usage)
		}
	} else if _, err := fmt.Fprintln(out, text); err != nil {
		return 1
	}
	return status
}

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
