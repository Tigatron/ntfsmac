package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

func TestDiskArguments(t *testing.T) {
	d, r := fixture(t, "ntfs")
	for _, command := range []string{"mount", "unmount"} {
		invoke(t, d, "ERR_TARGET_REQUIRED", command, "--no-auth-prompt")
		for _, target := range []string{"", "disk", "Disk1", "disk9\n", "disk１", "disk1s", "rdisk4s2", "/dev/disk9", "disk2s3s4", "--invalid"} {
			invoke(t, d, "ERR_INVALID_ARGS", command, target)
		}
		invoke(t, d, "ERR_INVALID_ARGS", command, device, device)
		invoke(t, d, "ERR_INVALID_ARGS", command, device, "--dry-run", "--dry-run")
		invoke(t, d, "ERR_INVALID_ARGS", command, device, "--jsonl")
	}
	limit := "/Volumes/" + strings.Repeat("中", 338)
	if len(limit) != 1023 || !validPath(strings.TrimSuffix(limit, "中")+"ab") || !validPath("/Volumes/中文/👩‍💻") {
		t.Fatal("valid custom mount point rejected")
	}
	for _, path := range []string{"/Volumes/", "/Volumes/.", "/Volumes/a/", "/tmp/other", "/Volumes/../etc", "/Volumes/./a", "/Volumes/a\x00", "/Volumes/a\n", "/Volumes/a;test", "/Volumes/a//b", "/Volumes/a\u202eb", limit, limit + "x"} {
		invoke(t, d, "ERR_INVALID_ARGS", "unmount", path)
		invoke(t, d, "ERR_INVALID_ARGS", "mount", device, "--mount-point", path)
	}
	for _, args := range [][]string{{"mount", device, "--read-only", "--read-write"}, {"mount", device, "--fs-driver", "ext"},
		{"mount", device, "--fs-driver"}, {"mount", device, "--uuid"}, {"mount", device, "--uuid", ""}, {"mount", device, "--mount-point"},
		{"unmount", device, "--read-only"}, {"unmount", device, "--uuid", testUUID}, {"mount", device, "--force-backup"},
		{"mount", device, "--bitlocker-credential"}, {"mount", device, "--bitlocker-credential-stdin=bad"}, {"list", "--dry-run"}} {
		invoke(t, d, "ERR_INVALID_ARGS", args...)
	}
	if r.calls != 0 {
		t.Fatal("invalid input reached reader")
	}
}

// The bridge fixture checks request fields in memory. No request is written to disk.
func expectBridge(t *testing.T, fields ...string) xpc.Client {
	t.Helper()
	var body strings.Builder
	fields = append(fields, `"source":"cli"`, `"op_id":"`, fmt.Sprintf(`"caller_pid":%d`, os.Getpid()))
	for _, f := range fields {
		fmt.Fprintf(&body, "case \"$input\" in *'%s'*) ;; *) exit 12 ;; esac\n", f)
	}
	body.WriteString(okReply)
	return bridge(t, body.String())
}

func TestNoBrowseMount(t *testing.T) {
	d, _ := fixture(t, "ntfs")
	for _, enabled := range []bool{false, true} {
		args := []string{"mount", device, "--dry-run"}
		if enabled {
			args = append(args, "--no-browse")
		}
		if plan := invoke(t, d, "", args...).Data; plan["no_browse"] != enabled || plan["mode"] != "read-only" || plan["dry_run"] != true {
			t.Fatal(plan)
		}
	}
	d.XPC = expectBridge(t, `"action":"mount"`, `"read_only":false`, `"no_browse":true`)
	invoke(t, d, "", "mount", device, "--no-browse", "--read-write")
	invoke(t, d, "ERR_INVALID_ARGS", "unmount", device, "--no-browse")
	invoke(t, d, "ERR_INVALID_ARGS", "mount", device, "--no-browse=hard")
}

