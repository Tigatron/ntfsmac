package volume

import (
	"fmt"
	"strings"

	"github.com/Tigatron/ntfsgo/internal/xpc"
)

func (d Drive) Driver(preferred string) string {
	if strings.HasPrefix(d.Format, "ext") {
		return "ext"
	}
	return preferred
}

// Bind both clients to the same live media evidence. The UI fingerprint
// protects the snapshot, while the bridge checks the attachment during auth.
func (d Drive) MountRequest(opts xpc.MutationOptions, driver string, readOnly bool) xpc.MountRequest {
	opts.TargetSummary = &xpc.TargetSummary{Label: d.Name, SizeText: fmt.Sprintf("%d B", d.Bytes),
		UUID: d.Identity.Value, Format: d.Format}
	r := xpc.MountRequest{MutationOptions: opts, Device: d.ID, ReadOnly: &readOnly,
		Driver: d.Driver(driver), ExpectedToken: d.SessionToken}
	if d.Identity.Kind == "VolumeUUID" || d.Identity.Kind == "DiskUUID" {
		r.ExpectedUUID = d.Identity.Value
	}
	return r
}
