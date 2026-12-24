package xpc

import (
	"context"
	"os"
	"time"

	"github.com/Tigatron/ntfsgo/internal/identity"
)

// Health contains only closed status values safe for diagnostic exports.
type Health struct {
	Bridge        string `json:"bridge"`
	Helper        string `json:"helper"`
	FDA           string `json:"fda"`
	RuntimeExists bool   `json:"runtime_exists"`
}

func (c Client) Diagnose(ctx context.Context) Health {
	st, err := os.Lstat(identity.RuntimePrefix)
	h := Health{Bridge: "unavailable", Helper: "unavailable", FDA: "unavailable", RuntimeExists: err == nil && st.IsDir()}
	// A locked session still proves that the bridge is reachable.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := c.SessionCheck(ctx); err == nil {
		h.Bridge = "available"
		if _, err := c.HelperVersion(ctx); err == nil {
			h.Helper = "available"
		}
		if granted, err := c.CheckFDA(ctx); err == nil {
			h.FDA = "denied"
			if granted {
				h.FDA = "granted"
			}
		}
	}
	return h
}
