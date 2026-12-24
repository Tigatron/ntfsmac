// Package config owns the per-user NTFSGo preferences and redacted audit log.
package config

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"golang.org/x/sys/unix"
)

type Config struct {
	AllowCLIMutations    bool   `json:"allow_cli_mutations"`
	ConfirmCLIMutations  bool   `json:"confirm_cli_mutations"`
	CLIDefaultReadOnly   bool   `json:"cli_default_read_only"`
	DefaultFSDriver      string `json:"default_fs_driver"`
	PreservePrivateRelay bool   `json:"preserve_private_relay"`
	AutoOpenFinder       bool   `json:"auto_open_finder"`
}

func Default() Config {
	return Config{AllowCLIMutations: true, ConfirmCLIMutations: true, CLIDefaultReadOnly: true, DefaultFSDriver: "ntfs-3g"}
}

func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, identity.UserProfileRelPath), nil
}

// Setting looks up a supported key and optionally applies an exact CLI or desktop value.
func (c *Config) Setting(key string, value *string) (any, error) {
	if key == "default_fs_driver" {
		if value != nil {
			next := *c
			next.DefaultFSDriver = *value
			if err := next.validate(); err != nil {
				return nil, err
			}
			*c = next
		}
		return c.DefaultFSDriver, nil
	}
	flag := map[string]*bool{
		"allow_cli_mutations": &c.AllowCLIMutations, "confirm_cli_mutations": &c.ConfirmCLIMutations,
		"cli_default_read_only": &c.CLIDefaultReadOnly, "preserve_private_relay": &c.PreservePrivateRelay,
		"auto_open_finder": &c.AutoOpenFinder,
	}[key]
	if flag == nil || value != nil && *value != "true" && *value != "false" {
		return nil, os.ErrInvalid
	}
	if value != nil {
		*flag = *value == "true"
	}
	return *flag, nil
}

func (c Config) validate() error {
	if c.DefaultFSDriver != "ntfs-3g" && c.DefaultFSDriver != "ntfs3" {
		return errors.New("invalid default filesystem driver")
	}
	return nil
}

func Load(dir string) (Config, error) {
	c := Default()
	data, err := readFile(filepath.Join(dir, "config.json"), 65536)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return Config{}, err
	}
	if json.Unmarshal(data, &c) != nil || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return Config{}, errors.New("invalid NTFSGo configuration")
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func Save(dir string, c Config) error {
	if err := c.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(dir, "config.json", append(data, '\n'))
}

func readFile(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, os.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, os.ErrInvalid
	}
	return data, err
}

func writeFile(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

const auditLimit = 200

type AuditEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	Source     string    `json:"source"`
	Action     string    `json:"action"`
	Device     string    `json:"device"`
	Mode       string    `json:"mode"`
	OpID       string    `json:"op_id"`
	ResultCode string    `json:"result_code"`
	DurationMS int64     `json:"duration_ms"`
}

func (e AuditEntry) valid() bool {
	if (e.Source != "gui" && e.Source != "cli") || e.DurationMS < 0 || !ops.ValidID(e.OpID) ||
		(e.Device != "" && !identity.ValidateDevice(e.Device)) || len(e.Device) > 64 ||
		(e.Mode != "" && e.Mode != "read-only" && e.Mode != "read-write") {
		return false
	}
	switch e.Action {
	case "mount", "unmount", "unmount-all", "teardown", "install-cli-shim", "uninstall-cli-shim",
		"stage-runtime", "remove-dependencies", "uninstall-helper", "bless-helper", "exit-helper", "set-ds-store-policy":
	default:
		return false
	}
	return ValidResultCode(e.ResultCode)
}

// ValidResultCode is the closed vocabulary for user-visible operation outcomes.
func ValidResultCode(code string) bool {
	switch code {
	case "OK", "ERR_CLI_MUTATION_DISABLED", "ERR_INVALID_REQUEST", "ERR_TARGET_REQUIRED", "ERR_MEDIA_CHANGED", "ERR_ALREADY_MOUNTED",
		"ERR_INVALID_ARGS", "ERR_TARGET_NOT_FOUND", "ERR_NOT_MANAGED", "ERR_MEDIA_READ_ONLY", "ERR_BRIDGE_UNAVAILABLE", "ERR_UNREADABLE", "ERR_CONFIG_INVALID",
		"ERR_MEDIA_UNAVAILABLE", "ERR_AUTH_REQUIRED", "ERR_AUTH_DENIED", "ERR_AUTH_CANCELLED", "ERR_TIMEOUT",
		"ERR_MOUNT_FAILED", "ERR_UNMOUNT_FAILED", "ERR_INTERRUPTED", "ERR_SHIM_CONFLICT", "ERR_SHIM_FOREIGN",
		"ERR_SHIM_TARGET", "ERR_SHIM_IO", "ERR_HELPER_UNAVAILABLE", "ERR_HELPER_REJECTED", "ERR_BLESS_FAILED", "ERR_OPERATION_FAILED":
		return true
	}
	return false
}

// RecentAudit returns only validated fields, in log order. Atomic replacement
// lets readers see a complete generation without creating the profile.
func RecentAudit(dir string, limit int) ([]AuditEntry, error) {
	data, err := readFile(filepath.Join(dir, "audit.jsonl"), auditLimit*1024)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	entries := make([]AuditEntry, 0, auditLimit+1)
	lines := bufio.NewScanner(bytes.NewReader(data))
	for lines.Scan() {
		var old AuditEntry
		if json.Unmarshal(lines.Bytes(), &old) == nil && old.valid() {
			entries = append(entries, old)
		}
	}
	return entries[max(0, len(entries)-max(0, limit)):], lines.Err()
}

// AppendAudit locks the shared directory across processes, since the log inode changes
// on every rename. Re-encode older entries to avoid retaining unrecognized fields.
func AppendAudit(dir string, entry AuditEntry) error {
	if !entry.valid() {
		return os.ErrInvalid
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now()
	}
	entry.Timestamp = entry.Timestamp.UTC()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	d, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := unix.Flock(int(d.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	entries, err := RecentAudit(dir, auditLimit)
	if err != nil {
		return err
	}
	entries = append(entries, entry)
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	for _, e := range entries[max(0, len(entries)-auditLimit):] {
		if err := encoder.Encode(e); err != nil {
			return err
		}
	}
	return writeFile(dir, "audit.jsonl", output.Bytes())
}