func TestStatusNoBrowse(t *testing.T) {
	d, r := fixture(t, "ntfs")
	for _, hidden := range []bool{false, true} {
		r.mounts = []volume.Mount{{Source: device + ".local:/mnt/data", Format: "nfs", Path: point, NoBrowse: hidden}}
		data := invoke(t, d, "", "status", device).Data
		value, present := data["no_browse"]
		if data["managed"] != true || present != hidden || present && value != true {
			t.Fatal(data)
		}
	}
}

func TestIdempotentMountNoBrowse(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		noBrowse   bool
		flags      []string
		mismatch   string
	}{
		{"ro/browsable", "read-only", false, nil, ""},
		{"ro/hide", "read-only", false, []string{"--no-browse"}, "可浏览"},
		{"ro/show", "read-only", true, nil, "省略 --no-browse"},
		{"ro/hidden", "read-only", true, []string{"--no-browse"}, ""},
		{"rw/browsable", "read-write", false, []string{"--read-write"}, ""},
		{"rw/hide", "read-write", false, []string{"--read-write", "--no-browse"}, "可浏览"},
		{"rw/show", "read-write", true, []string{"--read-write"}, "省略 --no-browse"},
		{"rw/hidden", "read-write", true, []string{"--read-write", "--no-browse"}, ""},
		{"ro/request-rw", "read-only", true, []string{"--read-write", "--no-browse"}, "读写模式"},
		{"rw/request-ro", "read-write", true, []string{"--no-browse"}, "读写模式"},
	} {
		for _, dryRun := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/dryRun=%t", tc.name, dryRun), func(t *testing.T) {
				d, r := fixture(t, "ntfs")
				r.mounts = []volume.Mount{{Source: device + ".local:/mnt/data", Format: "nfs", Path: point,
					ReadOnly: tc.mode == "read-only", NoBrowse: tc.noBrowse}}
				args := append([]string{"mount", device, "--idempotent"}, tc.flags...)
				if dryRun {
					args = append(args, "--dry-run")
				}
				if tc.mismatch != "" {
					got := invoke(t, d, "ERR_ALREADY_MOUNTED", args...)
					if got.Data["already_mounted"] == true || !strings.Contains(got.Error.Message, tc.mismatch) ||
						!strings.Contains(got.Error.Message, "先卸载") || !strings.Contains(got.Error.Hint, "--no-browse") {
						t.Fatalf("data=%v error=%+v", got.Data, got.Error)
					}
					return
				}
				plan := invoke(t, d, "", args...).Data
				if plan["already_mounted"] != true || plan["requires_auth"] != false || plan["no_browse"] != tc.noBrowse ||
					(plan["dry_run"] == true) != dryRun || plan["mode"] != tc.mode {
					t.Fatal(plan)
				}
			})
		}
	}
}

func TestMountRequestAndPolicy(t *testing.T) {
	d, _ := fixture(t, "ntfs")
	d.XPC = expectBridge(t, `"action":"mount"`, `"read_only":true`, `"confirm_target":true`, `"driver":"ntfs-3g"`, `"label":"`+label+`"`,
		`"size_text":"123456 B"`, `"format":"NTFS"`, `"uuid":"`+testUUID+`"`, `"mount_point":"/Volumes/归档 %20"`)
	r := invoke(t, d, "", "mount", device, "--uuid", strings.ToLower(testUUID), "--mount-point", "/Volumes/归档 %20")
	if r.Data["mode"] != "read-only" || !strings.Contains(auditLog(t, d), r.OpID) {
		t.Fatal(r)
	}
	cfg := config.Default()
	cfg.ConfirmCLIMutations, cfg.CLIDefaultReadOnly, cfg.DefaultFSDriver = false, false, "ntfs3"
	if err := config.Save(d.ConfigDir, cfg); err != nil {
		t.Fatal(err)
	}
	d.XPC = expectBridge(t, `"read_only":false`, `"confirm_target":false`, `"driver":"ntfs3"`)
	invoke(t, d, "", "mount", device)
	d.XPC = expectBridge(t, `"read_only":true`, `"confirm_target":false`, `"driver":"ntfs-3g"`)
	invoke(t, d, "", "mount", "--read-only", device, "--fs-driver", "ntfs-3g")
	for _, format := range []string{"ext2", "ext3", "ext4"} {
		d, _ := fixture(t, format)
		d.XPC = expectBridge(t, `"driver":"ext"`, `"read_only":false`)
		invoke(t, d, "", "mount", device, "--read-write", "--fs-driver", "ntfs3")
	}
	d, _ = fixture(t, "mbr")
	d.XPC = expectBridge(t, `"expected_token":"`+testUUID+`"`)
	invoke(t, d, "", "mount", device, "--uuid", strings.ToLower(testUUID))
}

