package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestDefaultsAndPrivateAtomicSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir, err := DefaultDir()
	if err != nil || dir != filepath.Join(home, "Library/Application Support/ntfsgo") {
		t.Fatal(dir, err)
	}
	c, err := Load(dir)
	if err != nil || c != (Config{true, true, true, "ntfs-3g", false, false}) {
		t.Fatal(c, err)
	}
	c.DefaultFSDriver, c.PreservePrivateRelay = "ntfs3", true
	if err := Save(dir, c); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(dir); err != nil || got != c {
		t.Fatal(got, err)
	}
	path := filepath.Join(dir, "config.json")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	c.DefaultFSDriver = "other"
	if Save(dir, c) == nil {
		t.Fatal("accepted unknown driver")
	}
	for _, input := range []string{`{"default_fs_driver":"foo"}`, "null", "{}{}"} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil {
			t.Fatal("accepted", input)
		}
	}
	if err := os.WriteFile(path, []byte(`{"confirm_cli_mutations":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(dir); err != nil || got != (Config{true, false, true, "ntfs-3g", false, false}) {
		t.Fatal(got, err)
	}
}

func TestBoundedRedactedAudit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	e := AuditEntry{Source: "cli", Action: "mount", Device: "disk19s2", Mode: "read-only", OpID: "op1", ResultCode: "OK"}
	for _, field := range []*string{&e.OpID, &e.ResultCode, &e.Action, &e.Source, &e.Device, &e.Mode} {
		original := *field
		*field = "/Volumes/private-key"
		if AppendAudit(dir, e) == nil {
			t.Fatal("accepted a private value")
		}
		*field = original
	}
	for i := range 205 {
		e.OpID = fmt.Sprint(i)
		if err := AppendAudit(dir, e); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("private-key")) {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) != 200 {
		t.Fatal(len(lines))
	}
	for i, line := range lines {
		var fields map[string]any
		if err := json.Unmarshal(line, &fields); err != nil || len(fields) != 8 || fields["op_id"] != fmt.Sprint(i+5) {
			t.Fatal(i, fields, err)
		}
		for _, field := range []string{"timestamp", "source", "action", "device", "mode", "op_id", "result_code", "duration_ms"} {
			if _, ok := fields[field]; !ok {
				t.Fatal(field)
			}
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}

func TestConcurrentAudit(t *testing.T) {
	dir := t.TempDir()
	var group sync.WaitGroup
	for i := range 12 {
		group.Go(func() {
			entry := AuditEntry{Source: "gui", Action: "unmount-all", OpID: fmt.Sprint(i), ResultCode: "ERR_TIMEOUT"}
			if err := AppendAudit(dir, entry); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	data, err := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	if err != nil || bytes.Count(data, []byte("\n")) != 12 {
		t.Fatal(err, string(data))
	}
}
