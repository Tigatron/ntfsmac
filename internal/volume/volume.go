// Package volume builds a read-only view of external physical disks. Volume
// labels and paths are never used as device identifiers or shell expressions.
package volume

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/ops"
	"golang.org/x/text/unicode/norm"
	"howett.net/plist"
)

var (
	uuidPattern    = regexp.MustCompile("^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$")
	nfsHost        = regexp.MustCompile(`^(disk[0-9]+(?:s[0-9]+)?)(?:-[0-9]+)?\.local$`)
	vmnet          = netip.MustParsePrefix("172.16.0.0/12")
	ErrChanged     = errors.New("设备或访问状态已经改变，请刷新后重新选择。")
	ErrUnavailable = errors.New("暂时无法读取外置磁盘列表。请稍后再试，或在磁盘工具中检查。")
)

func ValidDevice(id string) bool { return len(id) <= 30 && identity.ValidateDevice(id) }
func ValidUUID(u string) bool {
	return uuidPattern.MatchString(u) && u != "00000000-0000-0000-0000-000000000000"
}

// MediaSession identifies a connection. VolumeUUID and DiskUUID persist across reconnects.
type Identity struct{ Kind, Value string }

type Drive struct {
	ID            string      `json:"device"`
	Name          string      `json:"name"`
	Model         string      `json:"model"`
	Format        string      `json:"format"`
	Transport     string      `json:"transport"`
	Bytes         uint64      `json:"bytes"`
	Free          uint64      `json:"free"`
	HasFree       bool        `json:"has_free"`
	MountPoint    string      `json:"mount_point"`
	Access        string      `json:"access"` // off, ro, rw, locked, unknown
	Managed       bool        `json:"managed"`
	NoBrowse      bool        `json:"no_browse,omitempty"`
	Protected     bool        `json:"protected"`
	Verified      bool        `json:"verified"`
	HasIdentity   bool        `json:"-"`
	Session       bool        `json:"-"` // This scan verified the attachment, even if a persistent UUID exists.
	SessionToken  string      `json:"-"` // Also checked when a persistent UUID exists.
	ParentOnly    bool        `json:"-"` // Only the whole disk attested physical media.
	Token         string      `json:"-"` // Snapshot fingerprint for Resolve.
	Identity      Identity    `json:"-"`
	IdentityKind  string      `json:"identity_kind"`
	IdentityValue string      `json:"uuid"`
	ActiveOp      *ops.Record `json:"active_op,omitempty"`
}

type Listing struct {
	Drives          []Drive `json:"drives"`
	Physical        int     `json:"physical"`
	Incomplete      int     `json:"incomplete"`
	MountsAvailable bool    `json:"mounts_available"`
}

// AttachOps refreshes progress without changing the observed mount or identity.
func AttachOps(listing *Listing, records []ops.Record) {
	now := time.Now()
	type latest struct {
		updated time.Time
		record  *ops.Record
	}
	byDevice := make(map[string]latest, len(records))
	for _, r := range records {
		if updated, ok := r.RecentUpdate(now); ok && updated.After(byDevice[r.Device].updated) {
			byDevice[r.Device] = latest{updated, &r}
		}
	}
	for i := range listing.Drives {
		d := &listing.Drives[i]
		d.ActiveOp = byDevice[d.ID].record
	}
}

type Mount struct {
	Source, Path, Format string
	ReadOnly             bool
	NoBrowse             bool
	Bytes, Free          uint64
	HasFree              bool
	sessionDevice        string // Independently paired by anylinuxfs status for vmnet IP sources.
}

// Reader allows a corpus of real plist shapes to be exercised with zero I/O.
type Reader interface {
	List(context.Context) ([]byte, error)
	Info(context.Context, string) ([]byte, error)
	Mounts() ([]Mount, error)
}

type diskList struct{ AllDisksAndPartitions []diskNode }
type diskNode struct {
	DeviceIdentifier, Content, VolumeName, VolumeUUID, DiskUUID, MountPoint string
	Size                                                                    uint64
	Partitions                                                              []diskNode
}
type info struct {
	DeviceIdentifier, ParentWholeDisk, Content, FilesystemType, FileSystemPersonality         string
	VolumeName, VolumeUUID, DiskUUID, MountPoint, BusProtocol, MediaName, IORegistryEntryName string
	TotalSize, DiskSize, VolumeSize                                                           uint64
	Internal                                                                                  *bool `plist:"Internal,omitempty"`
	MediaReadOnly, ReadOnlyMedia                                                              bool
	WritableMedia                                                                             *bool `plist:"WritableMedia,omitempty"`
	VirtualOrPhysical                                                                         string
	WholeDisk                                                                                 *bool `plist:"WholeDisk,omitempty"`
	PartitionMapPartition                                                                     *bool `plist:"PartitionMapPartition,omitempty"`
	parentOnly                                                                                bool
	session                                                                                   string
}
type candidate struct {
	node   diskNode
	parent string
}

