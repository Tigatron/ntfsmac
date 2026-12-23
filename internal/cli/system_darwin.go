//go:build darwin && arm64

package cli

import (
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	"golang.org/x/sys/unix"
)

func systemReader(client *xpc.Client) volume.Reader { return volume.Darwin{XPC: client} }

func macOSVersion() string {
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return "unavailable"
	}
	return version
}
