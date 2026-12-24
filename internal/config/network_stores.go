package config

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	desktopServices = "com.apple.desktopservices"
	networkStores   = "DSDontWriteNetworkStores"
)

// DefaultsRunner substitutes for the current user's defaults command in tests.
type DefaultsRunner func(context.Context, ...string) ([]byte, error)

func (run DefaultsRunner) execute(ctx context.Context, args ...string) ([]byte, error) {
	if run != nil {
		return run(ctx, args...)
	}
	if runtime.GOOS != "darwin" {
		return nil, errors.ErrUnsupported
	}
	return exec.CommandContext(ctx, "/usr/bin/defaults", args...).Output()
}

// DSStoreNetworkDisabled is read-only. A missing or unreadable key is off.
func (run DefaultsRunner) DSStoreNetworkDisabled(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := run.execute(ctx, "read", desktopServices, networkStores)
	value := strings.TrimSpace(string(out))
	return err == nil && ctx.Err() == nil && (value == "1" || strings.EqualFold(value, "true"))
}

func (run DefaultsRunner) SetDSStoreNetworkDisabled(ctx context.Context, disabled bool) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := run.execute(ctx, "write", desktopServices, networkStores, "-bool", strconv.FormatBool(disabled))
	return err
}