func TestMountRequiresIdentityBeforePlanningOrAuthorization(t *testing.T) {
	for _, persistent := range []string{"", testUUID} {
		d, r := fixture(t, "mbr")
		r.token = ""
		r.info = encode(t, map[string]any{"DeviceIdentifier": device, "ParentWholeDisk": "disk91", "Content": "Windows_NTFS",
			"Internal": false, "WholeDisk": false, "PartitionMapPartition": true, "FilesystemType": "ntfs", "VolumeUUID": persistent})
		d.XPC = bridge(t, okReply)
		invoke(t, d, "", "list")
		for _, flags := range [][]string{nil, {"--dry-run"}, {"--no-auth-prompt"}, {"--read-write"}, {"--uuid", testUUID}} {
			invoke(t, d, "ERR_MEDIA_CHANGED", append([]string{"mount", device}, flags...)...)
		}
		r.token = "01234567-89AB-CDEF-0123-456789ABCDEF"
		fields := []string{`"expected_token":"` + r.token + `"`}
		if persistent != "" {
			fields = append(fields, `"expected_uuid":"`+persistent+`"`)
		}
		d.XPC = expectBridge(t, fields...)
		invoke(t, d, "", "mount", device)
	}
	d, r := fixture(t, "ntfs")
	r.info = encode(t, map[string]any{"DeviceIdentifier": device, "FilesystemType": "ntfs", "VirtualOrPhysical": "Physical", "Internal": false})
	invoke(t, d, "ERR_MEDIA_CHANGED", "mount", device, "--dry-run")
	invoke(t, d, "ERR_MEDIA_CHANGED", "mount", device, "--no-auth-prompt")
	invoke(t, d, "ERR_MEDIA_CHANGED", "mount", device)
}

func TestMountSendsPersistentUUID(t *testing.T) {
	for _, key := range []string{"VolumeUUID", "DiskUUID"} {
		d, r := fixture(t, "ntfs")
		r.info = encode(t, map[string]any{"DeviceIdentifier": device, "FilesystemType": "ntfs", "VirtualOrPhysical": "Physical",
			"Internal": false, key: strings.ToLower(testUUID)})
		d.XPC = expectBridge(t, `"expected_uuid":"`+testUUID+`"`)
		invoke(t, d, "", "mount", device)
		invoke(t, d, "", "mount", device, "--uuid", strings.ToLower(testUUID))
	}
}

func TestMountPreconditions(t *testing.T) {
	d, r := fixture(t, "ntfs")
	invoke(t, d, "ERR_TARGET_NOT_FOUND", "mount", "disk99", "--dry-run")
	invoke(t, d, "ERR_MEDIA_CHANGED", "mount", device, "--uuid", "different", "--dry-run")
	invoke(t, d, "ERR_BRIDGE_UNAVAILABLE", "mount", device)
	r.info = encode(t, map[string]any{"DeviceIdentifier": device, "FilesystemType": "ntfs", "VirtualOrPhysical": "Physical", "Internal": false, "WritableMedia": false, "DiskUUID": testUUID})
	invoke(t, d, "ERR_MEDIA_READ_ONLY", "mount", device, "--read-write", "--uuid", "changed")
	invoke(t, d, "", "mount", device, "--dry-run")
	invoke(t, d, "ERR_MEDIA_CHANGED", "mount", device, "--uuid", "other")
	r.info = encode(t, map[string]any{"DeviceIdentifier": device, "FilesystemType": "ntfs", "VirtualOrPhysical": "Physical", "Internal": true})
	invoke(t, d, "ERR_TARGET_NOT_FOUND", "mount", device)
	d, r = fixture(t, "exfat")
	invoke(t, d, "ERR_TARGET_NOT_FOUND", "mount", device)
	r.listErr = io.ErrUnexpectedEOF
	invoke(t, d, "ERR_UNREADABLE", "mount", device)
}

