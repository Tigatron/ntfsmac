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
	ExpectedUUID      string         `json:"expected_uuid,omitempty"`
	Write             bool           `json:"write"`
	Driver            string         `json:"driver,omitempty"`
	MountPoint        string         `json:"mount_point,omitempty"`
	ReadOnly          *bool          `json:"read_only,omitempty"`
	NoBrowse          bool           `json:"no_browse,omitempty"`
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

var ErrOutsideBundle = errors.New("NTFSGo is outside an app bundle")

// ResolveBinary accepts only the bridge beside the running app executable.
func ResolveBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	if !strings.HasSuffix(dir, ".app/Contents/MacOS") {
		return "", ErrOutsideBundle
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

// SecuritySessionStatus mirrors HelperShared's closed, redacted status fields.
type SecuritySessionStatus struct {
	PrivateLink string            `json:"private_link"`
	VPNRoute    string            `json:"vpn_route"`
	PFPolicy    string            `json:"pf_policy"`
	Overall     string            `json:"overall"`
	Reasons     map[string]string `json:"reasons"`
}

// Pointers distinguish a negative reply from an absent field.
type queryResult struct {
	Token    string                 `json:"token"`
	Valid    *bool                  `json:"valid"`
	Active   *bool                  `json:"active"`
	Granted  *bool                  `json:"granted"`
	Version  string                 `json:"version"`
	Security *SecuritySessionStatus `json:"security"`
}

var errPayload = errors.New("invalid bridge payload")

func (c Client) query(ctx context.Context, req Request) (queryResult, error) {
	switch req.Action {
	case "media-token", "media-check", "security-status":
		if !identity.ValidateDevice(req.Device) {
			return queryResult{}, os.ErrInvalid
		}
	}
	response, err := c.Call(ctx, req)
	if err != nil {
		return queryResult{}, err
	}
	var result queryResult
	if json.Unmarshal(response.Data, &result) != nil {
		return queryResult{}, errPayload
	}
	return result, nil
}

func (c Client) MediaToken(ctx context.Context, device string) (string, error) {
	r, err := c.query(ctx, Request{Action: "media-token", Device: device})
	if err == nil && r.Token == "" {
		err = errPayload
	}
	return r.Token, err
}

func (c Client) MediaCheck(ctx context.Context, device, expected string, write bool) (bool, error) {
	r, err := c.query(ctx, Request{Action: "media-check", Device: device, ExpectedToken: expected, Write: write})
	if err != nil {
		return false, err
	}
	if r.Valid == nil || r.Token != expected || expected == "" {
		return false, errPayload
	}
	return *r.Valid, nil
}

func (c Client) SessionCheck(ctx context.Context) (bool, error) {
	r, err := c.query(ctx, Request{Action: "session-check"})
	if err == nil && r.Active == nil {
		err = errPayload
	}
	return r.Active != nil && *r.Active, err
}

func (c Client) HelperVersion(ctx context.Context) (string, error) {
	r, err := c.query(ctx, Request{Action: "helper-version"})
	if err == nil && r.Version == "" {
		err = errPayload
	}
	return r.Version, err
}

func (c Client) CheckFDA(ctx context.Context) (bool, error) {
	r, err := c.query(ctx, Request{Action: "fda-check"})
	if err == nil && r.Granted == nil {
		err = errPayload
	}
	return r.Granted != nil && *r.Granted, err
}

func (c Client) SecurityStatus(ctx context.Context, device string) (*SecuritySessionStatus, error) {
	r, err := c.query(ctx, Request{Action: "security-status", Device: device})
	if err == nil && r.Security == nil {
		err = errPayload
	}
	return r.Security, err
}

// MutationOptions carries the same operation identity from the caller to ops/.
// A nil ConfirmTarget preserves the bridge's default confirmation for CLI requests.
type MutationOptions struct {
	Source        string
	OpID          string
	CallerPID     int32
	NoAuthPrompt  bool
	ConfirmTarget *bool
	TargetSummary *TargetSummary
}

type MountRequest struct {
	MutationOptions
	Device, Driver, MountPoint  string
	ExpectedToken, ExpectedUUID string
	ReadOnly                    *bool
	NoBrowse                    bool   `json:"no_browse,omitempty"`
	RecoveryKey                 string `json:"-"`
}

type MutationResult struct {
	ExitCode     *int32 `json:"exit_code"`
	ConflictType string `json:"conflict_type,omitempty"`
}

func (c Client) mutate(ctx context.Context, opts MutationOptions, req Request) (MutationResult, error) {
	req.Source, req.OpID, req.CallerPID = opts.Source, opts.OpID, opts.CallerPID
	req.NoAuthPrompt, req.ConfirmTarget, req.TargetSummary = opts.NoAuthPrompt, opts.ConfirmTarget, opts.TargetSummary
	response, err := c.Call(ctx, req)
	var result MutationResult
	if len(response.Data) != 0 && (bytes.Equal(response.Data, []byte("null")) || json.Unmarshal(response.Data, &result) != nil) {
		if err == nil {
			err = errPayload
		}
		return MutationResult{}, err
	}
	// Shim operations and a standalone blessing acknowledge success without running a command.
	ackOnly := req.Action == "install-cli-shim" || req.Action == "uninstall-cli-shim" ||
		req.Action == "bless-helper" && !req.AlsoStageRuntime
	if err == nil && (result.ExitCode == nil && !ackOnly || result.ExitCode != nil && *result.ExitCode != 0) {
		err = errPayload
	}
	return result, err
}

func (c Client) Mount(ctx context.Context, m MountRequest) (MutationResult, error) {
	if !identity.ValidateDevice(m.Device) {
		return MutationResult{}, os.ErrInvalid
	}
	return c.mutate(ctx, m.MutationOptions, Request{Action: "mount", Device: m.Device, Driver: m.Driver,
		MountPoint: m.MountPoint, ReadOnly: m.ReadOnly, ExpectedToken: m.ExpectedToken, ExpectedUUID: m.ExpectedUUID,
		NoBrowse: m.NoBrowse, RecoveryKey: m.RecoveryKey})
}

func (c Client) Unmount(ctx context.Context, target string, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "unmount", Target: target})
}

