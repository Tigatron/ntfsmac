package shim

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspect(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	other := filepath.Join(dir, "other")
	app := filepath.Join(dir, "Terry's 备用.app/Contents/MacOS/NTFSGo")
	for _, d := range []string{bin, other, filepath.Dir(app)} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	opts := InspectOptions{PathEnv: other + ":" + bin, ShimPath: filepath.Join(bin, "ntfsgo"), AppExecutable: app}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0755); err != nil {
			t.Fatal(err)
		}
	}
	check := func(state, shadow string) {
		t.Helper()
		got := Inspect(opts)
		if got.State != state || got.ShadowedBy != shadow {
			t.Fatalf("got %+v, want %s %q", got, state, shadow)
		}
	}
	check("missing", "")
	write(app, "app")
	write(opts.ShimPath, "foreign binary")
	check("conflict", "")
	const header = "#!/bin/sh\n# NTFSGO_MANAGED_SHIM\n# Managed by NTFSGo (io.github.tigatron.ntfsgo). Do not edit manually.\n"
	script := header + "exec '" + strings.ReplaceAll(app, "'", `'\''`) + `' --cli "$@"` + "\n"
	write(opts.ShimPath, script)
	check("managed", "")
	if got := Inspect(opts); got.Target != app {
		t.Fatal(got)
	}
	shadow := filepath.Join(other, "ntfsgo")
	write(shadow, "other")
	check("managed", shadow)
	opts.PathEnv = bin + ":" + other
	check("managed", "")
	write(opts.ShimPath, strings.Replace(script, "备用", "old", 1))
	check("stale", "")
	write(opts.ShimPath, strings.TrimSuffix(script, "\n"))
	check("managed", "")
	for _, modified := range []string{
		"# NTFSGO_MANAGED_SHIM\n", "echo foreign\n# NTFSGO_MANAGED_SHIM\n",
		script + "echo extra\n", script + "\n", strings.Replace(script, "Managed by", "Modified by", 1),
		strings.Replace(script, "exec '", "# extra\nexec '", 1), header + `exec '/path' && echo 'foreign' --cli "$@"`,
		strings.Replace(script, "备用", "\xff", 1), strings.Replace(script, "备用", "\u2028", 1),
		strings.Replace(script, "备用", strings.Repeat("x", 4096), 1),
		strings.Replace(script, "备用", strings.Repeat(`'\''`, 1000), 1),
		strings.Replace(script, ".app/", ".other/", 1), strings.Replace(script, "MacOS/", "MacOS/../", 1),
		strings.Replace(script, "MacOS/", "MacOS//", 1), strings.Replace(script, "备用", "'", 1),
	} {
		write(opts.ShimPath, modified)
		check("conflict", "")
		if got := Inspect(opts); got.Target != "" {
			t.Fatalf("foreign script supplied a target: %+v", got)
		}
	}
	// Match the Swift renderer at 4096 bytes with and without the optional final LF.
	prefix := "/" + strings.Repeat(strings.Repeat("'", 248)+"/", 3) + "a.app/Contents/MacOS/x"
	template := func(path string) string {
		return header + "exec '" + strings.ReplaceAll(path, "'", `'\''`) + `' --cli "$@"`
	}
	extra := 4096 - len(template(prefix))
	target := prefix + strings.Repeat("'", extra/4) + strings.Repeat("x", extra%4)
	if len(template(target)) != 4096 {
		t.Fatal("invalid size fixture")
	}
	write(opts.ShimPath, template(target))
	check("stale", "")
	write(opts.ShimPath, template(target)+"\n")
	check("conflict", "")
	if err := os.Remove(opts.ShimPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(app, opts.ShimPath); err != nil {
		t.Fatal(err)
	}
	check("conflict", "")
}
