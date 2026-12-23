package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixture = `{"schema":1,"op_id":"Ab-_19","device":"disk99s2","source":"cli","action":"mount","mode":"read-only","phase":"probing","pid":123,"error_code":"","started_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`

func TestReadSwiftRecord(t *testing.T) {
	dir := t.TempDir()
	if got, err := ReadDir(filepath.Join(dir, "missing")); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for name, text := range map[string]string{".tmp.json": "private", "a.tmp": "partial", "disk99s2.json": fixture} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadDir(dir)
	if err != nil || len(got) != 1 || got[0].PID == nil || *got[0].PID != 123 || got[0].OpID != "Ab-_19" {
		t.Fatalf("ReadDir = %+v, %v", got, err)
	}
	one, err := ReadDevice(dir, "disk99s2")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := json.Marshal(one); err != nil || string(data) != fixture {
		t.Fatalf("round trip %q, %v", data, err)
	}
	for _, bad := range []string{"disk99s2\n", "../disk99s2", "/dev/disk99s2", "disk1s", ""} {
		if _, err := ReadDevice(dir, bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestRejectMalformedOrUntrustedState(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "disk99s2.json")
	bad := []string{
		fixture + "{}", fixture + strings.Repeat(" ", 65537-len(fixture)), "null",
		strings.Replace(fixture, `"mode":"read-only",`, "", 1),
		strings.Replace(fixture, `"error_code":""`, `"error_code":null`, 1),
	}
	for key, value := range map[string]string{"disk99s2": "disk1", "Ab-_19": "credentials/", "cli": "shell", "probing": "starting", "read-only": "secret", `"pid":123`: `"pid":-1`, `"error_code":""`: `"error_code":"ERR_PRIVATE"`, `"schema":1`: `"schema":2`, "2026-01-01": "secret"} {
		bad = append(bad, strings.Replace(fixture, key, value, 1))
	}
	for i, text := range bad {
		if err := os.WriteFile(file, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadDevice(dir, "disk99s2"); err == nil {
			t.Errorf("accepted invalid input %d", i)
		}
	}
	if err := os.WriteFile(file, []byte(fixture+strings.Repeat(" ", 65536-len(fixture))), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDevice(dir, "disk99s2"); err != nil {
		t.Fatalf("64 KiB should be accepted: %v", err)
	}
	if err := os.Symlink(file, filepath.Join(dir, "disk42.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDir(dir); err == nil {
		t.Fatal("accepted symlink")
	}
}
