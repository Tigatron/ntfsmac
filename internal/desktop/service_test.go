package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/Tigatron/ntfsgo/internal/preflight"
	"github.com/Tigatron/ntfsgo/internal/shim"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	"howett.net/plist"
)

const (
	device     = "disk81s1"
	uuid       = "ABCDEF12-1234-1234-1234-FEDCBA987654"
	connection = "87654321-4321-8765-0987-333333331111"
	label      = "外置 <img src=x> 资料 %20"
	mountPath  = "/Volumes/" + label
)

type medium struct {
	format, uuid, diskUUID, session string
	mounts                          []volume.Mount
	incomplete                      bool
}

type reader struct {
	medium
	next  []medium
	scans atomic.Int32
}

func (r *reader) List(context.Context) ([]byte, error) {
	r.scans.Add(1)
	if len(r.next) > 0 {
		r.medium, r.next = r.next[0], r.next[1:]
	}
	parts := []any{map[string]any{"DeviceIdentifier": device, "Content": "Windows_NTFS"}}
	if r.incomplete {
		parts = append(parts, map[string]any{"Content": "Windows_NTFS"})
	}
	return plist.Marshal(map[string]any{"AllDisksAndPartitions": []any{map[string]any{
		"DeviceIdentifier": "disk81", "Partitions": parts,
	}}}, plist.XMLFormat)
}
func (r *reader) Info(context.Context, string) ([]byte, error) {
	return plist.Marshal(map[string]any{"DeviceIdentifier": device, "ParentWholeDisk": "disk81", "VolumeName": label,
		"VirtualOrPhysical": "Physical", "Internal": false, "Content": r.format, "VolumeUUID": r.uuid, "DiskUUID": r.diskUUID}, plist.XMLFormat)
}
func (r *reader) Mounts() ([]volume.Mount, error)           { return r.mounts, nil }
func (r *reader) Connection(context.Context, string) string { return r.session }

func disk(access string) medium {
	m := medium{format: "Windows_NTFS", uuid: uuid, session: connection}
	switch access {
	case "native":
		m.mounts = []volume.Mount{{Source: "/dev/" + device, Path: mountPath, Format: "ntfs", ReadOnly: true}}
	case "ro", "rw":
		m.mounts = []volume.Mount{{Source: device + ".local:/mnt/data", Path: mountPath, Format: "nfs", ReadOnly: access == "ro"}}
	case "locked":
		m.format = "BitLocker"
	}
	return m
}