func TestDryRunNoPromptAndIdempotence(t *testing.T) {
	d, r := fixture(t, "ntfs")
	marker := filepath.Join(t.TempDir(), "called")
	d.XPC = bridge(t, "/usr/bin/touch '"+marker+"'\n"+okReply)
	d.Stdin = iotest.ErrReader(io.ErrUnexpectedEOF)
	r.mounts = []volume.Mount{{Source: "/dev/" + device, Format: "ntfs", Path: point, ReadOnly: true}}
	plan := invoke(t, d, "", "mount", device, "--dry-run", "--idempotent", "--no-auth-prompt", "--bitlocker-credential-stdin").Data
	if plan["mode"] != "read-only" || plan["confirm_target"] != true || plan["driver"] != "ntfs-3g" || plan["requires_auth"] != true || plan["dry_run"] != true || plan["device"] != device {
		t.Fatal(plan)
	}
	if _, err := os.Stat(filepath.Join(d.ConfigDir, "audit.jsonl")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote an audit")
	}
	invoke(t, d, "ERR_AUTH_REQUIRED", "mount", device, "--no-auth-prompt")
	r.mounts = nil
	for _, target := range []string{device, point} {
		if r := invoke(t, d, "", "unmount", target, "--idempotent", "--no-auth-prompt"); r.Data["already_unmounted"] != true {
			t.Fatal(r)
		}
	}
	r.mounts = []volume.Mount{{Source: device + ".local:/mnt/ntfsgo-" + device, Format: "nfs", Path: point, ReadOnly: true}}
	for _, mode := range []string{"--read-only", "--read-write"} {
		r.mounts[0].ReadOnly = mode == "--read-only"
		if s := invoke(t, d, "", "mount", device, "--idempotent", mode, "--no-auth-prompt"); s.Data["already_mounted"] != true {
			t.Fatal(s)
		}
		invoke(t, d, "ERR_MEDIA_CHANGED", "mount", device, "--idempotent", mode, "--uuid", "wrong")
	}
	invoke(t, d, "ERR_ALREADY_MOUNTED", "mount", device, "--idempotent", "--no-auth-prompt")
	invoke(t, d, "ERR_ALREADY_MOUNTED", "mount", device)
	invoke(t, d, "ERR_AUTH_REQUIRED", "unmount", point, "--no-auth-prompt")
	if plan := invoke(t, d, "", "unmount", point, "--dry-run").Data; plan["device"] != device || plan["dry_run"] != true || plan["confirm_target"] != true {
		t.Fatal(plan)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a short-circuited mutation invoked the bridge")
	}
	if log := auditLog(t, d); !strings.Contains(log, "ERR_AUTH_REQUIRED") || !strings.Contains(log, "ERR_MEDIA_CHANGED") {
		t.Fatal("missing refusal audit")
	}
}

