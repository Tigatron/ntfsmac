package cli

import (
	"fmt"
	"testing"

	"github.com/Tigatron/ntfsgo/internal/preflight"
)

func TestStableErrorCodes(t *testing.T) {
	for err, code := range map[error]string{
		errArgs: "ERR_INVALID_ARGS", preflight.ErrInvalidRoot: "ERR_INVALID_ARGS", preflight.ErrUnsafeRoot: "ERR_UNSAFE_ROOT",
		preflight.ErrExternalVolume: "ERR_EXTERNAL_VOLUME", preflight.ErrChanged: "ERR_DIR_CHANGED",
		preflight.ErrLimitExceeded: "ERR_LIMIT_EXCEEDED", preflight.ErrUnreadable: "ERR_UNREADABLE", preflight.ErrUnsupported: "ERR_UNSUPPORTED",
	} {
		if got := errorCode(fmt.Errorf("scan: %w", err)); got != code {
			t.Errorf("%v: got %s, want %s", err, got, code)
		}
	}
}