// Use the real typed client with a private synthetic child. Never persist a
// credential-bearing message, including when deliberately simulating an echo.
func fixture(t *testing.T, access string) (*Desktop, *reader) {
	t.Helper()
	dir := t.TempDir()
	r := &reader{medium: disk(access)}
	bridge := filepath.Join(dir, "bridge")
	script := `#!/bin/sh
set -eu
req=$(cat)
case "$req" in
  *'"action":"session-check"'*) data='{"active":true}';;
  *'"action":"helper-version"'*) data='{"version":"5.0"}';;
  *'"action":"fda-check"'*) data='{"granted":true}';;
  *'"action":"security-status"'*) data='{"security":{"overall":"enforced"}}';;
  *'"recovery_key"'*)
    [ "$#" = 0 ] && ! env | grep -q fake-unlock && case "$req" in
      *'"action":"mount"'*'"recovery_key":"fake-unlock"'*) printf '%s\n' '{"ok":false,"error":{"code":"ERR_MOUNT_FAILED","message":"fake-unlock"}}'; exit 1;;
    esac
    exit 2;;
  *'"action":"install-cli-shim"'*)
    printf '%s\n' '{"ok":false,"data":{"conflict_type":"symlink"},"error":{"code":"ERR_SHIM_CONFLICT","message":"private"}}'; exit 1;;
  *) printf '%s\n' "$req" >> "${0%/*}/calls"; data='{"exit_code":0}';;
esac
printf '{"ok":true,"data":%s}\n' "$data"
`
	if err := os.WriteFile(bridge, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return &Desktop{reader: r, client: xpc.Client{BridgePath: bridge}, configDir: dir, opsDir: filepath.Join(dir, "ops"),
		defaults: func(_ context.Context, args ...string) ([]byte, error) {
			if !slices.Equal(args, []string{"read", "com.apple.desktopservices", "DSDontWriteNetworkStores"}) {
				t.Fatalf("unexpected defaults call: %q", args)
			}
			return nil, os.ErrNotExist
		},
		shimOpts: shim.InspectOptions{PathEnv: dir, ShimPath: filepath.Join(dir, "ntfsgo")}}, r
}
func first(t *testing.T, d *Desktop) DriveView {
	t.Helper()
	s := d.Refresh(t.Context())
	if s.Fault != "" || len(s.Drives) != 1 || s.Diagnose.Bridge != "available" {
		t.Fatalf("bad snapshot: %+v", s)
	}
	return s.Drives[0]
}
func calls(t *testing.T, d *Desktop) []xpc.Request {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(d.configDir, "calls"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var got []xpc.Request
	for line := range strings.Lines(string(b)) {
		var request xpc.Request
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		got = append(got, request)
	}
	return got
}
func TestNativeAccessAndStaleSnapshots(t *testing.T) {
	d, r := fixture(t, "native")
	v := first(t, d)
	if v.Managed || !slices.Equal(v.Actions, []string{"mount", "mountReadOnly", "reveal", "copy"}) {
		t.Fatal(v.Actions)
	}
	var copied, opened string
	d.copyText = func(s string) { copied = s }
	d.open = func(_ context.Context, s string) error { opened = s; return nil }
	for _, action := range []string{"reveal", "copy"} {
		if _, err := d.Act(t.Context(), device, v.Fingerprint, action, ""); err != nil {
			t.Fatal(err)
		}
	}
	if copied != mountPath || opened != mountPath {
		t.Fatal("path changed")
	}
	for _, action := range []string{"unmount", "remountReadWrite", "open", "mount -f"} {
		if _, err := d.Act(t.Context(), device, v.Fingerprint, action, ""); !errors.Is(err, volume.ErrChanged) {
			t.Fatal(action, err)
		}
	}
	if _, err := d.Act(t.Context(), device, v.Fingerprint, "mount", "unwanted"); err == nil {
		t.Fatal("unexpected credential")
	}
	copied, opened = "", ""
	r.session = uuid
	for _, action := range actions {
		if _, err := d.Act(t.Context(), device, v.Fingerprint, action, ""); !errors.Is(err, volume.ErrChanged) {
			t.Fatal(action, err)
		}
	}
	if copied != "" || opened != "" || len(calls(t, d)) != 0 {
		t.Fatal("stale action reached system")
	}
}

func TestUnidentifiedMountCannotReachHelper(t *testing.T) {
	d, reader := fixture(t, "ro")
	reader.uuid, reader.session = "", ""
	v := first(t, d)
	if !v.Managed || !slices.Equal(v.Actions, []string{"reveal", "copy"}) {
		t.Fatal(v.Actions)
	}
	if _, err := d.Act(t.Context(), device, v.Fingerprint, "unmount", ""); !errors.Is(err, volume.ErrChanged) || len(calls(t, d)) != 0 {
		t.Fatal("unmount without a media identity", err)
	}
}

func TestAutoOpenFinder(t *testing.T) {
	for _, tc := range []struct {
		action, before, after string
	}{
		{"mount", "off", "rw"}, {"mountReadOnly", "off", "ro"},
		{"remountReadWrite", "ro", "rw"}, {"remountReadOnly", "rw", "ro"},
	} {
		for _, enabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/enabled=%t", tc.action, enabled), func(t *testing.T) {
				d, r := fixture(t, tc.before)
				if enabled {
					if _, err := d.UpdateConfig(t.Context(), "auto_open_finder", "true"); err != nil {
						t.Fatal(err)
					}
				}
				v := first(t, d)
				r.next = []medium{disk(tc.before)}
				if strings.HasPrefix(tc.action, "remount") {
					r.next = append(r.next, disk("off"))
				}
				final := disk(tc.after)
				final.mounts[0].Path = mountPath + " 2"
				r.next = append(r.next, final)
				var opened []string
				d.open = func(_ context.Context, path string) error {
					opened = append(opened, path)
					return errors.New("Finder unavailable")
				}
				if _, err := d.Act(t.Context(), device, v.Fingerprint, tc.action, ""); err != nil {
					t.Fatal(err)
				}
				if enabled && !slices.Equal(opened, []string{final.mounts[0].Path}) || !enabled && len(opened) != 0 {
					t.Fatalf("unexpected Finder calls: %q", opened)
				}
			})
		}
	}
}