func TestUnmountStateMatrix(t *testing.T) {
	managed := volume.Mount{Source: device + ".local:/mnt/data", Format: "nfs", Path: point}
	native := volume.Mount{Source: "/dev/" + device, Format: "ntfs", Path: point, ReadOnly: true}
	for _, tc := range []struct {
		state  string
		mounts []volume.Mount
		codes  [4]string
	}{
		{"managed", []volume.Mount{managed}, [4]string{"", "", "ERR_AUTH_REQUIRED", ""}},
		{"native", []volume.Mount{native}, [4]string{"ERR_NOT_MANAGED", "ERR_NOT_MANAGED", "ERR_NOT_MANAGED", "ERR_NOT_MANAGED"}},
		{"unmounted", nil, [4]string{"ERR_TARGET_NOT_FOUND", "ERR_TARGET_NOT_FOUND", "ERR_TARGET_NOT_FOUND", ""}},
		{"ambiguous", []volume.Mount{managed, managed}, [4]string{"ERR_MEDIA_CHANGED", "ERR_MEDIA_CHANGED", "ERR_MEDIA_CHANGED", "ERR_MEDIA_CHANGED"}},
	} {
		for _, target := range []string{device, point} {
			for i, flag := range []string{"", "--dry-run", "--no-auth-prompt", "--idempotent"} {
				t.Run(tc.state+"/"+target+"/"+flag, func(t *testing.T) {
					d, r := fixture(t, "ntfs")
					r.mounts = tc.mounts
					marker := filepath.Join(t.TempDir(), "called")
					d.XPC = bridge(t, "/usr/bin/touch '"+marker+"'\n"+okReply)
					args := []string{"unmount", target}
					if flag != "" {
						args = append(args, flag)
					}
					got := invoke(t, d, tc.codes[i], args...)
					if tc.state == "native" && (got.Data["device"] != device || got.Data["managed"] != false ||
						got.Data["mount_point"] != point || got.Data["native_mounted"] != true || !strings.Contains(got.Error.Hint, "diskutil unmount")) {
						t.Fatal(got)
					}
					noop := tc.state == "unmounted" && flag == "--idempotent"
					if (got.Data["already_unmounted"] == true) != noop || noop && got.Data["requires_auth"] != false {
						t.Fatal(got)
					}
					wantCall := tc.state == "managed" && (flag == "" || flag == "--idempotent")
					if _, err := os.Stat(marker); (err == nil) != wantCall {
						t.Fatalf("want bridge call %v, stat: %v", wantCall, err)
					}
					if flag == "--dry-run" || noop {
						if _, err := os.Stat(filepath.Join(d.ConfigDir, "audit.jsonl")); !os.IsNotExist(err) {
							t.Fatal("dry run or no-op was audited")
						}
						return
					}
					var entry config.AuditEntry
					if json.Unmarshal([]byte(auditLog(t, d)), &entry) != nil || entry.OpID != got.OpID ||
						(entry.ResultCode == "OK") != wantCall || !wantCall && entry.ResultCode != tc.codes[i] ||
						tc.state == "native" && entry.Device != device {
						t.Fatalf("unexpected audit: %+v", entry)
					}
				})
			}
		}
	}
}

func TestUnmountPolicyPrecedesOwnershipAndFlags(t *testing.T) {
	d, r := fixture(t, "ntfs")
	r.mounts = []volume.Mount{{Source: "/dev/" + device, Format: "ntfs", Path: point, ReadOnly: true}}
	cfg := config.Default()
	cfg.AllowCLIMutations = false
	if err := config.Save(d.ConfigDir, cfg); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--dry-run", "--no-auth-prompt", "--idempotent"} {
		invoke(t, d, "ERR_INVALID_ARGS", "unmount", "/Volumes/../bad", flag)
		for _, target := range []string{device, point} {
			invoke(t, d, "ERR_CLI_MUTATION_DISABLED", "unmount", target, flag)
		}
	}
	if r.calls != 0 {
		t.Fatal("invalid or disabled requests reached the mount table")
	}
}

func TestUnmountUnicodeAndNestedConflicts(t *testing.T) {
	d, r := fixture(t, "ntfs")
	const path = "/Volumes/Cafe\u0301/A"
	for _, other := range []string{"/Volumes/Café/A", "/Volumes/Café", "/Volumes/Café/A/子卷"} {
		r.mounts = []volume.Mount{{Source: device + ".local:/mnt/data", Format: "nfs", Path: path},
			{Source: "nas.local:/share", Format: "nfs", Path: other}}
		for _, target := range []string{device, path} {
			invoke(t, d, "ERR_MEDIA_CHANGED", "unmount", target, "--idempotent", "--dry-run", "--no-auth-prompt")
		}
		if got := invoke(t, d, "", "status", device); got.Data["managed"] != false || got.Data["access"] != "unknown" {
			t.Fatal(got)
		}
	}
}

