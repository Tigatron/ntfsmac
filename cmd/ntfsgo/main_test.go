package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/preflight"
)

func runJSON(t *testing.T, in io.Reader, code string, args ...string) json.RawMessage {
	t.Helper()
	var out, stderr bytes.Buffer
	status := run(append(args, "--json"), in, &out, &stderr)
	if stderr.Len() != 0 || (status == 0) != (code == "") {
		t.Fatalf("%q status %d, out %s, stderr %s", args, status, out.String(), stderr.String())
	}
	var result struct {
		Schema  int             `json:"schema"`
		OK      bool            `json:"ok"`
		Command string          `json:"command"`
		Data    json.RawMessage `json:"data"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err, out.String())
	}
	var obj map[string]any
	if err := json.Unmarshal(out.Bytes(), &obj); err != nil || len(obj) != 5 || result.Schema != 1 || result.Command != args[0] || result.OK != (code == "") || len(result.Data) == 0 || len(result.Error) == 0 {
		t.Fatalf("malformed envelope: %s", out.String())
	}
	if code == "" {
		if string(result.Error) != "null" || string(result.Data) == "null" {
			t.Fatal(out.String())
		}
	} else {
		var failure commandError
		if err := json.Unmarshal(result.Error, &failure); err != nil || string(result.Data) != "null" || failure.Code != code || failure.Message == "" {
			t.Fatalf("want %s: %s", code, out.String())
		}
	}
	return result.Data
}

func TestVersionJSON(t *testing.T) {
	data := runJSON(t, nil, "", "version")
	if string(data) != `{"product":"ntfsgo","version":"`+identity.Version+`"}` {
		t.Fatal(string(data))
	}
}

func TestSampleJSON(t *testing.T) {
	for _, all := range []bool{false, true} {
		args := []string{"preflight", "--sample"}
		want := 12
		if all {
			args = append(args, "--include-safe")
			want = 20
		}
		raw := runJSON(t, nil, "", args...)
		var report preflight.DirReport
		if err := json.Unmarshal(raw, &report); err != nil || !report.Example || report.Summary.Scanned != 20 || report.Summary.SamePrefix != 3 || len(report.Rows) != want {
			t.Fatalf("sample: %s", raw)
		}
		if other := runJSON(t, nil, "", args...); !bytes.Equal(raw, other) {
			t.Fatal("unstable sample report")
		}
	}
}

func TestStdinJSON(t *testing.T) {
	s := strings.Repeat("中", 85)
	input := "safe.txt\nPRN\n" + s + "\n" + s + "甲"
	for _, all := range []bool{false, true} {
		args := []string{"preflight", "--stdin"}
		want := 3
		if all {
			args = append(args, "--include-safe")
			want = 4
		}
		raw := runJSON(t, strings.NewReader(input), "", args...)
		var a struct {
			Scanned int `json:"scanned"`
			preflight.Analysis
		}
		if err := json.Unmarshal(raw, &a); err != nil || a.Scanned != 4 || len(a.Rows) != want || a.Preview == nil || *a.Preview != strings.Replace(input, "PRN", "_PRN", 1) || a.NFSPrefixRows != 2 || a.Errors != 1 || a.Rows[0].Line != 3 {
			t.Fatalf("stdin: %s", raw)
		}
	}
	data := runJSON(t, strings.NewReader("\n../file\n"), "", "preflight", "--stdin")
	if !bytes.Contains(data, []byte(`"preview":null`)) || !bytes.Contains(data, []byte(`"rule":"input"`)) {
		t.Fatalf("invalid relative path: %s", data)
	}
	data = runJSON(t, strings.NewReader("clean\n"), "", "preflight", "--stdin")
	if !bytes.Contains(data, []byte(`"rows":[]`)) {
		t.Fatalf("empty findings must be []: %s", data)
	}
}

func TestDirectoryJSON(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		runJSON(t, nil, "ERR_UNSAFE_ROOT", "preflight", "--dir", root)
		return
	}
	if runtime.GOOS != "darwin" {
		runJSON(t, nil, "ERR_UNSUPPORTED", "preflight", "--dir", root)
		return
	}
	for _, name := range []string{"normal", "con.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("private-contents"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data := runJSON(t, nil, "", "preflight", "--dir", root)
	var report preflight.DirReport
	if err := json.Unmarshal(data, &report); err != nil || len(report.Rows) != 1 || report.Example || report.Summary.Scanned != 2 || report.Rows[0].Component != "con.txt" || bytes.Contains(data, []byte(root)) || bytes.Contains(data, []byte("private-contents")) {
		t.Fatalf("directory: %s", data)
	}
	runJSON(t, nil, "ERR_INVALID_ARGS", "preflight", "--dir", "/")
	runJSON(t, nil, "ERR_UNREADABLE", "preflight", "--dir", root+"/missing")
}

func TestInvalidArgumentsJSON(t *testing.T) {
	for _, args := range [][]string{
		{"other"}, {"version", "--sample"}, {"version", "--json"}, {"preflight"}, {"preflight", "--dir"},
		{"preflight", "--dir", ""}, {"preflight", "--dir", "../local"}, {"preflight", "--dir", "--sample"},
		{"preflight", "--stdin", "--sample"}, {"preflight", "--dir", "/a", "--stdin"}, {"preflight", "--sample", "--sample"},
		{"preflight", "--include-safe"}, {"preflight", "--sample", "--write"}, {"preflight", "--stdin", "extra"},
	} {
		runJSON(t, nil, "ERR_INVALID_ARGS", args...)
	}
}

func TestBoundedStdinAndReadErrors(t *testing.T) {
	for _, input := range []string{strings.Repeat("x\n", 501), strings.Repeat("a", 65537), strings.Repeat("中", 65537), strings.Repeat("📷", 32769)} {
		runJSON(t, strings.NewReader(input), "ERR_LIMIT_EXCEEDED", "preflight", "--stdin")
	}
	for _, input := range []string{"\xff", "\xed\xa0\x80", "\xed\xb0\x80"} {
		runJSON(t, strings.NewReader(input), "ERR_INVALID_ARGS", "preflight", "--stdin")
	}
	runJSON(t, iotest.ErrReader(io.ErrUnexpectedEOF), "ERR_UNREADABLE", "preflight", "--stdin")
}

func TestStableErrorCodes(t *testing.T) {
	for err, code := range map[error]string{
		errArgs: "ERR_INVALID_ARGS", preflight.ErrInvalidRoot: "ERR_INVALID_ARGS", preflight.ErrUnsafeRoot: "ERR_UNSAFE_ROOT",
		preflight.ErrExternalVolume: "ERR_EXTERNAL_VOLUME", preflight.ErrChanged: "ERR_DIR_CHANGED",
		preflight.ErrLimitExceeded: "ERR_LIMIT_EXCEEDED", preflight.ErrUnreadable: "ERR_UNREADABLE", preflight.ErrUnsupported: "ERR_UNSUPPORTED",
	} {
		if got := errorCode(fmt.Errorf("scan: %w", err)); got != code {
			t.Errorf("%v: got %s, want %s", err, got, code)
		}
	}
}

func TestHumanOutput(t *testing.T) {
	for _, tc := range []struct {
		args []string
		text string
	}{
		{[]string{"version"}, identity.Version}, {[]string{"preflight", "--help"}, "--include-safe"},
		{[]string{"preflight", "--sample"}, "同前缀高风险"}, {[]string{"preflight", "--stdin"}, "检查 1 条路径"},
	} {
		var out, stderr bytes.Buffer
		if status := run(tc.args, strings.NewReader("\x1b[31m"), &out, &stderr); status != 0 || stderr.Len() != 0 || !strings.Contains(out.String(), tc.text) || strings.Contains(out.String(), "\x1b") {
			t.Errorf("%v: status %d, %s %s", tc.args, status, out.String(), stderr.String())
		}
	}
	var out, stderr bytes.Buffer
	if run(nil, nil, &out, &stderr) != 2 || stderr.Len() == 0 || out.Len() != 0 {
		t.Fatal("expected usage on stderr")
	}
}
