//go:build darwin && arm64

package desktop

import (
	"context"
	"slices"
	"time"

	"github.com/Tigatron/ntfsgo/internal/ops"
	"github.com/egoist/mygo"
)

// File events are untrusted hints. Only Refresh can supply device identities.
func listen(ctx context.Context, path string, hintsOnly bool, notify func()) {
	for ctx.Err() == nil {
		watcher, err := mygo.WatchFiles(ctx, path, mygo.FileWatchOptions{
			HintsOnly: hintsOnly, Debounce: 160 * time.Millisecond, MaxDelay: 600 * time.Millisecond,
		})
		if err == nil {
			for ctx.Err() == nil {
				if _, err = watcher.Next(ctx); err != nil {
					break
				}
				notify()
			}
			watcher.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(4 * time.Second):
		}
	}
}

func (d *Desktop) startListeners(parent context.Context) context.CancelFunc {
	ctx, stop := context.WithCancel(parent)
	// Keep /Volumes and /dev hints-only (avoid statting mounted volumes or
	// large device trees). Diff local state dirs against their startup snapshot
	// so macOS FSEvents creation replays from just before start do not trigger
	// spurious startup rescans.
	for _, target := range []struct {
		path      string
		hintsOnly bool
	}{
		{"/Volumes", true},
		{"/dev", true},
		{d.opsDir, false},
		{d.configDir, false},
	} {
		if target.path != "" {
			go listen(ctx, target.path, target.hintsOnly, d.notifyChange)
		}
	}
	return stop
}

// Keep the fallback cheap: poll ops/ only, never diskutil. It is created
// lazily, and some filesystems coalesce a whole operation into one hint.
func (d *Desktop) watch(ctx context.Context, updates <-chan struct{}, emit func(bool)) {
	var stop context.CancelFunc
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	var previous []ops.Record
	ticker := time.NewTicker(1200 * time.Millisecond)
	defer ticker.Stop()
	for {
		demo := d.isDemo()
		if demo && stop != nil {
			stop()
			stop = nil
			previous = nil
		}
		if !demo && stop == nil {
			stop = d.startListeners(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-updates:
			select {
			case <-ctx.Done():
				return
			case <-time.After(120 * time.Millisecond):
			}
			select {
			case <-updates:
			default:
			}
			emit(false)
		case <-ticker.C:
			var records []ops.Record
			if sample := d.demoSnapshot(); sample != nil {
				records = sample.operations()
			} else {
				records, _ = recent(d.opsDir)
			}
			active := slices.ContainsFunc(records, func(r ops.Record) bool { return !r.Finished() })
			if active || !slices.EqualFunc(previous, records, func(a, b ops.Record) bool {
				return a.OpID == b.OpID && a.Phase == b.Phase && a.UpdatedAt == b.UpdatedAt
			}) {
				emit(active)
			}
			previous = records
		}
	}
}