func TestUnmountAndOwnership(t *testing.T) {
	d, r := fixture(t, "ntfs")
	r.mounts = []volume.Mount{{Source: device + "-1.local:/mnt/ntfsgo-" + device, Format: "nfs", Path: point}}
	d.XPC = expectBridge(t, `"action":"unmount"`, `"target":"`+point+`"`, `"confirm_target":true`)
	invoke(t, d, "", "unmount", point)
	invoke(t, d, "", "config", "set", "confirm_cli_mutations", "false")
	d.XPC = expectBridge(t, `"target":"`+device+`"`, `"confirm_target":false`)
	invoke(t, d, "", "unmount", device)
	if strings.Count(auditLog(t, d), device) != 2 {
		t.Fatal("missing device from unmount audit")
	}
	r.mounts = append(r.mounts, r.mounts[0])
	invoke(t, d, "ERR_MEDIA_CHANGED", "unmount", device, "--idempotent")
	invoke(t, d, "ERR_MEDIA_CHANGED", "unmount", point)
	r.mounts = []volume.Mount{{Source: "172.20.0.42:/Office", Format: "nfs", Path: point}}
	if got := invoke(t, d, "ERR_NOT_MANAGED", "unmount", point, "--idempotent"); got.Data["native_mounted"] != true || got.Data["device"] != "" {
		t.Fatal(got)
	}
	invoke(t, d, "ERR_TARGET_NOT_FOUND", "unmount", device)
	r.mounts = []volume.Mount{{Source: "172.20.0.42:/mnt/ntfsgo-" + device, Format: "nfs", Path: point}}
	for _, target := range []string{device, point} {
		invoke(t, d, "ERR_MEDIA_CHANGED", "unmount", target, "--idempotent")
		invoke(t, d, "ERR_MEDIA_CHANGED", "unmount", target, "--dry-run")
		invoke(t, d, "ERR_MEDIA_CHANGED", "unmount", target, "--no-auth-prompt")
	}
	r.mountErr = errors.New("no mounts")
	invoke(t, d, "ERR_UNREADABLE", "unmount", device, "--idempotent")
	invoke(t, d, "ERR_UNREADABLE", "mount", device, "--idempotent")
}

func TestBitLockerStdin(t *testing.T) {
	d, _ := fixture(t, "BitLocker")
	for _, input := range []string{"", "\n", "\r\n", "bad\nline", "bad\n\n", "bad\rline", "a\x00", "\xff", strings.Repeat("a", 257), strings.Repeat("密", 86)} {
		d.Stdin = strings.NewReader(input)
		invoke(t, d, "ERR_INVALID_ARGS", "mount", device, "--bitlocker-credential-stdin", "--no-auth-prompt")
	}
	d.Stdin = iotest.ErrReader(io.ErrUnexpectedEOF)
	invoke(t, d, "ERR_UNREADABLE", "mount", device, "--bitlocker-credential-stdin")
	for _, ending := range []string{"", "\n", "\r\n"} {
		input := strings.Repeat("Z", 256)
		d.Stdin = strings.NewReader(input + ending)
		d.XPC = bridge(t, `case "$input" in *'"recovery_key":"'Z*Z'"'*) ;; *) exit 3 ;; esac
[ -z "${ALFS_PASSPHRASE:-}" ]
`+okReply)
		out, stderr, code := runOutput(t, d, "mount", device, "--bitlocker-credential-stdin", "--jsonl")
		if code != 0 || stderr != "" || strings.Contains(out+auditLog(t, d), input[:16]) {
			t.Fatal("credential rejected or disclosed")
		}
	}
	d.XPC = bridge(t, `printf '%s' '{"ok":false,"error":{"code":"ERR_MOUNT_FAILED","message":"sensitive-text"}}'
exit 1`)
	d.Stdin = strings.NewReader("sensitive-text\n")
	out, stderr, status := runOutput(t, d, "mount", device, "--bitlocker-credential-stdin", "--json")
	if status == 0 || !strings.Contains(out, "ERR_MOUNT_FAILED") || strings.Contains(out+stderr+auditLog(t, d), "sensitive-text") {
		t.Fatal("credential or untrusted error echoed")
	}
}