func TestRefreshReusesVerifiedMountOnce(t *testing.T) {
	for _, action := range []string{"mount", "remountReadWrite"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			d, r := fixture(t, "off")
			r.next = []medium{disk("off"), disk("off"), disk("rw")}
			if action == "remountReadWrite" {
				r.next = []medium{disk("ro"), disk("ro"), disk("off"), disk("rw")}
			}
			want := int32(len(r.next))
			v := first(t, d)
			if _, err := d.Act(ctx, device, v.Fingerprint, action, ""); err != nil {
				t.Fatal(err)
			}
			if r.scans.Load() != want {
				t.Fatalf("missing action revalidation, scans=%d, want %d", r.scans.Load(), want)
			}

			// Change everything but the verified listing before the first Refresh.
			r.medium = disk("off")
			cfg := config.Default()
			cfg.AutoOpenFinder = true
			if err := config.Save(d.configDir, cfg); err != nil {
				t.Fatal(err)
			}
			d.defaults = func(context.Context, ...string) ([]byte, error) { return []byte("1"), nil }
			if err := os.Mkdir(d.opsDir, 0700); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Format(time.RFC3339Nano)
			record := ops.Record{Schema: 1, Device: device, Source: "gui", Action: "mount", Mode: "read-write", OpID: "in-progress", Phase: "securing", StartedAt: now, UpdatedAt: now}
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d.opsDir, device+".json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			s := d.Refresh(ctx)
			if r.scans.Load() != want || s.Fault != "" || len(s.Drives) != 1 || s.Drives[0].Access != "rw" {
				t.Fatalf("verified listing not reused, scans=%d snapshot=%+v", r.scans.Load(), s)
			}
			if s.Config != cfg || !s.DSStoreNetworkDisabled || s.Diagnose.Bridge != "available" || s.ShimStatus.State != "missing" ||
				len(s.Audit) == 0 || s.Audit[0].Action != "mount" || s.Security[device] == nil || s.Security[device].Overall != "enforced" ||
				len(s.Ops) != 1 || s.Drives[0].ActiveOp == nil || *s.Drives[0].ActiveOp != record || len(s.Drives[0].Actions) != 0 {
				t.Fatalf("refresh reused data outside the listing: %+v", s)
			}
			if next := first(t, d); r.scans.Load() != want+1 || next.Access != "off" {
				t.Fatalf("second refresh skipped the reader, scans=%d drive=%+v", r.scans.Load(), next)
			}
		})
	}
}

func TestIncompleteMountScanIsNotReused(t *testing.T) {
	d, r := fixture(t, "off")
	v := first(t, d)
	final := disk("ro")
	final.incomplete = true // The target is valid, but another partition has no ID.
	r.next = []medium{disk("off"), final, disk("ro")}
	if _, err := d.Act(t.Context(), device, v.Fingerprint, "mountReadOnly", ""); err != nil {
		t.Fatal(err)
	}
	if next := first(t, d); r.scans.Load() != 4 || next.Access != "ro" {
		t.Fatalf("incomplete verification was reused, scans=%d drive=%+v", r.scans.Load(), next)
	}
}

