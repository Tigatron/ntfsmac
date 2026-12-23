package xpc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, body string) Client {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "test bridge")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return Client{BridgePath: bin}
}

func TestOnlyStdinCarriesCredentials(t *testing.T) {
	t.Setenv("UNRELATED_SECRET", "mock-credential")
	t.Setenv("ALFS_PASSPHRASE", "inherited")
	t.Setenv("NTFSGO_XPC_BIN", "invalid-override")
	client := fixture(t, `[ "$#" -eq 0 ]
[ -z "${UNRELATED_SECRET:-}${ALFS_PASSPHRASE:-}" ]
input=$(/bin/cat)
case "$input" in *'"recovery_key":"mock-credential"'*) ;; *) exit 10 ;; esac
case "$input" in *'"read_only":false'*'"confirm_target":false'*) ;; *) exit 11 ;; esac
printf '%s\n' '{"ok":true,"data":{"exit_code":0}}'`)
	no := false
	req := Request{Action: "mount", Device: "disk91s1", Source: "cli", ReadOnly: &no, ConfirmTarget: &no, RecoveryKey: "mock-credential"}
	result, err := client.Call(t.Context(), req)
	if err != nil || !result.OK || string(result.Data) != `{"exit_code":0}` {
		t.Fatalf("response %+v, err %v", result, err)
	}
}

func TestNonzeroStructuredError(t *testing.T) {
	client := fixture(t, `/bin/cat >/dev/null
printf '%s\n' 'private stderr' >&2
printf '%s\n' '{"ok":false,"error":{"code":"ERR_AUTH_REQUIRED","message":"locked","retryable":true}}'
exit 1`)
	response, err := client.Call(t.Context(), Request{Action: "mount", NoAuthPrompt: true})
	var failure *Error
	if response.OK || !errors.As(err, &failure) || !failure.Retryable || failure.Code != "ERR_AUTH_REQUIRED" || strings.Contains(err.Error(), "private") {
		t.Fatal(response, err)
	}
}

func TestShimTargetFromHelperThroughBridge(t *testing.T) {
	// XPCBridgeTests compares this exact envelope with both live anonymous XPC replies.
	client := fixture(t, `input=$(/bin/cat)
case "$input" in *'"action":"install-cli-shim"'*|*'"action":"uninstall-cli-shim"'*) ;; *) exit 10 ;; esac
/bin/cat ../../tests/xpc/err-shim-target.json
exit 1`)
	for _, action := range []string{"install-cli-shim", "uninstall-cli-shim"} {
		response, err := client.Call(t.Context(), Request{Action: action})
		var failure *Error
		if response.OK || !errors.As(err, &failure) || failure.Code != "ERR_SHIM_TARGET" || failure.Retryable || response.Error != failure {
			t.Fatalf("%s: %+v, %v", action, response, err)
		}
	}
}

func TestDeadlineAndInvalidMessages(t *testing.T) {
	client := fixture(t, `exec /bin/sleep 10`)
	client.Timeout = 75 * time.Millisecond
	start := time.Now()
	_, err := client.Call(t.Context(), Request{Action: "session-check"})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatal(err, time.Since(start))
	}
	for _, body := range []string{
		`printf '%s' '{"ok":true,"data":{}}{}'`, `printf '%s' '{"ok":true}'`,
		`printf '%s' '{"ok":true,"data":{}}'; exit 1`, `printf '%s' 'private-key'`,
		`printf '{"ok":true,"data":"%070000d"}' 1`,
	} {
		client := fixture(t, "/bin/cat >/dev/null\n"+body)
		_, err := client.Call(t.Context(), Request{Action: "session-check"})
		if err == nil || strings.Contains(err.Error(), "private-key") {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestDefaultClientIgnoresBridgeEnvironment(t *testing.T) {
	if want := os.Getenv("NTFSGO_TEST_BUNDLED_BRIDGE"); want != "" {
		got, err := (Client{}).resolveBinary()
		if err != nil || got != want {
			t.Fatalf("resolved %q, %v, want bundled bridge %q", got, err, want)
		}
		return
	}

	// Re-exec this test in a real bundle layout so os.Executable finds the sibling.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "NTFSGo.app", "Contents", "MacOS")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dir, "NTFSGo")
	if err := os.WriteFile(app, binary, 0700); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(dir, "ntfsgo-xpc")
	if err := os.WriteFile(sibling, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NTFSGO_XPC_BIN", fixture(t, `exit 1`).BridgePath)
	if _, err := ResolveBinary(); err == nil {
		t.Fatal("accepted an environment override outside an app bundle")
	}
	cmd := exec.Command(app, "-test.run=^TestDefaultClientIgnoresBridgeEnvironment$")
	cmd.Env = append(os.Environ(), "NTFSGO_TEST_BUNDLED_BRIDGE="+sibling)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bundled client: %v\n%s", err, out)
	}
}

func TestRejectsUnsafeBridgePaths(t *testing.T) {
	valid := fixture(t, `exit 0`).BridgePath
	dir := t.TempDir()
	link := filepath.Join(dir, "bridge")
	parent := filepath.Join(dir, "linked-dir")
	plain := filepath.Join(dir, "not-executable")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(valid), parent); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("not executable"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{" ", "ntfsgo-xpc", "./ntfsgo-xpc", "/tmp/../bin/true", link, dir, plain, filepath.Join(parent, filepath.Base(valid))} {
		if _, err := (Client{BridgePath: path}).resolveBinary(); err == nil {
			t.Errorf("unsafe client path accepted: %q", path)
		}
	}
}

func TestRealBridgeWhenProvided(t *testing.T) {
	path := os.Getenv("NTFSGO_XPC_BIN")
	if path == "" {
		t.Skip("no live bridge provided")
	}
	client := Client{BridgePath: path}
	r, err := client.Call(t.Context(), Request{Action: "session-check"})
	var data struct {
		Active *bool `json:"active"`
	}
	if err != nil || !r.OK || json.Unmarshal(r.Data, &data) != nil || data.Active == nil {
		t.Fatal(r, err)
	}
	_, err = client.Call(t.Context(), Request{Action: "mount", NoAuthPrompt: true})
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != "ERR_AUTH_REQUIRED" {
		t.Fatal(err)
	}
}