func TestJSONL(t *testing.T) {
	d, reader := fixture(t, "ntfs")
	d.XPC = bridge(t, okReply)
	for _, cmd := range []string{"mount", "unmount"} {
		if cmd == "unmount" {
			reader.mounts = []volume.Mount{{Source: device + ".local:/mnt/data", Path: point, Format: "nfs"}}
		}
		for _, flag := range []string{"", "--dry-run", "--no-auth-prompt"} {
			args := []string{cmd, device, "--jsonl"}
			if flag != "" {
				args = append(args, flag)
			}
			out, stderr, code := runOutput(t, d, args...)
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			wantOK := flag != "--no-auth-prompt"
			if (code == 0) != wantOK || stderr != "" || len(lines) < 2 || flag == "" && len(lines) < 3 {
				t.Fatal(args, out, code)
			}
			id := ""
			for i, line := range lines {
				var r reply
				if json.Unmarshal([]byte(line), &r) != nil || r.Schema != 1 || r.Command != cmd || r.OpID == "" || i > 0 && r.OpID != id {
					t.Fatal(line)
				}
				id = r.OpID
				if i < len(lines)-1 {
					if r.Type != "stage" || i == 0 && r.Phase != "preflight" || i == 1 && r.Phase != "authorization" {
						t.Fatal(line)
					}
				} else if r.Type != "result" || r.OK != wantOK || !strings.Contains(line, `"error":`) || !strings.Contains(line, `"data":`) || !wantOK && r.Error.Code != "ERR_AUTH_REQUIRED" {
					t.Fatal(line)
				}
			}
		}
	}
}

func TestProgressCorrelatesOps(t *testing.T) {
	d, _ := fixture(t, "ntfs")
	writeRecord(t, d.OpsDir, "securing", 0)
	for _, id := range []string{"op1", "unrelated"} {
		var out bytes.Buffer
		d.Stdout = &out
		if err := d.progress("mount", device, id, func() error { time.Sleep(400 * time.Millisecond); return nil }); err != nil {
			t.Fatal(err)
		}
		if count := strings.Count(out.String(), `"securing"`); count > 1 || (count == 1) != (id == "op1") {
			t.Fatal(out.String())
		}
	}
}

func TestShim(t *testing.T) {
	d, _ := fixture(t, "ntfs")
	if s := invoke(t, d, "", "shim", "status").Data; s["state"] != "missing" {
		t.Fatal(s)
	}
	for _, args := range [][]string{{}, {"other"}, {"status", "--force-backup"}, {"install", "--restore-backup"}, {"uninstall", "--force-backup"}} {
		invoke(t, d, "ERR_INVALID_ARGS", append([]string{"shim"}, args...)...)
	}
	for _, sub := range []string{"install", "uninstall"} {
		invoke(t, d, "ERR_AUTH_REQUIRED", "shim", sub, "--no-auth-prompt")
	}
	d.XPC = expectBridge(t, `"action":"install-cli-shim"`, `"force_backup":true`)
	invoke(t, d, "", "shim", "install", "--force-backup")
	d.XPC = expectBridge(t, `"action":"uninstall-cli-shim"`, `"restore_backup":true`)
	invoke(t, d, "", "shim", "uninstall", "--restore-backup")
	d.XPC = bridge(t, `printf '%s' '{"ok":false,"data":{"conflict_type":"symlink"},"error":{"code":"ERR_SHIM_CONFLICT","message":"private"}}'
exit 1`)
	if got := invoke(t, d, "ERR_SHIM_CONFLICT", "shim", "install"); got.Data["conflict_type"] != "symlink" || strings.Contains(got.Error.Message, "private") {
		t.Fatal(got)
	}
	if !strings.Contains(auditLog(t, d), "ERR_SHIM_CONFLICT") {
		t.Fatal("missing conflict from audit")
	}
}