func TestVerifiedScanInvalidation(t *testing.T) {
	for _, reason := range []string{"manual", "expired", "demo", "unmount", "invalid", "failed-remount"} {
		t.Run(reason, func(t *testing.T) {
			ctx := t.Context()
			d, r := fixture(t, "off")
			v := first(t, d)
			r.next = []medium{disk("off"), disk("rw")}
			if _, err := d.Act(ctx, device, v.Fingerprint, "mount", ""); err != nil {
				t.Fatal(err)
			}
			d.mu.Lock()
			scan := d.recentScan
			if scan != nil && reason == "expired" {
				scan.at = time.Now().Add(-2100 * time.Millisecond)
			}
			d.mu.Unlock()
			if scan == nil {
				t.Fatal("missing verified scan")
			}
			token := scan.listing.Drives[0].Token
			switch reason {
			case "manual":
				d.ClearCachedScan()
			case "demo":
				d.SetDemo(ctx, true)
				if _, ok := d.takeRecentScan(); ok {
					t.Fatal("real listing survived switching to demo")
				}
				d.SetDemo(ctx, false)
			case "unmount":
				if _, err := d.Act(ctx, device, token, "unmount", ""); err != nil {
					t.Fatal(err)
				}
			case "invalid":
				if _, err := d.Act(ctx, device, "", "mount", ""); err == nil {
					t.Fatal("accepted invalid token")
				}
			case "failed-remount":
				r.next = []medium{disk("rw"), disk("off"), disk("rw")}
				if _, err := d.Act(ctx, device, token, "remountReadOnly", ""); err == nil {
					t.Fatal("accepted wrong final mode")
				}
			}
			r.medium = disk("off")
			before := r.scans.Load()
			if next := first(t, d); r.scans.Load() != before+1 || next.Access != "off" {
				t.Fatalf("stale listing after %s: %+v", reason, next)
			}
		})
	}
}

func TestRecentScanIsolatedAndSingleConsumer(t *testing.T) {
	d := &Desktop{}
	listing := volume.Listing{MountsAvailable: true, Drives: []volume.Drive{{ID: device, Access: "rw"}}}
	d.setRecentScan(listing)
	listing.Drives[0].Access = "off"
	var hits atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got, ok := d.takeRecentScan(); ok {
				hits.Add(1)
				if got.Drives[0].Access != "rw" {
					t.Error("cached slice shared with caller")
				}
			}
		})
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatalf("cache hits=%d, want 1", hits.Load())
	}
}

