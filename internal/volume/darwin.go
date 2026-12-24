//go:build darwin && arm64

package volume

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	"golang.org/x/sys/unix"
	"howett.net/plist"
)

type Darwin struct {
	XPC *xpc.Client
}

func diskutil(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/diskutil", args...)
	cmd.WaitDelay = 500 * time.Millisecond
	return cmd.Output()
}

func (Darwin) List(ctx context.Context) ([]byte, error) {
	return diskutil(ctx, "list", "-plist", "external", "physical")
}
func (Darwin) Info(ctx context.Context, id string) ([]byte, error) {
	if !ValidDevice(id) {
		return nil, ErrChanged
	}
	return diskutil(ctx, "info", "-plist", id)
}

// Query cached kernel counters, never stat a volume through the network.
// A removed USB drive can otherwise keep an NFS client waiting indefinitely.
func (Darwin) Mounts() ([]Mount, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || n < 1 || n > 65535 {
		return nil, errors.New("mount count unavailable")
	}
	for tries := 0; tries < 3; tries++ {
		rows := make([]unix.Statfs_t, n+8)
		n, err = unix.Getfsstat(rows, unix.MNT_NOWAIT)
		if err != nil || n < 1 {
			return nil, errors.New("mount table unavailable")
		}
		if n >= len(rows) {
			continue
		}
		var out []Mount
		for _, m := range rows[:n] {
			out = append(out, mountFromStatfs(m))
		}
		confirmFallbacks(out, runtimeStatus)
		return out, nil
	}
	return nil, errors.New("mount table changed")
}

func mountFromStatfs(m unix.Statfs_t) Mount {
	row := Mount{Source: unix.ByteSliceToString(m.Mntfromname[:]),
		Path: unix.ByteSliceToString(m.Mntonname[:]), Format: unix.ByteSliceToString(m.Fstypename[:]),
		ReadOnly: m.Flags&unix.MNT_RDONLY != 0, NoBrowse: m.Flags&unix.MNT_DONTBROWSE != 0}
	if bs := uint64(m.Bsize); bs > 0 && m.Blocks > 0 && m.Blocks <= math.MaxUint64/bs && m.Bavail <= m.Blocks {
		row.Bytes, row.Free, row.HasFree = m.Blocks*bs, m.Bavail*bs, true
	}
	return row
}

// Only query the installed, root-owned runtime. No PATH search or user override
// can provide the independent evidence needed for a raw-IP NFS mount.
func runtimeStatus() ([]byte, error) {
	const binary = identity.RuntimePrefix + "/bin/anylinuxfs"
	for path := binary; path != "/"; path = filepath.Dir(path) {
		var st unix.Stat_t
		if unix.Lstat(path, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 ||
			path == binary && st.Mode&unix.S_IFMT != unix.S_IFREG || path != binary && st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return nil, ErrUnavailable
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "status")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	cmd.WaitDelay = 500 * time.Millisecond
	return cmd.Output()
}

func (d Darwin) Connection(ctx context.Context, id string) string {
	if d.XPC == nil || !ValidDevice(id) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	token, err := d.XPC.MediaToken(ctx, id)
	if errors.Is(err, xpc.ErrOutsideBundle) {
		// Standalone planning has no bundled bridge. Read the same connection IDs
		// as MediaSession.token, without changing how privileged calls are resolved.
		cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-a", "-r", "-c", "IOMedia", "-w", "0", "-d", "3")
		cmd.WaitDelay = 500 * time.Millisecond
		if raw, err := cmd.Output(); err == nil {
			return registryToken(raw, id)
		}
	}
	if err != nil || !ValidUUID(token) {
		return ""
	}
	return token
}

// The MBR subtree must link the whole IOMedia to the exact Windows_NTFS slice
// through IOFDiskPartitionScheme. A name alone cannot attest an attachment.
func registryToken(raw []byte, id string) string {
	type entry struct {
		Name     string `plist:"BSD Name"`
		Class    string `plist:"IOObjectClass"`
		ID       uint64 `plist:"IORegistryEntryID"`
		Content  string
		Whole    *bool
		Children []entry `plist:"IORegistryEntryChildren"`
	}
	var roots []entry
	split := strings.LastIndexByte(id, 's')
	if !ValidDevice(id) || split < len("disk") {
		return ""
	}
	if _, err := plist.Unmarshal(raw, &roots); err != nil {
		return ""
	}
	var token string
	for _, whole := range roots {
		if whole.Name != id[:split] || whole.Class != "IOMedia" || whole.Whole == nil || !*whole.Whole ||
			whole.Content != "FDisk_partition_scheme" || whole.ID == 0 {
			continue
		}
		for _, scheme := range whole.Children {
			if scheme.Class != "IOFDiskPartitionScheme" {
				continue
			}
			for _, slice := range scheme.Children {
				if slice.Name != id {
					continue
				}
				a, b := whole.ID, slice.ID
				if token != "" || slice.Class != "IOMedia" || slice.Whole == nil || *slice.Whole ||
					slice.Content != "Windows_NTFS" || b == 0 || a == b {
					return ""
				}
				token = fmt.Sprintf("%08X-%04X-%04X-%04X-%012X", a>>32, uint16(a>>16), uint16(a), b>>48, b&0xffffffffffff)
			}
		}
	}
	return token
}
