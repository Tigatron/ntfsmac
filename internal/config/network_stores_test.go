package config

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"
)

func TestDSStoreNetworkDisabled(t *testing.T) {
	for _, tc := range []struct {
		out  string
		err  error
		want bool
	}{
		{" 1\n", nil, true}, {"\tTrUe ", nil, true}, {"0", nil, false}, {"false", nil, false},
		{"yes", nil, false}, {"", os.ErrNotExist, false}, {"1", os.ErrPermission, false},
	} {
		run := DefaultsRunner(func(ctx context.Context, args ...string) ([]byte, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 2*time.Second || !slices.Equal(args, []string{"read", "com.apple.desktopservices", "DSDontWriteNetworkStores"}) {
				t.Fatal(deadline, args)
			}
			return []byte(tc.out), tc.err
		})
		if got := run.DSStoreNetworkDisabled(t.Context()); got != tc.want {
			t.Fatalf("%q, %v: got %t", tc.out, tc.err, got)
		}
	}
}