func TestAuditFailureDoesNotInviteASecondMutation(t *testing.T) {
	d, _ := fixture(t, "ntfs")
	d.XPC = bridge(t, okReply)
	if err := os.Mkdir(filepath.Join(d.ConfigDir, "audit.jsonl"), 0700); err != nil {
		t.Fatal(err)
	}
	if result := invoke(t, d, "", "mount", device); result.Data["audit_written"] != false {
		t.Fatal("missing audit failure notice")
	}
	if result := invoke(t, d, "ERR_AUTH_REQUIRED", "mount", device, "--no-auth-prompt"); !strings.Contains(result.Error.Hint, "审计") {
		t.Fatal("missing audit failure notice")
	}
	d.XPC = xpc.Client{}
	invoke(t, d, "ERR_BRIDGE_UNAVAILABLE", "shim", "install")
}

func TestHumanAndInvalidInput(t *testing.T) {
	d, _ := fixture(t, "ntfs")
	if _, stderr, status := runOutput(t, d); status != 2 || !strings.Contains(stderr, "ntfsgo list") {
		t.Fatal(status, stderr)
	}
	if out, _, status := runOutput(t, d, "mount", "--help"); status != 0 || !strings.Contains(out, "--mount-point") {
		t.Fatal(status, out)
	}
	if _, stderr, status := runOutput(t, d, "mount", device, "--no-auth-prompt"); status != 1 || !strings.Contains(stderr, "ERR_AUTH_REQUIRED") || strings.Contains(stderr, label) {
		t.Fatal("unexpected human-readable failure")
	}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d.Stdin = f
	invoke(t, d, "ERR_INVALID_ARGS", "mount", device, "--bitlocker-credential-stdin")
	invoke(t, d, "ERR_INVALID_ARGS", "list", "extra")
	invoke(t, d, "ERR_INVALID_ARGS", "preflight", "--dir", "relative")
	switch {
	case os.Geteuid() == 0:
		invoke(t, d, "ERR_UNSAFE_ROOT", "preflight", "--dir", "/")
	case runtime.GOOS == "darwin":
		invoke(t, d, "ERR_INVALID_ARGS", "preflight", "--dir", "/")
	default:
		invoke(t, d, "ERR_UNSUPPORTED", "preflight", "--dir", "/")
	}
}

func TestBridgeErrorMapping(t *testing.T) {
	for _, code := range strings.Fields("ERR_AUTH_REQUIRED ERR_AUTH_CANCELLED ERR_AUTH_DENIED ERR_HELPER_UNAVAILABLE ERR_MEDIA_CHANGED ERR_MOUNT_FAILED ERR_UNMOUNT_FAILED ERR_SHIM_CONFLICT ERR_SHIM_FOREIGN ERR_SHIM_TARGET ERR_SHIM_IO") {
		e := bridgeError(&xpc.Error{Code: code, Message: label}, "ERR_MOUNT_FAILED")
		if e.Code != code || e.Message == "" || strings.Contains(e.Message, label) {
			t.Fatal(e)
		}
	}
	for code, want := range map[string]string{"ERR_TIMEOUT": "ERR_UNMOUNT_FAILED", "ERR_INVALID_REQUEST": "ERR_INVALID_ARGS", "ERR_MEDIA_UNAVAILABLE": "ERR_MEDIA_CHANGED", "foreign": "ERR_UNMOUNT_FAILED"} {
		if got := bridgeError(&xpc.Error{Code: code}, "ERR_UNMOUNT_FAILED"); got.Code != want {
			t.Fatal(got)
		}
	}
}

func TestMountMediaSessionUUIDFlagUsesExpectedTokenOnly(t *testing.T) {
	d, _ := fixture(t, "mbr")
	d.XPC = bridge(t, `case "$input" in *'"expected_token":"'`+testUUID+`'"'*) ;; *) exit 3 ;; esac
case "$input" in *'"expected_uuid"'*) exit 4 ;; esac
`+okReply)
	invoke(t, d, "", "mount", device, "--uuid", testUUID)
	for _, bad := range []string{"/Volumes/..\u0301x", "/Volumes/a..\u0301"} {
		invoke(t, d, "ERR_INVALID_ARGS", "mount", device, "--mount-point", bad)
		invoke(t, d, "ERR_INVALID_ARGS", "unmount", bad)
	}
}
