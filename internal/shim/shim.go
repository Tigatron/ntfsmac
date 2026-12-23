// Package shim inspects the command-line entry point without invoking a shell.
package shim

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"golang.org/x/sys/unix"
)

const (
	shimLimit = 4096
	// Match renderCLIShim, including Darwin's PATH_MAX, on every test host.
	pathLimit = 1024
	header    = "#!/bin/sh\n" + identity.CLIShimMarker + "\n# Managed by NTFSGo (io.github.tigatron.ntfsgo). Do not edit manually.\n"
)

type InspectOptions struct {
	PathEnv       string
	ShimPath      string
	AppExecutable string
}

type Status struct {
	State      string `json:"state"`
	Target     string `json:"target,omitempty"`
	ShadowedBy string `json:"shadowed_by,omitempty"`
}

func Inspect(opts InspectOptions) Status {
	if opts.ShimPath == "" {
		opts.ShimPath = identity.CLIShimPath
	}
	if opts.PathEnv == "" {
		opts.PathEnv = os.Getenv("PATH")
	}
	if opts.AppExecutable == "" {
		opts.AppExecutable, _ = os.Executable()
	}
	status := Status{State: "conflict", ShadowedBy: shadow(opts.PathEnv, opts.ShimPath)}
	info, err := os.Lstat(opts.ShimPath)
	if os.IsNotExist(err) {
		status.State = "missing"
		return status
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > shimLimit {
		return status
	}
	f, err := os.OpenFile(opts.ShimPath, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return status
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() > shimLimit {
		return status
	}
	data, err := io.ReadAll(io.LimitReader(f, shimLimit+1))
	if err != nil || int64(len(data)) != opened.Size() || !utf8.Valid(data) {
		return status
	}
	line, ok := strings.CutPrefix(strings.TrimSuffix(string(data), "\n"), header)
	if !ok {
		return status
	}
	status.Target = parseExec(line)
	if status.Target == "" {
		return status
	}
	// Only intact templates can be stale (e.g. after moving the app).
	status.State = "stale"
	if status.Target == opts.AppExecutable && executable(status.Target) && opened.Mode()&0111 != 0 {
		status.State = "managed"
	}
	return status
}

// Inverse of renderCLIShim's single-quote escape. Reject any unescaped quote or
// extra shell syntax instead of attempting to interpret an arbitrary command.
func parseExec(line string) string {
	quoted, ok := strings.CutPrefix(line, "exec '")
	if !ok {
		return ""
	}
	quoted, ok = strings.CutSuffix(quoted, `' --cli "$@"`)
	if !ok {
		return ""
	}
	path := strings.ReplaceAll(quoted, `'\''`, "'")
	if strings.ReplaceAll(path, "'", `'\''`) != quoted || len(path) >= pathLimit ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsFunc(path, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	}) {
		return ""
	}
	parts := strings.Split(path, "/")
	n := len(parts)
	if n < 5 || len(parts[n-4]) <= 4 || !strings.HasSuffix(parts[n-4], ".app") ||
		parts[n-3] != "Contents" || parts[n-2] != "MacOS" {
		return ""
	}
	return path
}

func executable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0
}

func shadow(path, shim string) string {
	shimDir, _ := os.Stat(filepath.Dir(shim))
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, identity.ProductName)
		if candidate == filepath.Clean(shim) {
			break
		}
		if info, err := os.Stat(dir); err == nil && shimDir != nil && os.SameFile(info, shimDir) {
			break
		}
		if executable(candidate) {
			return candidate
		}
	}
	return ""
}
