// Package ops reads the public, per-device progress records published by HelperShared.
package ops

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"golang.org/x/sys/unix"
)

const maxRecord = 64 << 10

type Record struct {
	Schema    int    `json:"schema"`
	OpID      string `json:"op_id"`
	Device    string `json:"device"`
	Source    string `json:"source"`
	Action    string `json:"action"`
	Mode      string `json:"mode"`
	Phase     string `json:"phase"`
	PID       *int32 `json:"pid,omitempty"`
	ErrorCode string `json:"error_code"`
	StartedAt string `json:"started_at"`
	UpdatedAt string `json:"updated_at"`
}

var opID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func ValidID(id string) bool { return opID.MatchString(id) }

func (r Record) Finished() bool { return r.Phase == "done" || r.Phase == "failed" }

// Recent bounds stale progress by the bridge's mutation timeout. Leave the
// terminal state visible for a short refresh window after a helper reply.
func (r Record) Recent(now time.Time) bool {
	_, ok := r.RecentUpdate(now)
	return ok
}

// RecentUpdate returns the parsed update time and whether the record is still visible.
func (r Record) RecentUpdate(now time.Time) (time.Time, bool) {
	updated, err := time.Parse(time.RFC3339Nano, r.UpdatedAt)
	if err != nil || updated.After(now) {
		return time.Time{}, false
	}
	limit := 6 * time.Minute
	if r.Finished() {
		limit = 30 * time.Second
	}
	return updated, now.Sub(updated) <= limit
}

func (r Record) valid(device string) bool {
	if r.Schema != 1 || !ValidID(r.OpID) || device != r.Device || r.PID != nil && *r.PID < 0 ||
		(r.Source != "gui" && r.Source != "cli") || (r.Action != "mount" && r.Action != "unmount") ||
		(r.Mode != "" && r.Mode != "read-only" && r.Mode != "read-write") {
		return false
	}
	switch r.Phase {
	case "probing", "booting_vm", "mounting_nfs", "securing", "unmounting", "done", "failed":
	default:
		return false
	}
	switch r.ErrorCode {
	case "", "ERR_MOUNT_FAILED", "ERR_UNMOUNT_FAILED", "ERR_TIMEOUT", "ERR_INTERRUPTED":
	default:
		return false
	}
	for _, value := range []string{r.StartedAt, r.UpdatedAt} {
		if _, err := time.Parse(time.RFC3339Nano, value); err != nil || !strings.HasSuffix(value, "Z") {
			return false
		}
	}
	return true
}

func openDir(dir string) (*os.File, error) {
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), dir), nil
}

// ReadDir returns records in filename order. The helper creates the directory lazily.
func ReadDir(dir string) ([]Record, error) {
	d, err := openDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	var records []Record
	for _, name := range names {
		if strings.HasPrefix(name, ".") || filepath.Ext(name) != ".json" {
			continue
		}
		r, err := readDevice(d, strings.TrimSuffix(name, ".json"))
		if errors.Is(err, os.ErrNotExist) { // removed since readdir
			continue
		}
		if err != nil {
			return nil, err
		}
		records = append(records, *r)
	}
	return records, nil
}

func ReadDevice(dir, device string) (*Record, error) {
	if !identity.ValidateDevice(device) {
		return nil, os.ErrInvalid
	}
	d, err := openDir(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return readDevice(d, device)
}

func readDevice(dir *os.File, device string) (*Record, error) {
	if !identity.ValidateDevice(device) {
		return nil, os.ErrInvalid
	}
	name := device + ".json"
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecord {
		return nil, os.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRecord+1))
	if err != nil || len(data) > maxRecord {
		return nil, os.ErrInvalid
	}
	// The two required strings may legitimately be empty. Distinguish that
	// from omitted or null fields, which Swift's Codable also rejects.
	var wire struct {
		Record
		Mode      *string `json:"mode"`
		ErrorCode *string `json:"error_code"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&wire) != nil || decoder.Decode(new(any)) != io.EOF || wire.Mode == nil || wire.ErrorCode == nil {
		return nil, os.ErrInvalid
	}
	r := wire.Record
	r.Mode, r.ErrorCode = *wire.Mode, *wire.ErrorCode
	if !r.valid(device) {
		return nil, os.ErrInvalid
	}
	return &r, nil
}