func first(text ...string) string {
	for _, s := range text {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func cleanLabel(s string) string {
	// Suppress controls and direction overrides in untrusted device labels.
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) {
			return ' '
		}
		return r
	}, s))
}

func identityFor(v info) Identity {
	if ValidUUID(v.VolumeUUID) {
		return Identity{"VolumeUUID", strings.ToUpper(v.VolumeUUID)}
	}
	if ValidUUID(v.DiskUUID) {
		return Identity{"DiskUUID", strings.ToUpper(v.DiskUUID)}
	}
	return Identity{}
}

// A GPT partition type is not proof of its filesystem: "Microsoft Basic Data"
// also covers exFAT. Keep unattributed rows visible but ineligible for handoff.
func classify(v info, fallback string) (string, bool) {
	for _, s := range []string{v.FilesystemType, v.FileSystemPersonality} {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "ntfs", "ntfs-3g", "windows nt file system (ntfs)", "windows_ntfs", "ntfs3", "windows ntfs":
			return "NTFS", true
		case "bitlocker", "bitlocker to go", "bitlocker encrypted":
			return "BitLocker", true
		case "ext", "ext2", "ext3", "ext4":
			return strings.ToLower(s), true
		case "exfat", "exfat (fat64)", "ms-dos fat32", "msdos", "fat", "fat32", "apfs", "hfs", "hfs+", "ms-dos (fat32)", "ms-dos (fat)":
			return "", false
		}
	}
	if s := strings.ToLower(v.FilesystemType); s != "" && s != "unknown" {
		return "", false
	}
	switch strings.ToLower(strings.TrimSpace(first(v.Content, fallback))) {
	case "ntfs", "windows_ntfs", "windows ntfs":
		return "NTFS", true
	case "bitlocker", "bitlocker to go":
		return "BitLocker", true
	case "ext2", "ext3", "ext4":
		return strings.ToLower(first(v.Content, fallback)), true
	case "microsoft basic data", "ebd0a0a2-b9e5-4433-87c0-68b6b72699c7":
		return "Windows 分区", false
	case "linux filesystem", "linux", "0fc63daf-8483-4772-8e79-3d69d8477de4":
		return "Linux 分区", false
	}
	return "", false
}

func candidates(list diskList) ([]candidate, int, int) {
	var targets []candidate
	seen := make(map[string]bool)
	count, skipped := 0, 0
	for _, whole := range list.AllDisksAndPartitions {
		parent := whole.DeviceIdentifier
		if !ValidDevice(parent) || strings.Contains(parent[len("disk"):], "s") {
			skipped++
			continue
		}
		count++
		ns := whole.Partitions
		if len(ns) == 0 {
			ns = []diskNode{whole}
		}
		for _, n := range ns {
			id := n.DeviceIdentifier
			if !ValidDevice(id) || seen[id] || len(whole.Partitions) != 0 && !strings.HasPrefix(id, parent+"s") {
				skipped++
				continue
			}
			seen[id] = true
			switch strings.ToLower(n.Content) {
			case "efi", "apple_apfs", "apple_hfs", "apple_boot", "apple_apfs_recovery", "apple_apfs_isc", "guid_partition_scheme", "fdisk_partition_scheme", "microsoft reserved":
				continue
			}
			targets = append(targets, candidate{n, parent})
		}
	}
	return targets, count, skipped
}

// A kernel mount pathname is already a pathname. Don't parse file URLs,
// split on white space, normalize Unicode or unescape literal "%xx" or "\040".
func validMountPath(p string) bool {
	return p != "/" && filepath.IsAbs(p) && filepath.Clean(p) == p && utf8.ValidString(p) &&
		!strings.ContainsRune(p, 0) && !strings.ContainsAny(p, "\r\n") && len(p) < 1023 &&
		strings.IndexFunc(p, func(r rune) bool { return unicode.In(r, unicode.Bidi_Control) }) < 0
}

// NFSDevice extracts a candidate device name. An IP export alias alone is not proof of ownership.
func NFSDevice(source string) string {
	id, _ := nfsSource(source)
	return id
}

