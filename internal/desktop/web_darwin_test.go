package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Tigatron/ntfsgo/internal/preflight"
)

// Run the actual offline modules in WebKit. Only the native capabilities are
// replaced, and the reports go through the same Go Core entry as the app.
func TestDesktopWebView(t *testing.T) {
	h := strings.Repeat("中", 85)
	x := strings.Repeat("x", 255)
	d := newDesktop(true)
	reports := make(map[string]preflight.Analysis)
	for _, tc := range []struct {
		name, input  string
		raw, preview int
	}{
		{"preview", "?" + h + "甲\n_" + h + "乙", 0, 2},
		{"original", x + "\n" + x + "甲", 2, 0},
		{"both", h + "甲\n" + h + "乙", 2, 2},
		{"safe", "notes.txt", 0, 0},
	} {
		report := d.PreflightLines(t.Context(), tc.input)
		if report.NFSPrefixRows != tc.raw || report.NFSPreviewPrefixRows != tc.preview {
			t.Fatalf("%s: prefix rows %d/%d, want %d/%d", tc.name, report.NFSPrefixRows, report.NFSPreviewPrefixRows, tc.raw, tc.preview)
		}
		reports[tc.name] = report
	}
	data, err := json.Marshal(reports)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/swift", "testdata/webview.swift")
	cmd.Stdin = bytes.NewReader(data)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("WebKit regression: %v\n%s", err, output)
	} else {
		t.Log(string(output))
	}
}
