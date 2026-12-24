// Package cli implements the standalone and desktop multi-call entry points.
package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/shim"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

type Deps struct {
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	Reader    volume.Reader
	XPC       xpc.Client
	ConfigDir string
	OpsDir    string
	Shim      shim.InspectOptions
	Defaults  config.DefaultsRunner
}

type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	Hint      string `json:"hint"`
}

// Keep subprocess text, input values and local paths out of diagnostics.
var messages = map[string]string{
	"ERR_INVALID_ARGS":          "参数无效。",
	"ERR_TARGET_REQUIRED":       "请指定目标设备或挂载点。",
	"ERR_TARGET_NOT_FOUND":      "找不到符合条件的目标卷。",
	"ERR_NOT_MANAGED":           "该卷已挂载，未由 NTFSGo 管理。",
	"ERR_ALREADY_MOUNTED":       "NTFSGo 已挂载该卷。",
	"ERR_MEDIA_READ_ONLY":       "介质受写保护。",
	"ERR_MEDIA_CHANGED":         "目标卷的身份已改变或无法核实。",
	"ERR_CLI_MUTATION_DISABLED": "设置已禁止 CLI 变更操作。",
	"ERR_AUTH_REQUIRED":         "需要在已解锁的桌面会话中授权。",
	"ERR_AUTH_CANCELLED":        "已取消授权。",
	"ERR_AUTH_DENIED":           "管理员拒绝了授权。",
	"ERR_BRIDGE_UNAVAILABLE":    "无法连接 NTFSGo 授权桥。",
	"ERR_HELPER_UNAVAILABLE":    "特权助手不可用。",
	"ERR_MOUNT_FAILED":          "挂载失败。",
	"ERR_UNMOUNT_FAILED":        "卸载失败。",
	"ERR_SHIM_CONFLICT":         "命令路径存在冲突。",
	"ERR_SHIM_FOREIGN":          "命令文件不归 NTFSGo 管理。",
	"ERR_SHIM_TARGET":           "无法验证应用程序入口。",
	"ERR_SHIM_IO":               "无法更新命令文件。",
	"ERR_UNREADABLE":            "无法读取当前状态。",
	"ERR_CONFIG_INVALID":        "无法读取或保存 NTFSGo 设置。",
}

func failure(code string) *Error {
	e := &Error{Code: code, Message: messages[code]}
	switch code {
	case "ERR_AUTH_REQUIRED":
		e.Retryable = true
		e.Hint = "请在 macOS 桌面会话中移除 --no-auth-prompt 后重试。"
	case "ERR_ALREADY_MOUNTED":
		e.Hint = "请核对现有挂载模式，模式一致时可用 --idempotent。"
	case "ERR_NOT_MANAGED":
		e.Hint = "请用 diskutil unmount 或在访达中推出该卷。"
	case "ERR_TARGET_REQUIRED", "ERR_TARGET_NOT_FOUND", "ERR_MEDIA_CHANGED":
		e.Hint = "请用 ntfsgo list --json 重新核对设备。"
	case "ERR_INVALID_ARGS":
		e.Hint = "运行 ntfsgo help 查看用法。"
	case "ERR_BRIDGE_UNAVAILABLE", "ERR_HELPER_UNAVAILABLE":
		e.Retryable = true
		e.Hint = "请检查 NTFSGo.app 及特权助手的安装状态。"
	case "ERR_UNREADABLE", "ERR_AUTH_CANCELLED":
		e.Retryable = true
	case "ERR_SHIM_CONFLICT":
		e.Hint = "核对现有命令后，可用 --force-backup 先备份。"
	}
	return e
}

func bridgeError(err error, fallback string) *Error {
	var remote *xpc.Error
	if !errors.As(err, &remote) {
		return failure("ERR_BRIDGE_UNAVAILABLE")
	}
	code := remote.Code
	switch code {
	case "ERR_INVALID_REQUEST":
		code = "ERR_INVALID_ARGS"
	case "ERR_MEDIA_UNAVAILABLE":
		code = "ERR_MEDIA_CHANGED"
	default:
		if messages[code] == "" {
			code = fallback
		}
	}
	e := failure(code)
	e.Retryable = remote.Retryable || e.Retryable
	return e
}

type envelope struct {
	Schema  int    `json:"schema"`
	Type    string `json:"type,omitempty"`
	OK      bool   `json:"ok"`
	Command string `json:"command"`
	OpID    string `json:"op_id,omitempty"`
	Data    any    `json:"data"`
	Error   *Error `json:"error"`
}

// Run never prompts on a terminal. Only the bundled bridge can request authority.
func Run(ctx context.Context, args []string, d Deps) int {
	if d.Stdin == nil {
		d.Stdin = strings.NewReader("")
	}
	if d.Stdout == nil {
		d.Stdout = os.Stdout
	}
	if d.Stderr == nil {
		d.Stderr = os.Stderr
	}
	if d.Reader == nil {
		d.Reader = systemReader(&d.XPC)
	}
	if d.OpsDir == "" {
		d.OpsDir = identity.OpsStateDir
	}
	o, problem := parse(args)
	result := envelope{Schema: 1, Command: o.command, Error: problem}
	if o.command != "preflight" { // Phase 1 preflight has a fixed five-field envelope.
		result.OpID = rand.Text()
	}
	if o.jsonl && !o.json {
		result.Type = "result"
	}
	var text string
	if problem == nil {
		result.Data, text, result.Error = d.execute(ctx, o, result.OpID)
	}
	result.OK = result.Error == nil
	status := 0
	if !result.OK {
		status = 1
		if result.Error.Code == "ERR_INVALID_ARGS" || result.Error.Code == "ERR_TARGET_REQUIRED" {
			status = 2
		}
	}
	if o.json || o.jsonl {
		if json.NewEncoder(d.Stdout).Encode(result) != nil {
			return 1
		}
	} else if !result.OK {
		fmt.Fprintln(d.Stderr, result.Error.Code, result.Error.Message)
		if status == 2 {
			fmt.Fprintln(d.Stderr, usage)
		}
	} else if _, err := fmt.Fprintln(d.Stdout, text); err != nil {
		return 1
	}
	return status
}

func (d Deps) execute(ctx context.Context, o options, opID string) (any, string, *Error) {
	switch o.command {
	case "help":
		return map[string]string{"usage": usage}, usage, nil
	case "version":
		return struct {
			Product string `json:"product"`
			Version string `json:"version"`
		}{identity.ProductName, identity.Version}, identity.AppDisplayName + " " + identity.Version, nil
	case "preflight":
		data, text, err := runPreflight(o, d.Stdin)
		if err != nil {
			e := failure(errorCode(err))
			e.Message = err.Error()
			return nil, "", e
		}
		return data, text, nil
	case "list", "status":
		return d.volumes(ctx, o)
	case "shim":
		if o.args[0] == "status" {
			s := shim.Inspect(d.Shim)
			return s, s.State, nil
		}
	}
	if d.ConfigDir == "" {
		d.ConfigDir, _ = config.DefaultDir()
		if d.ConfigDir == "" {
			return nil, "", failure("ERR_CONFIG_INVALID")
		}
	}
	cfg, err := config.Load(d.ConfigDir)
	if err != nil {
		return nil, "", failure("ERR_CONFIG_INVALID")
	}
	switch o.command {
	case "config":
		return d.settings(o.args, cfg)
	case "diagnose":
		return d.diagnose(ctx, cfg)
	case "mount", "unmount", "shim":
		return d.mutate(ctx, o, cfg, opID)
	default:
		return nil, "", failure("ERR_INVALID_ARGS")
	}
}