func nfsSource(source string) (device string, vmnetFallback bool) {
	host, name, ok := strings.Cut(source, ":/mnt/")
	if !ok || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00\r\n") ||
		!utf8.ValidString(name) || strings.IndexFunc(host, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		return "", false
	}
	var alias string
	if strings.HasPrefix(strings.ToLower(name), identity.ExportAliasPrefix) {
		if strings.IndexFunc(name, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
			return "", false
		}
		alias = strings.ToLower(name[len(identity.ExportAliasPrefix):])
		if !ValidDevice(alias) {
			return "", false
		}
	}
	if m := nfsHost.FindStringSubmatch(strings.ToLower(host)); m != nil && ValidDevice(m[1]) {
		if alias != "" && alias != m[1] {
			return "", false
		}
		return m[1], false
	}
	if ip, err := netip.ParseAddr(host); err == nil && vmnet.Contains(ip) {
		return alias, true
	}
	return "", false
}

var statusLine = regexp.MustCompile(`^(?:/dev/)?(disk[0-9]+(?:s[0-9]+)?) on (.+) \([^()]*\) VM\[cpus: [0-9]+, ram: [0-9]+ MiB\]$`)

// The runtime checks its live VM sessions against the mounted export. Only a
// unique device and exact path pair can confirm an IP fallback in this snapshot.
func confirmFallbacks(mounts []Mount, status func() ([]byte, error)) {
	active := sync.OnceValue(func() map[string]string {
		raw, err := status()
		if err != nil {
			return nil
		}
		byPath := make(map[string]string)
		devices, paths := map[string]int{}, map[string]int{}
		for line := range strings.Lines(string(raw)) {
			match := statusLine.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
			if match == nil || !ValidDevice(match[1]) || !validMountPath(match[2]) {
				return nil
			}
			id, path := match[1], match[2]
			devices[id]++
			paths[norm.NFC.String(path)]++
			byPath[path] = id
		}
		for path, id := range byPath {
			if devices[id] != 1 || paths[norm.NFC.String(path)] != 1 {
				delete(byPath, path)
			}
		}
		return byPath
	})
	for i, m := range mounts {
		if m.Format == "nfs" {
			if _, fallback := nfsSource(m.Source); fallback {
				mounts[i].sessionDevice = active()[m.Path]
			}
		}
	}
}

type MountState uint8

const (
	Ambiguous MountState = iota
	Unmounted
	Native
	Managed
)

type MountTarget struct {
	Device string
	Mount  Mount
	State  MountState
}

func (m Mount) owner() (string, MountState) {
	if m.Format == "nfs" {
		id, fallback := nfsSource(m.Source)
		if fallback {
			if m.sessionDevice == "" || id != "" && id != m.sessionDevice {
				return id, Ambiguous
			}
			return m.sessionDevice, Managed
		}
		if id != "" {
			return id, Managed
		}
	}
	if id, ok := strings.CutPrefix(m.Source, "/dev/"); ok && ValidDevice(id) {
		return id, Native
	}
	return "", Native
}

// Only slash-delimited ancestors count. The system root is not an external mount.
func overlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// ResolveUnmount uses exact kernel bytes for selection, without touching the filesystem.
// Canonical equivalence can only veto a match or a claim that a path is unmounted.
func ResolveUnmount(mounts []Mount, target string) MountTarget {
	byDevice := ValidDevice(target)
	result := MountTarget{State: Unmounted}
	if byDevice {
		result.Device = target
	} else if !validMountPath(target) {
		return MountTarget{State: Ambiguous}
	}
	index := -1
	for i, m := range mounts {
		id, state := m.owner()
		if byDevice && id == target || !byDevice && m.Path == target {
			index = i
			result = MountTarget{Device: id, Mount: m, State: state}
			break
		}
	}
	if index < 0 {
		if !byDevice {
			canonical := norm.NFC.String(target)
			for _, m := range mounts {
				if norm.NFC.String(m.Path) == canonical {
					return MountTarget{State: Ambiguous}
				}
			}
		}
		return result
	}
	path := result.Mount.Path
	if !validMountPath(path) {
		return MountTarget{Device: result.Device, State: Ambiguous}
	}
	canonical := norm.NFC.String(path)
	for i, other := range mounts {
		if i == index {
			continue
		}
		id, _ := other.owner()
		if id != "" && id == result.Device || overlap(path, other.Path) || overlap(canonical, norm.NFC.String(other.Path)) {
			return MountTarget{Device: result.Device, State: Ambiguous}
		}
	}
	return result
}

