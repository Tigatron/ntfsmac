//go:build !darwin || !arm64

package cli

import (
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
)

func systemReader(*xpc.Client) volume.Reader { return nil }
func macOSVersion() string                   { return "unavailable" }
