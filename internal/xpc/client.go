// Package xpc exchanges one JSON request and reply with the bundled Swift bridge.
package xpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"golang.org/x/sys/unix"
)

const maxMessage = 64 << 10

type Client struct {
	// BridgePath explicitly pins a trusted test executable. An empty path selects the bundled bridge.
	BridgePath string
	Timeout    time.Duration
}

type TargetSummary struct {
	Label    string `json:"label"`
	SizeText string `json:"size_text"`
	UUID     string `json:"uuid"`
	Format   string `json:"format"`
}

type Request struct {
	Action            string         `json:"action"`
	Device            string         `json:"device,omitempty"`
	ExpectedToken     string         `json:"expected_token,omitempty"`
	Write             bool           `json:"write"`
	Driver            string         `json:"driver,omitempty"`
	MountPoint        string         `json:"mount_point,omitempty"`
	ReadOnly          *bool          `json:"read_only,omitempty"`
	RecoveryKey       string         `json:"recovery_key,omitempty"`
	Target            string         `json:"target,omitempty"`
	Targets           []string       `json:"targets,omitempty"`
	SessionID         string         `json:"session_id,omitempty"`
	Source            string         `json:"source,omitempty"`
	OpID              string         `json:"op_id,omitempty"`
	CallerPID         int32          `json:"caller_pid,omitempty"`
	NoAuthPrompt      bool           `json:"no_auth_prompt,omitempty"`
	ConfirmTarget     *bool          `json:"confirm_target,omitempty"`
	TargetSummary     *TargetSummary `json:"target_summary,omitempty"`
	ForceBackup       bool           `json:"force_backup,omitempty"`
	RestoreBackup     bool           `json:"restore_backup,omitempty"`
	InstallScriptPath string         `json:"install_script_path,omitempty"`
	AlsoStageRuntime  bool           `json:"also_stage_runtime,omitempty"`
}

type Response struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *Error          `json:"error"`
}

type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// ResolveBinary accepts only the bridge beside the running app executable.
func ResolveBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	if !strings.HasSuffix(dir, ".app/Contents/MacOS") {
		return "", errors.New("NTFSGo is outside an app bundle")
	}
	return checkedBinary(filepath.Join(dir, "ntfsgo-xpc"))
}

func (c Client) resolveBinary() (string, error) {
	if c.BridgePath != "" {
		return checkedBinary(c.BridgePath)
	}
	return ResolveBinary()
}

func checkedBinary(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return "", errors.New("unsafe bridge path")
	}
	// Darwin exposes private temporary directories via these two system aliases.
	if runtime.GOOS == "darwin" && (strings.HasPrefix(path, "/var/") || strings.HasPrefix(path, "/tmp/")) {
		path = "/private" + path
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", errors.New("unsafe bridge path")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || unix.Access(path, unix.X_OK) != nil {
		return "", errors.New("bridge executable unavailable")
	}
	return path, nil
}

// Expose only Write. An embedded bytes.Buffer would also promote ReadFrom,
// allowing io.Copy to bypass the size check when draining the child's stdout.
type limitedOutput struct{ data []byte }

func (out *limitedOutput) Write(data []byte) (int, error) {
	if len(out.data)+len(data) > maxMessage {
		return 0, errors.New("bridge response too large")
	}
	out.data = append(out.data, data...)
	return len(data), nil
}

// Call returns the structured error even when the bridge exits nonzero. Never
// include child stderr, the request, or an inherited user environment in diagnostics.
func (c Client) Call(ctx context.Context, req Request) (Response, error) {
	if req.Action == "" || req.Device != "" && !identity.ValidateDevice(req.Device) ||
		req.SessionID != "" && !identity.ValidateDevice(req.SessionID) || req.OpID != "" && !ops.ValidID(req.OpID) ||
		req.Source != "" && req.Source != "cli" && req.Source != "gui" || req.CallerPID < 0 ||
		req.RecoveryKey != "" && req.Action != "mount" {
		return Response{}, os.ErrInvalid
	}
	for _, target := range append([]string{req.Target}, req.Targets...) {
		if target != "" && !strings.HasPrefix(target, "/Volumes/") && !identity.ValidateDevice(target) {
			return Response{}, os.ErrInvalid
		}
	}
	path, err := c.resolveBinary()
	if err != nil {
		return Response{}, err
	}
	data, err := json.Marshal(req)
	if err != nil || len(data) > maxMessage {
		return Response{}, os.ErrInvalid
	}
	timeout := c.Timeout
	if timeout <= 0 {
		switch req.Action {
		case "media-token", "media-check", "session-check", "helper-version", "security-status", "fda-check":
			timeout = 20 * time.Second
		default:
			timeout = 6 * time.Minute
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out limitedOutput
	cmd := exec.CommandContext(ctx, path)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = &out
	cmd.WaitDelay = 250 * time.Millisecond
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return Response{}, ctx.Err()
	}
	var envelope struct {
		OK    *bool           `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error *Error          `json:"error"`
	}
	if json.Unmarshal(out.data, &envelope) != nil || envelope.OK == nil {
		return Response{}, errors.New("invalid bridge response")
	}
	response := Response{OK: *envelope.OK, Data: envelope.Data, Error: envelope.Error}
	if !response.OK && response.Error != nil && response.Error.Code != "" {
		return response, response.Error
	}
	if runErr != nil || !response.OK || response.Error != nil || len(response.Data) == 0 {
		return Response{}, errors.New("inconsistent bridge response")
	}
	return response, nil
}