func mounted(id string, mounts []Mount) (Mount, bool, bool) {
	r := ResolveUnmount(mounts, id)
	return r.Mount, r.State == Managed, r.State == Ambiguous
}

// ManagedMount exposes the ownership check for callers that only need a managed device.
func ManagedMount(mounts []Mount, target string) (string, bool, error) {
	r := ResolveUnmount(mounts, target)
	if r.State == Ambiguous {
		return "", false, ErrChanged
	}
	return r.Device, r.State == Managed, nil
}

func fingerprint(d Drive) string {
	// Include state and path so a stale "open" or "unmount" action cannot
	// silently apply after drive replacement, relocation or a mode change.
	text := fmt.Sprintf("%q/%q/%q/%d/%q/%q/%q/%q/%q/%t/%t/%t/%t/%t", d.ID, d.Name, d.Format, d.Bytes,
		d.Identity.Kind, d.Identity.Value, d.SessionToken, d.Access, d.MountPoint, d.Managed, d.NoBrowse, d.Protected, d.Verified, d.ParentOnly)
	digest := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", digest[:16])
}

func probe(c candidate, v info, mounts []Mount, mountsOK bool) (Drive, bool) {
	if c.node.DeviceIdentifier != v.DeviceIdentifier || v.Internal == nil || *v.Internal ||
		(v.VirtualOrPhysical != "Physical" && !v.parentOnly) ||
		(v.ParentWholeDisk != "" && v.ParentWholeDisk != c.parent) {
		return Drive{}, false
	}
	format, verified := classify(v, c.node.Content)
	if format == "" {
		return Drive{}, true
	}
	d := Drive{ID: v.DeviceIdentifier, Name: cleanLabel(first(v.VolumeName, c.node.VolumeName)),
		Model: cleanLabel(first(v.MediaName, v.IORegistryEntryName)), Format: format,
		Transport: cleanLabel(v.BusProtocol), Access: "off", Verified: verified,
		Protected: v.MediaReadOnly || v.ReadOnlyMedia || (v.WritableMedia != nil && !*v.WritableMedia),
		Identity:  identityFor(v), ParentOnly: v.parentOnly}
	if ValidUUID(v.session) && format == "NTFS" && verified {
		d.Session, d.SessionToken = true, v.session
		if d.Identity.Kind == "" {
			d.Identity = Identity{"MediaSession", v.session}
		}
	}
	d.IdentityKind, d.IdentityValue = d.Identity.Kind, d.Identity.Value
	d.HasIdentity = d.Identity.Kind != ""
	if d.Name == "" {
		d.Name = first(d.Model, format+" 卷")
	}
	for _, b := range []uint64{v.VolumeSize, v.TotalSize, v.DiskSize, c.node.Size} {
		if b > 0 {
			d.Bytes = b
			break
		}
	}
	m, managed, ambiguous := mounted(d.ID, mounts)
	switch {
	case !mountsOK || ambiguous:
		d.Access = "unknown"
	case m.Path != "":
		d.Managed = managed
		d.NoBrowse = m.NoBrowse
		d.MountPoint = m.Path
		d.Access = "rw"
		if m.ReadOnly {
			d.Access = "ro"
		}
		if m.Bytes > 0 && m.HasFree && m.Free <= m.Bytes {
			d.Bytes, d.Free, d.HasFree = m.Bytes, m.Free, true
		}
	case v.MountPoint != "" || c.node.MountPoint != "":
		d.Access = "unknown"
	case d.Format == "BitLocker":
		d.Access = "locked"
	}
	d.Token = fingerprint(d)
	return d, true
}

func readInfo(ctx context.Context, r Reader, id string) *info {
	raw, err := r.Info(ctx, id)
	if err != nil {
		return nil
	}
	var x info
	if _, err = plist.Unmarshal(raw, &x); err != nil || x.DeviceIdentifier != id {
		return nil
	}
	return &x
}

// diskutil can omit VirtualOrPhysical on slices. Confirm the entire chain
// against this scan's external physical list. Never use a parent's UUID.
func externalParent(ctx context.Context, r Reader, id string) bool {
	p := readInfo(ctx, r, id)
	return p != nil && p.Internal != nil && !*p.Internal && p.VirtualOrPhysical == "Physical" &&
		p.WholeDisk != nil && *p.WholeDisk && (p.ParentWholeDisk == "" || p.ParentWholeDisk == id) &&
		(p.PartitionMapPartition == nil || !*p.PartitionMapPartition)
}