// UnmountDrive binds a desktop unmount to the same observed medium as a mount.
func (c Client) UnmountDrive(ctx context.Context, m MountRequest) (MutationResult, error) {
	if !identity.ValidateDevice(m.Device) {
		return MutationResult{}, os.ErrInvalid
	}
	return c.mutate(ctx, m.MutationOptions, Request{Action: "unmount", Device: m.Device, Target: m.Device,
		ExpectedToken: m.ExpectedToken, ExpectedUUID: m.ExpectedUUID})
}

func (c Client) UnmountAll(ctx context.Context, targets []string, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "unmount-all", Targets: targets})
}

func (c Client) Teardown(ctx context.Context, sessionID string, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "teardown", SessionID: sessionID})
}

func (c Client) InstallCLIShim(ctx context.Context, forceBackup bool, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "install-cli-shim", ForceBackup: forceBackup})
}

func (c Client) UninstallCLIShim(ctx context.Context, restoreBackup bool, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "uninstall-cli-shim", RestoreBackup: restoreBackup})
}

func (c Client) StageRuntime(ctx context.Context, script string, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "stage-runtime", InstallScriptPath: script})
}

func (c Client) BlessHelper(ctx context.Context, stageScript string, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "bless-helper", AlsoStageRuntime: stageScript != "", InstallScriptPath: stageScript})
}

func (c Client) RemoveDependencies(ctx context.Context, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "remove-dependencies"})
}

func (c Client) UninstallHelper(ctx context.Context, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "uninstall-helper"})
}

func (c Client) ExitHelper(ctx context.Context, opts MutationOptions) (MutationResult, error) {
	return c.mutate(ctx, opts, Request{Action: "exit-helper"})
}