func TestRemountRevalidatesBothSteps(t *testing.T) {
	for _, tc := range []struct {
		result  string
		count   int
		success bool
	}{
		{"rw", 2, true}, {"ro", 2, false}, {"changed", 1, false}, {"replaced", 2, false},
	} {
		t.Run(tc.result, func(t *testing.T) {
			d, r := fixture(t, "ro")
			v := first(t, d)
			r.next = []medium{disk("ro"), disk("off"), disk(tc.result)}
			if tc.result == "changed" {
				r.next[1].session = uuid
			}
			if tc.result == "replaced" {
				r.next[2] = disk("rw")
				r.next[2].uuid = connection
			}
			_, err := d.Act(t.Context(), device, v.Fingerprint, "remountReadWrite", "")
			if (err == nil) != tc.success {
				t.Fatalf("result %s, error %v", tc.result, err)
			}
			got := calls(t, d)
			if len(got) != tc.count {
				t.Fatalf("expected %d calls, got %d, %v", tc.count, len(got), err)
			}
			for i, req := range got {
				if req.Action != []string{"unmount", "mount"}[i] || req.Source != "gui" || req.Device != device || req.ExpectedToken != connection || req.ExpectedUUID != uuid || req.TargetSummary == nil || req.TargetSummary.Label != label || req.OpID == "" || req.NoAuthPrompt {
					t.Fatal(req)
				}
			}
			if len(got) == 2 && (got[0].OpID == got[1].OpID || got[1].ReadOnly == nil || *got[1].ReadOnly || got[1].Driver != "ntfs-3g") {
				t.Fatal("incorrect second authorization")
			}
		})
	}
}
func TestCredentialRedactionAndShimConflict(t *testing.T) {
	d, _ := fixture(t, "locked")
	v := first(t, d)
	for _, key := range []string{"", "bad\nkey", strings.Repeat("密", 86)} {
		if _, err := d.Act(t.Context(), device, v.Fingerprint, "mountReadOnly", key); err == nil {
			t.Fatal("accepted invalid key")
		}
	}
	if _, err := d.Act(t.Context(), device, v.Fingerprint, "mountReadOnly", "fake-unlock"); err == nil || !strings.Contains(err.Error(), "ERR_MOUNT_FAILED") || strings.Contains(err.Error(), "fake-unlock") {
		t.Fatal("unsafe failure")
	}
	result, err := d.InstallCLIShim(t.Context(), false)
	if err != nil || result.Code != "ERR_SHIM_CONFLICT" || result.ConflictType != "symlink" {
		t.Fatal(result, err)
	}
	b, err := os.ReadFile(filepath.Join(d.configDir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), "\n") != 2 {
		t.Fatal("audit count")
	}
	for _, secret := range []string{"fake-unlock", "外置", uuid, "private", device + ".local"} {
		if strings.Contains(string(b)+d.InspectReport(t.Context()), secret) {
			t.Fatal("sensitive data escaped")
		}
	}
}
func TestSnapshotConfigAndRemoval(t *testing.T) {
	d, r := fixture(t, "ro")
	for _, pair := range [][2]string{{"default_fs_driver", "bad"}, {"unknown", "true"}, {"allow_cli_mutations", "1"}} {
		if _, err := d.UpdateConfig(t.Context(), pair[0], pair[1]); err == nil {
			t.Fatal(pair)
		}
	}
	if _, err := d.UpdateConfig(t.Context(), "default_fs_driver", "ntfs3"); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		if err := config.AppendAudit(d.configDir, config.AuditEntry{Source: "cli", Action: "mount", Device: device, ResultCode: "OK", OpID: fmt.Sprintf("op%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(d.opsDir, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	b, _ := json.Marshal(ops.Record{Schema: 1, Device: device, Source: "cli", Action: "mount", Mode: "read-only", OpID: "busy", Phase: "probing", StartedAt: now, UpdatedAt: now})
	file := filepath.Join(d.opsDir, device+".json")
	if err := os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
	s := d.Refresh(t.Context())
	if s.Config.DefaultFSDriver != "ntfs3" || len(s.Audit) != 10 || s.Audit[0].OpID != "op11" || s.Security[device].Overall != "enforced" || s.Drives[0].ActiveOp == nil || len(s.Drives[0].Actions) != 0 {
		t.Fatalf("bad aggregation: %+v", s)
	}
	if _, err := d.Act(t.Context(), device, s.Drives[0].Fingerprint, "unmount", ""); !errors.Is(err, busy) {
		t.Fatal(err)
	}
	if _, err := d.UninstallAll(t.Context()); err == nil {
		t.Fatal("active managed mount")
	}
	r.medium = disk("off")
	if _, err := d.UninstallAll(t.Context()); err == nil {
		t.Fatal("operation active")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UninstallAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := calls(t, d)
	if len(got) != 2 || got[0].Action != "remove-dependencies" || got[1].Action != "uninstall-helper" {
		t.Fatal(got)
	}
}

func TestDSStorePolicy(t *testing.T) {
	d, _ := fixture(t, "off")
	ctx := t.Context()
	var disabled, fail bool
	var writes []string
	hints := 0
	d.changed = func() { hints++ }
	d.defaults = func(ctx context.Context, args ...string) ([]byte, error) {
		if slices.Equal(args, []string{"read", "com.apple.desktopservices", "DSDontWriteNetworkStores"}) {
			return fmt.Append(nil, disabled), nil
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second || len(args) != 5 ||
			!slices.Equal(args[:4], []string{"write", "com.apple.desktopservices", "DSDontWriteNetworkStores", "-bool"}) {
			t.Fatal(deadline, args)
		}
		writes = append(writes, args[4])
		if fail {
			return nil, errors.New("private-output")
		}
		disabled = args[4] == "true"
		return []byte("private-output"), nil
	}
	if d.Refresh(ctx).DSStoreNetworkDisabled || len(writes) != 0 {
		t.Fatal("refresh changed Finder preferences")
	}
	for i, want := range []bool{true, false} {
		result, err := d.SetDSStoreNetworkDisabled(ctx, want)
		if err != nil || !strings.Contains(result.Message, "重启访达") || d.Refresh(ctx).DSStoreNetworkDisabled != want || hints != i+1 {
			t.Fatal(result, err, hints)
		}
	}
	fail = true
	if _, err := d.SetDSStoreNetworkDisabled(ctx, true); err == nil || strings.Contains(err.Error(), "private-output") || hints != 2 {
		t.Fatal(err, hints)
	}
	s := d.Refresh(ctx)
	if s.DSStoreNetworkDisabled || !slices.Equal(writes, []string{"true", "false", "true"}) || len(s.Audit) != 2 {
		t.Fatal(writes, s.Audit)
	}
	for _, e := range s.Audit {
		if e.Action != "set-ds-store-policy" || e.Source != "gui" || e.ResultCode != "OK" || e.Device != "" || e.Mode != "" {
			t.Fatal(e)
		}
	}
	if b, err := os.ReadFile(filepath.Join(d.configDir, "audit.jsonl")); err != nil || strings.Contains(string(b), "private-output") {
		t.Fatal("unexpected audit contents", err)
	}
}

func TestDemoDSStorePolicy(t *testing.T) {
	d := newDesktop(true)
	d.defaults = func(context.Context, ...string) ([]byte, error) {
		t.Fatal("demo reached defaults")
		return nil, nil
	}
	hints := 0
	d.changed = func() { hints++ }
	if d.Refresh(t.Context()).DSStoreNetworkDisabled {
		t.Fatal("unexpected demo default")
	}
	for i, disabled := range []bool{true, false} {
		r, err := d.SetDSStoreNetworkDisabled(t.Context(), disabled)
		s := d.Refresh(t.Context())
		if err != nil || !strings.Contains(r.Message, "演示模式") || s.DSStoreNetworkDisabled != disabled || hints != i+1 || len(s.Audit) != 0 {
			t.Fatal(r, err, hints)
		}
	}
}

func TestWindowChangeNotifications(t *testing.T) {
	d := newDesktop(true)
	ctx := t.Context()
	hints := 0
	d.changed = func() { hints++ }
	v := d.Refresh(ctx).Drives[0]
	if _, err := d.Act(ctx, v.ID, v.Fingerprint, "unmount", ""); err != nil || hints != 1 {
		t.Fatal("tray action did not refresh workbench", err, hints)
	}
	if _, err := d.Act(ctx, v.ID, v.Fingerprint, "unmount", ""); err == nil || hints != 1 {
		t.Fatal("stale action emitted an update")
	}
	if _, err := d.UpdateConfig(ctx, "confirm_cli_mutations", "false"); err != nil || hints != 2 {
		t.Fatal("setting did not refresh tray", err, hints)
	}
	if _, err := d.InstallCLIShim(ctx, true); err != nil || hints != 3 {
		t.Fatal("shim did not refresh tray", err, hints)
	}
	s := d.Refresh(ctx)
	if s.Drives[0].Managed || s.Config.ConfirmCLIMutations || s.ShimStatus.State != "managed" || hints != 3 {
		t.Fatal("refresh lost changes or triggered a feedback loop")
	}
}

func TestDemoIsolationAndPreflight(t *testing.T) {
	d := newDesktop(true)
	ctx := t.Context()
	d.copyText = func(string) { t.Fatal("clipboard reached") }
	d.open = func(context.Context, string) error { t.Fatal("system reached"); return nil }
	d.pickDir = func(context.Context) ([]string, error) { t.Fatal("picker reached"); return nil, nil }
	s := d.SetDemo(ctx, false)
	if !s.Pinned || !s.Demo || len(s.Drives) != 3 || !s.Drives[1].Dirty {
		t.Fatal(s)
	}
	if _, err := d.UpdateConfig(ctx, "allow_cli_mutations", "false"); err != nil || d.Refresh(ctx).Config.AllowCLIMutations {
		t.Fatal(err)
	}
	if _, err := d.CopyText(ctx, strings.Repeat("a", 65536)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CopyText(ctx, strings.Repeat("字", 21846)); err == nil {
		t.Fatal("oversize copy")
	}
	if err := d.OpenSystemSettingsFDA(ctx); err == nil {
		t.Fatal("settings in demo")
	}
	v := s.Drives[0]
	for _, action := range []string{"copy", "reveal", "unmount"} {
		if _, err := d.Act(ctx, v.ID, v.Fingerprint, action, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Act(ctx, v.ID, v.Fingerprint, "unmount", ""); err == nil {
		t.Fatal("stale token")
	}
	if s, err := d.DemoSync(ctx, true); err != nil || s.Drives[2].ActiveOp == nil || len(s.Drives[2].Actions) != 0 {
		t.Fatal(s, err)
	}
	if _, err := d.SetupHelper(ctx); err != nil {
		t.Fatal(err)
	}
	if result, err := d.InstallCLIShim(ctx, false); err != nil || result.Code != "ERR_SHIM_CONFLICT" {
		t.Fatal(result, err)
	}
	if result, err := d.InstallCLIShim(ctx, true); err != nil || result.Code != "OK" {
		t.Fatal(result, err)
	}
	if _, err := d.UninstallCLIShim(ctx, true); err != nil || d.Refresh(ctx).ShimStatus.State != "conflict" {
		t.Fatal(err)
	}
	p, err := d.PreflightPickDir(ctx)
	if err != nil || !p.Example || p.Summary.SamePrefix == 0 {
		t.Fatal(err)
	}
	prefix := strings.Repeat("中", 85)
	input := prefix + "甲.png\n" + prefix + "乙.png\nCON.txt"
	if a := d.PreflightLines(ctx, input); a.NFSPrefixRows != 2 || a.Changed != preflight.AnalyzeLines(input).Changed {
		t.Fatal(a)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() { d.DemoSync(ctx, i%2 == 0); d.Refresh(ctx) })
	}
	wg.Wait()
}

func TestPreflightPickDirCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	d := &Desktop{pickDir: func(req context.Context) ([]string, error) {
		calls++
		if req != ctx {
			t.Fatal("picker lost request context")
		}
		cancel()
		return nil, os.ErrPermission
	}}
	for range 2 {
		if _, err := d.PreflightPickDir(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation lost: %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("canceled request reached picker, calls=%d", calls)
	}
}

func TestPreflightPickedInventory(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Geteuid() == 0 {
		t.Skip("directory scans require a non-root macOS user")
	}
	// Resolve the fixture's /var alias only. The directory walker must still
	// reject symlink components supplied by a caller.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notes.txt", "what?.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	d := &Desktop{pickDir: func(context.Context) ([]string, error) { return []string{dir}, nil }}
	r, err := d.PreflightPickDir(ctx)
	if err != nil || r.Example || r.Summary.Scanned != 2 || len(r.Rows) != 2 || r.Summary.Regular != 1 {
		t.Fatalf("picked inventory %+v %v", r.Summary, err)
	}
	d.pickDir = func(context.Context) ([]string, error) { return nil, nil }
	if cancelled, err := d.PreflightPickDir(ctx); err != nil || cancelled.Format != "" {
		t.Fatal("picker cancellation replaced report")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.PreflightDir(cancelled, dir); err != context.Canceled {
		t.Fatal("cancelled scan started", err)
	}
}

func TestDemoUsesPublishedMountPhases(t *testing.T) {
	sample := examples()
	sample.syncing = true
	for _, tc := range []struct {
		elapsed time.Duration
		phase   string
	}{{0, "probing"}, {4 * time.Second, "booting_vm"}, {7 * time.Second, "booting_vm"}, {10 * time.Second, "booting_vm"}} {
		sample.started = time.Now().Add(-tc.elapsed)
		if got := sample.operations()[0].Phase; got != tc.phase {
			t.Errorf("after %v, got %q, want %q", tc.elapsed, got, tc.phase)
		}
	}
}

func TestOpenMainWindowTarget(t *testing.T) {
	d := newDesktop(true)
	var got [][2]string
	d.showMain = func(tab, id string) { got = append(got, [2]string{tab, id}) }
	want := [][2]string{{"drives", device}, {"drives", "disk81"}, {"drives", ""}, {"settings", ""}}
	for _, target := range want {
		if err := d.OpenMainWindow(t.Context(), target[0], target[1]); err != nil {
			t.Fatal(target, err)
		}
	}
	for _, target := range [][2]string{{"drives", "/dev/" + device}, {"drives", device + "\n"}, {"drives", "disk1;id"}, {"settings", device}, {"invalid", ""}} {
		if err := d.OpenMainWindow(t.Context(), target[0], target[1]); err == nil {
			t.Fatal("accepted invalid target", target)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatal("unexpected window commands", got)
	}
}

func TestSnapshotOmitsRawMediaIdentities(t *testing.T) {
	for _, kind := range []string{"VolumeUUID", "DiskUUID", "MediaSession"} {
		t.Run(kind, func(t *testing.T) {
			d, r := fixture(t, "native")
			if kind != "VolumeUUID" {
				r.uuid = ""
			}
			if kind == "DiskUUID" {
				r.diskUUID = uuid
			}
			listing, err := volume.Scan(t.Context(), r)
			if err != nil || len(listing.Drives) != 1 || listing.Drives[0].SessionToken != connection || listing.Drives[0].IdentityKind != kind {
				t.Fatal("fixture did not supply both identity and attachment", err)
			}
			payload, err := json.Marshal(d.Refresh(t.Context()))
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{uuid, connection, `"uuid"`, `"sessionToken"`, `"session_token"`} {
				if strings.Contains(string(payload), secret) {
					t.Fatal("raw identity escaped into the desktop snapshot")
				}
			}
			var snapshot struct{ Drives []map[string]any }
			if err := json.Unmarshal(payload, &snapshot); err != nil || len(snapshot.Drives) != 1 {
				t.Fatal("invalid snapshot", err)
			}
			v := snapshot.Drives[0]
			if v["has_identity"] != true || v["identity_kind"] != kind || v["session"] != true || v["parent_only"] != false {
				t.Fatal("missing identity metadata")
			}
			token, _ := v["token"].(string)
			if _, err := listing.Resolve(device, token); err != nil {
				t.Fatal("snapshot fingerprint is unusable", err)
			}
		})
	}
}

// Hold only the first scan (Act's revalidation). A concurrent Refresh must be
// able to scan and observe an operation published after that action began.
type blockedReader struct {
	*reader
	entered, release chan struct{}
}

func (r *blockedReader) List(ctx context.Context) ([]byte, error) {
	select {
	case <-r.entered:
	default:
		close(r.entered)
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return r.reader.List(ctx)
}

func TestRefreshDuringAct(t *testing.T) {
	d, r := fixture(t, "off")
	v := first(t, d)
	gate := &blockedReader{r, make(chan struct{}), make(chan struct{})}
	d.reader = gate
	ctx := t.Context()
	done := make(chan error, 1)
	go func() {
		_, err := d.Act(ctx, device, v.Fingerprint, "mount", "")
		done <- err
	}()
	defer func() {
		close(gate.release)
		if err := <-done; !errors.Is(err, busy) {
			t.Errorf("action missed concurrent operation: %v", err)
		}
	}()
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("action did not start")
	}
	if err := os.Mkdir(d.opsDir, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	record := ops.Record{Schema: 1, Device: device, Source: "gui", Action: "mount", Mode: "read-write", OpID: "in-progress", Phase: "booting_vm", StartedAt: now, UpdatedAt: now}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.opsDir, device+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan Snapshot, 1)
	start := time.Now()
	go func() { result <- d.Refresh(ctx) }()
	select {
	case s := <-result:
		elapsed := time.Since(start)
		if elapsed >= 100*time.Millisecond || s.Fault != "" || len(s.Ops) != 1 || len(s.Drives) != 1 || s.Drives[0].ActiveOp == nil || *s.Drives[0].ActiveOp != record || len(s.Drives[0].Actions) != 0 {
			t.Fatalf("refresh in %s did not report the active mount: %+v", elapsed, s)
		}
		t.Logf("Refresh returned %s in %s while Act was blocked", s.Ops[0].Phase, elapsed)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Refresh waited for Act")
	}
}