type connectionReader interface {
	Connection(context.Context, string) string
}

func Scan(ctx context.Context, r Reader) (Listing, error) {
	if r == nil {
		return Listing{}, ErrUnavailable
	}
	raw, err := r.List(ctx)
	if err != nil {
		return Listing{}, ErrUnavailable
	}
	var listing diskList
	if _, err = plist.Unmarshal(raw, &listing); err != nil || listing.AllDisksAndPartitions == nil {
		return Listing{}, ErrUnavailable
	}
	targets, count, skipped := candidates(listing)
	// Bound disk arbitration jobs; unplugging one enclosure during a scan
	// must not discard the other good rows. No info call for internal disks.
	infos := make([]*info, len(targets))
	parents := make(map[string]func() bool)
	var jobs sync.WaitGroup
	sem := make(chan struct{}, 4)
	for n, c := range targets {
		if ctx.Err() != nil {
			break
		}
		parent := parents[c.parent]
		if parent == nil {
			parent = sync.OnceValue(func() bool { return externalParent(ctx, r, c.parent) })
			parents[c.parent] = parent
		}
		sem <- struct{}{}
		jobs.Go(func() {
			defer func() { <-sem }()
			var before string
			reader, canProbe := r.(connectionReader)
			mbr := canProbe && c.node.DeviceIdentifier != c.parent && c.node.Content == "Windows_NTFS"
			if mbr {
				before = reader.Connection(ctx, c.node.DeviceIdentifier)
			}
			x := readInfo(ctx, r, c.node.DeviceIdentifier)
			if x == nil {
				return
			}
			if x.VirtualOrPhysical == "" && x.DeviceIdentifier != c.parent && x.ParentWholeDisk == c.parent &&
				x.Internal != nil && !*x.Internal && x.WholeDisk != nil && !*x.WholeDisk &&
				x.PartitionMapPartition != nil && *x.PartitionMapPartition {
				x.parentOnly = parent()
			}
			if mbr && ValidUUID(before) && x.Content == "Windows_NTFS" && x.ParentWholeDisk == c.parent &&
				(x.parentOnly || x.VirtualOrPhysical == "Physical") {
				if reader.Connection(ctx, x.DeviceIdentifier) != before {
					return
				}
				x.session = before
			}
			infos[n] = x
		})
	}
	jobs.Wait()
	mounts, mountErr := r.Mounts()
	out := Listing{Drives: []Drive{}, Physical: count, Incomplete: skipped, MountsAvailable: mountErr == nil}
	for i, c := range targets {
		if infos[i] == nil {
			out.Incomplete++
			continue
		}
		d, ok := probe(c, *infos[i], mounts, mountErr == nil)
		if !ok {
			out.Incomplete++
			continue
		}
		if d.ID != "" {
			out.Drives = append(out.Drives, d)
		}
	}
	slices.SortStableFunc(out.Drives, func(a, b Drive) int {
		if (a.MountPoint != "") != (b.MountPoint != "") {
			if a.MountPoint != "" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (s Listing) Resolve(id, token string) (Drive, error) {
	if !ValidDevice(id) || token == "" {
		return Drive{}, ErrChanged
	}
	for _, d := range s.Drives {
		if d.ID == id && d.Token == token {
			return d, nil
		}
	}
	return Drive{}, ErrChanged
}

// Allows checks which desktop actions are available from this snapshot alone.
// A BitLocker unlock additionally needs a credential supplied by the caller.
func (d Drive) Allows(action string) bool {
	if !ValidDevice(d.ID) || d.ParentOnly && (!d.Session || !ValidUUID(d.SessionToken)) && action != "reveal" {
		return false
	}
	switch action {
	case "reveal":
		return validMountPath(d.MountPoint) && (d.Access == "ro" || d.Access == "rw")
	case "unmount":
		return d.Managed && d.HasIdentity && d.Allows("reveal")
	case "remountReadOnly", "remountReadWrite":
		return d.Allows("unmount") && d.Verified &&
			(action == "remountReadOnly" && d.Access == "rw" || action == "remountReadWrite" && d.Access == "ro" && !d.Protected)
	case "mount", "mountReadOnly":
		if d.Managed || !d.Verified || !d.HasIdentity || action == "mount" && d.Protected {
			return false
		}
		if d.Format == "BitLocker" {
			return d.Access == "locked"
		}
		// Native read-only NTFS can be handed off in either requested mode.
		return d.Access == "off" || d.Access == "ro" && d.Format == "NTFS"
	}
	return false
}
