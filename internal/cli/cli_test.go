package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/shim"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	"howett.net/plist"
)

const (
	testUUID = "CAFE0000-1234-5566-7788-010203040506"
	label    = "保密的卷 👩‍💻 %20"
	point    = "/Volumes/" + label
	device   = "disk91s1"
)

type fakeReader struct {
	info, list        []byte
	mounts            []volume.Mount
	listErr, mountErr error
	token             string
	calls             int
}

func (r *fakeReader) List(context.Context) ([]byte, error) {
	r.calls++
	return r.list, r.listErr
}
func (r *fakeReader) Info(_ context.Context, id string) ([]byte, error) {
	if id == "disk91" {
		return plist.Marshal(map[string]any{"DeviceIdentifier": id, "WholeDisk": true, "Content": "FDisk_partition_scheme",
			"VirtualOrPhysical": "Physical", "Internal": false}, plist.XMLFormat)
	}
	return r.info, nil
}
func (r *fakeReader) Mounts() ([]volume.Mount, error) {
	r.calls++
	return r.mounts, r.mountErr
}
func (r *fakeReader) Connection(context.Context, string) string { return r.token }

func encode(t *testing.T, value any) []byte {
	t.Helper()
	b, err := plist.Marshal(value, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fixture(t *testing.T, format string) (Deps, *fakeReader) {
	t.Helper()
	content := "Microsoft Basic Data"
	if format == "mbr" {
		content, format = "Windows_NTFS", "ntfs"
	}
	child := map[string]any{"DeviceIdentifier": device, "Content": content, "VolumeName": label}
	r := &fakeReader{list: encode(t, map[string]any{"AllDisksAndPartitions": []any{map[string]any{
		"DeviceIdentifier": "disk91", "Partitions": []any{child},
	}}})}
	child["FilesystemType"], child["TotalSize"], child["Internal"] = format, 123456, false
	child["VirtualOrPhysical"], child["ParentWholeDisk"] = "Physical", "disk91"
	if content == "Windows_NTFS" {
		r.token = testUUID
	} else {
		child["VolumeUUID"] = testUUID
	}
	r.info = encode(t, child)
	dir := t.TempDir()
	return Deps{Reader: r, ConfigDir: t.TempDir(), OpsDir: t.TempDir(),
		Defaults: func(_ context.Context, args ...string) ([]byte, error) {
			if strings.Join(args, " ") != "read com.apple.desktopservices DSDontWriteNetworkStores" {
				t.Fatalf("unexpected defaults call: %q", args)
			}
			return []byte("1\n"), nil
		},
		Shim: shim.InspectOptions{ShimPath: filepath.Join(dir, "ntfsgo"), PathEnv: dir, AppExecutable: "/fixture"}}, r
}

func bridge(t *testing.T, body string) xpc.Client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-xpc")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n[ \"$#\" -eq 0 ]\ninput=$(/bin/cat)\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return xpc.Client{BridgePath: path}
}

const okReply = `printf '%s' '{"ok":true,"data":{"exit_code":0}}'`

func runOutput(t *testing.T, d Deps, args ...string) (string, string, int) {
	t.Helper()
	var out, stderr bytes.Buffer
	d.Stdout, d.Stderr = &out, &stderr
	status := Run(t.Context(), args, d)
	return out.String(), stderr.String(), status
}

type reply struct {
	Schema  int            `json:"schema"`
	OK      bool           `json:"ok"`
	Command string         `json:"command"`
	OpID    string         `json:"op_id"`
	Type    string         `json:"type"`
	Phase   string         `json:"phase"`
	Data    map[string]any `json:"data"`
	Error   *Error         `json:"error"`
}

func invoke(t *testing.T, d Deps, want string, args ...string) reply {
	t.Helper()
	out, stderr, status := runOutput(t, d, append(args, "--json")...)
	var r reply
	if stderr != "" || json.Unmarshal([]byte(out), &r) != nil || r.Schema != 1 || r.Type != "" || r.OK != (want == "") || (status == 0) != r.OK ||
		(r.Command != "preflight" && !ops.ValidID(r.OpID)) || (r.OK && (r.Error != nil || r.Data == nil)) ||
		(!r.OK && (r.Error == nil || r.Error.Code != want || r.Error.Message == "")) {
		t.Fatalf("%q status %d, want %s, invalid response or error stream", args, status, want)
	}
	if !strings.Contains(out, `"data":`) || !strings.Contains(out, `"error":`) ||
		(!r.OK && (!strings.Contains(out, `"retryable":`) || !strings.Contains(out, `"hint":`))) {
		t.Fatal("missing required field", args)
	}
	return r
}

func writeRecord(t *testing.T, dir, phase string, age time.Duration) {
	t.Helper()
	now := time.Now().UTC().Add(-age).Format(time.RFC3339Nano)
	r := ops.Record{Schema: 1, Device: device, Source: "cli", Action: "mount", Mode: "read-only", OpID: "op1", Phase: phase, StartedAt: now, UpdatedAt: now}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, device+".json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestMultiCall(t *testing.T) {
	for _, cmd := range strings.Fields("list status mount unmount preflight diagnose shim config version help -h --help -v --version") {
		args := []string{cmd, "--json"}
		if yes, got := ShouldRunCLI(args); !yes || !slices.Equal(got, args) {
			t.Fatal(cmd, got)
		}
	}
	for _, args := range [][]string{nil, {}, {"-psn_0_123"}, {"--gui"}, {"-NSDocumentRevisionsDebugMode", "YES"}, {"other"}, {"--json"}} {
		if yes, _ := ShouldRunCLI(args); yes {
			t.Fatal(args)
		}
		if yes, got := ShouldRunCLI(append([]string{"--cli"}, args...)); !yes || !slices.Equal(got, args) {
			t.Fatal(args, got)
		}
	}
	for _, cmd := range []string{"help", "-h", "--help", "--cli"} {
		if out, stderr, status := runOutput(t, Deps{}, cmd); status != 0 || stderr != "" || !strings.Contains(out, "--idempotent") {
			t.Fatal(cmd, out, stderr, status)
		}
	}
	for _, cmd := range []string{"version", "-v", "--version"} {
		r := invoke(t, Deps{}, "", "--cli", cmd)
		if r.Command != "version" || r.Data["version"] != identity.Version {
			t.Fatal(r)
		}
	}
	invoke(t, Deps{}, "", "help")
	invoke(t, Deps{}, "ERR_INVALID_ARGS", "--cli", "--cli", "version")
}

func TestUnknownCommandDoesNotEchoInput(t *testing.T) {
	const private = "private-argument-42"
	for _, args := range [][]string{{private, "--json"}, {"--cli", private, "--json"}, {private, "--jsonl"}} {
		out, stderr, code := runOutput(t, Deps{}, args...)
		var r reply
		if code != 2 || strings.Contains(out+stderr, private) || json.Unmarshal([]byte(out), &r) != nil ||
			r.Command != "unknown" || r.Error == nil || r.Error.Code != "ERR_INVALID_ARGS" {
			t.Fatal("unknown command was reflected or misclassified")
		}
	}
}

func TestListStatusAndDiagnose(t *testing.T) {
	d, reader := fixture(t, "ntfs")
	d.XPC = bridge(t, `case "$input" in
  *'"action":"security-status"'*'"device":"disk91s1"'*) data='{"security":{"overall":"enforced"}}' ;;
  *'"action":"session-check"'*) data='{"active":false}' ;;
  *'"action":"helper-version"'*) data='{"version":"private/path"}' ;;
  *'"action":"fda-check"'*) data='{"granted":true}' ;;
  *) exit 10 ;;
esac
printf '{"ok":true,"data":%s}\n' "$data"`)
	if rows := invoke(t, d, "", "status").Data["drives"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
	if s := invoke(t, d, "", "status", device); s.Data["security"] != nil || s.Data["uuid"] != testUUID || s.Data["identity_kind"] != "VolumeUUID" {
		t.Fatal(s)
	}
	writeRecord(t, d.OpsDir, "probing", 0)
	for _, cmd := range []string{"list", "status"} {
		rows := invoke(t, d, "", cmd).Data["drives"].([]any)
		v := rows[0].(map[string]any)
		if len(rows) != 1 || v["device"] != device || v["name"] != label || v["active_op"].(map[string]any)["op_id"] != "op1" {
			t.Fatal(rows)
		}
	}
	reader.mounts = []volume.Mount{{Source: device + ".local:/mnt/data", Format: "nfs", Path: point}}
	if s := invoke(t, d, "", "status", device); s.Data["security"].(map[string]any)["overall"] != "enforced" {
		t.Fatal(s)
	}
	invoke(t, d, "ERR_TARGET_NOT_FOUND", "status", "disk42")
	invoke(t, d, "ERR_INVALID_ARGS", "status", "/dev/disk91s1")
	shadow := t.TempDir()
	if err := os.WriteFile(filepath.Join(shadow, "ntfsgo"), []byte("private"), 0700); err != nil {
		t.Fatal(err)
	}
	d.Shim.PathEnv = shadow
	s := invoke(t, d, "", "diagnose").Data
	if s["bridge"] != "available" || s["helper"] != "available" || s["fda"] != "granted" || s["active_ops"] != 1.0 || s["path_shadowed"] != true {
		t.Fatal(s)
	}
	for _, args := range [][]string{{"list"}, {"status"}, {"diagnose"}, {"diagnose", "--json"}} {
		out, stderr, code := runOutput(t, d, args...)
		if code != 0 || stderr != "" || strings.Contains(out, shadow) || strings.Contains(out, "private/path") || strings.Contains(out, label) || strings.Contains(out, testUUID) {
			t.Fatal("unredacted or missing output", args)
		}
	}
	d.XPC = xpc.Client{}
	if s := invoke(t, d, "", "status", device).Data; s["security"] != nil || s["managed"] != true {
		t.Fatal(s)
	}
	writeRecord(t, d.OpsDir, "done", time.Second)
	s = invoke(t, d, "", "diagnose").Data
	if s["bridge"] != "unavailable" || s["helper"] != "unavailable" || s["fda"] != "unavailable" || s["active_ops"] != 0.0 {
		t.Fatal(s)
	}
	reader.listErr = errors.New("private/path")
	invoke(t, d, "ERR_UNREADABLE", "list")
	invoke(t, d, "ERR_UNREADABLE", "status")
}

func TestDiagnoseNetworkStores(t *testing.T) {
	d, _ := fixture(t, "ntfs")
	if data := invoke(t, d, "", "diagnose").Data; data["ds_store_network_disabled"] != true {
		t.Fatal(data)
	}
	out, _, status := runOutput(t, d, "diagnose")
	if status != 0 || !strings.Contains(out, "ds_store_network_disabled=true") || !strings.Contains(out, "auto_open_finder=false") {
		t.Fatal(out)
	}
	d.Defaults = func(context.Context, ...string) ([]byte, error) { return nil, os.ErrNotExist }
	if data := invoke(t, d, "", "diagnose").Data; data["ds_store_network_disabled"] != false {
		t.Fatal(data)
	}
	invoke(t, d, "ERR_INVALID_ARGS", "config", "set", "ds_store_network_disabled", "true")
}

func TestStatusDuringDeviceHandoff(t *testing.T) {
	d, r := fixture(t, "ntfs")
	r.list = encode(t, map[string]any{"AllDisksAndPartitions": []any{}})
	writeRecord(t, d.OpsDir, "mounting_nfs", time.Second)
	if drives := invoke(t, d, "", "list").Data["drives"].([]any); len(drives) != 0 {
		t.Fatal(drives)
	}
	if s := invoke(t, d, "", "status", device).Data; s["verified"] != false || s["access"] != "unknown" || s["active_op"] == nil || s["security"] != nil {
		t.Fatal(s)
	}
	writeRecord(t, d.OpsDir, "probing", time.Hour)
	invoke(t, d, "ERR_TARGET_NOT_FOUND", "status", device)
}

func TestSettingsAndMutationPolicy(t *testing.T) {
	d, reader := fixture(t, "ntfs")
	values := map[string]any{"allow_cli_mutations": false, "confirm_cli_mutations": false, "cli_default_read_only": false,
		"default_fs_driver": "ntfs3", "preserve_private_relay": true, "auto_open_finder": true}
	for key, value := range values {
		invoke(t, d, "", "config", "set", key, fmt.Sprint(value))
		invoke(t, d, "ERR_INVALID_ARGS", "config", "set", key, "1")
		if v := invoke(t, d, "", "config", "get", key).Data[key]; v != value {
			t.Fatal(key, v, value)
		}
	}
	if len(invoke(t, d, "", "config", "get").Data) != len(values) {
		t.Fatal("unexpected configuration keys")
	}
	for _, args := range [][]string{{"get", "other"}, {"set", "unknown", "true"}, {"set", "allow_cli_mutations", "TRUE"},
		{"set", "default_fs_driver", "ext"}, {"get", "a", "b"}, {"set"}, {}, {"reset"}} {
		invoke(t, d, "ERR_INVALID_ARGS", append([]string{"config"}, args...)...)
	}
	for _, cmd := range []string{"mount", "unmount"} {
		invoke(t, d, "ERR_CLI_MUTATION_DISABLED", cmd, device)
		invoke(t, d, "ERR_CLI_MUTATION_DISABLED", cmd, device, "--dry-run")
	}
	if reader.calls != 0 {
		t.Fatal("disabled operations reached the reader")
	}
	log := auditLog(t, d)
	if strings.Count(log, "ERR_CLI_MUTATION_DISABLED") != 2 {
		t.Fatal("disabled dry runs must not be audited")
	}
	for _, args := range [][]string{{"list"}, {"status"}, {"preflight", "--sample"}, {"diagnose"}, {"shim", "status"}} {
		invoke(t, d, "", args...)
	}
	d.Stdin = strings.NewReader("valid.txt\n")
	invoke(t, d, "", "preflight", "--stdin", "--include-safe")
	invoke(t, d, "", "config", "set", "allow_cli_mutations", "true")
	if err := os.WriteFile(filepath.Join(d.ConfigDir, "config.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(t, d, "ERR_CONFIG_INVALID", "mount", device)
	invoke(t, d, "ERR_CONFIG_INVALID", "config", "get")
	invoke(t, d, "", "list")
}

func auditLog(t *testing.T, d Deps) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(d.ConfigDir, "audit.jsonl"))
	if err != nil || bytes.Contains(b, []byte(label)) || bytes.Contains(b, []byte("/Volumes/")) || bytes.Contains(b, []byte(testUUID)) {
		t.Fatal("invalid or unredacted audit log", err)
	}
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var entry config.AuditEntry
		if json.Unmarshal(line, &entry) != nil || entry.Source != "cli" || !ops.ValidID(entry.OpID) || entry.ResultCode == "" {
			t.Fatal("incomplete audit entry")
		}
	}
	return string(b)
}
