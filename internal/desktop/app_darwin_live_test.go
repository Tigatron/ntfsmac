//go:build darwin && arm64 && live_darwin

package desktop

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/egoist/mygo"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ntfsgo-livedarwin-")
	if err != nil {
		panic(err)
	}
	for _, path := range []mygo.PathName{mygo.PathUserData, mygo.PathLogs, mygo.PathCache} {
		mygo.App.SetPath(path, dir)
	}
	mygo.App.SetName("NTFSGoLiveTest")
	mygo.App.OnWindowAllClosed(func() {})
	done := make(chan int, 1)
	mygo.App.WhenReady(func() {
		go func() {
			code := m.Run()
			mygo.App.Quit()
			done <- code
		}()
	})
	_ = mygo.App.Run()
	code := <-done
	os.RemoveAll(dir)
	os.Exit(code)
}

func waitLive(t *testing.T, what string, timeout time.Duration, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var ok bool
		mygo.RunOnMain(func() { ok = ready() })
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func launchLiveDesktop(t *testing.T) (*Desktop, *reader, *mainController, *mygo.Window) {
	t.Helper()
	d, r := fixture(t, "off")
	var main *mainController
	var win *mygo.Window
	before := map[*mygo.Window]bool{}
	mygo.RunOnMain(func() {
		for _, w := range mygo.Windows() {
			before[w] = true
		}
		main, _ = launch(d)
		for _, w := range mygo.Windows() {
			if !before[w] && w.Title() == "NTFSGo" {
				win = w
			}
		}
	})
	if win == nil {
		t.Fatal("workbench window not created")
	}
	t.Cleanup(func() {
		// Cancel this test's watchers, timers, and OnActivate handler without
		// stopping TestMain's shared AppKit run loop.
		off := mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) { e.PreventDefault() })
		d.quit()
		mygo.RunOnMain(func() {
			for _, w := range mygo.Windows() {
				if !before[w] && !w.IsDestroyed() {
					w.Destroy()
				}
			}
		})
		off()
	})
	waitLive(t, "initial scan", 5*time.Second, func() bool {
		return windowVisible(win) && main.snapshot.Peek() != nil && !main.refreshing
	})
	return d, r, main, win
}

func TestLiveDarwinPickerMinimize(t *testing.T) {
	t.Run("minimize requested while picker active is blocked cleanly by SetMinimizable", func(t *testing.T) {
		d, r, _, win := launchLiveDesktop(t)
		scansBefore := r.scans.Load()
		wakesBefore := wakeRefreshCount.Load()
		watchesBefore := watchRefreshCount.Load()
		var minimizedCount atomic.Int32
		win.OnMinimize(func() { minimizedCount.Add(1) })

		var minimizableAtDialog, visAtDialog, minAtDialog atomic.Bool
		orig := openDirDialog
		t.Cleanup(func() { openDirDialog = orig })
		openDirDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
			mygo.RunOnMain(func() {
				minimizableAtDialog.Store(opts.Parent.IsMinimizable())
				opts.Parent.Minimize()
			})
			// Wait past AppKit's miniaturize animation window to prove miniaturize: was refused.
			time.Sleep(800 * time.Millisecond)
			mygo.RunOnMain(func() {
				visAtDialog.Store(windowVisible(opts.Parent))
				minAtDialog.Store(opts.Parent.IsMinimized())
			})
			return nil, nil
		}

		if _, err := d.PreflightPickDir(context.Background()); err != nil {
			t.Fatalf("PreflightPickDir failed: %v", err)
		}
		var minimizableAfter bool
		mygo.RunOnMain(func() { minimizableAfter = win.IsMinimizable() })
		if minimizableAtDialog.Load() {
			t.Fatal("parent remained minimizable while picker owned it")
		}
		if !visAtDialog.Load() || minAtDialog.Load() || minimizedCount.Load() != 0 {
			t.Fatalf("parent minimized during active picker: vis=%v min=%v events=%d", visAtDialog.Load(), minAtDialog.Load(), minimizedCount.Load())
		}
		if !minimizableAfter {
			t.Fatal("parent minimizable flag was not restored after picker")
		}
		// Normal minimization works again after picker releases the window.
		mygo.RunOnMain(func() { win.Minimize() })
		waitLive(t, "post-picker normal minimize", 4*time.Second, func() bool {
			return win.IsMinimized() && !windowVisible(win)
		})
		wakeDelta := wakeRefreshCount.Load() - wakesBefore
		watchDelta := watchRefreshCount.Load() - watchesBefore
		scanDelta := r.scans.Load() - scansBefore
		if wakeDelta != 0 || scanDelta != 0 {
			t.Fatalf("unexpected refreshes: scans=%d wake=%d watch=%d", scanDelta, wakeDelta, watchDelta)
		}
	})

	for _, tc := range []struct {
		name        string
		waitRestore bool
	}{
		{name: "in-flight-return-between-minimize-and-restore", waitRestore: false},
		{name: "in-flight-wait-restore-then-return", waitRestore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, r, _, win := launchLiveDesktop(t)
			scansBefore := r.scans.Load()
			wakesBefore := wakeRefreshCount.Load()
			watchesBefore := watchRefreshCount.Load()
			t0 := time.Now()
			minCh := make(chan struct{}, 4)
			restoreCh := make(chan struct{}, 4)
			var minCount, restoreCount atomic.Int32
			win.OnMinimize(func() {
				n := minCount.Add(1)
				t.Logf("+%v OnMinimize#%d vis=%v min=%v", time.Since(t0), n, win.IsVisible(), win.IsMinimized())
				select {
				case minCh <- struct{}{}:
				default:
				}
			})
			win.OnRestore(func() {
				n := restoreCount.Add(1)
				t.Logf("+%v OnRestore#%d vis=%v min=%v", time.Since(t0), n, win.IsVisible(), win.IsMinimized())
				select {
				case restoreCh <- struct{}{}:
				default:
				}
			})

			var restoredVisible atomic.Bool
			orig := openDirDialog
			t.Cleanup(func() { openDirDialog = orig })
			openDirDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
				t.Logf("+%v openDirDialog entered", time.Since(t0))
				select {
				case <-minCh:
					t.Logf("+%v openDirDialog got OnMinimize", time.Since(t0))
				case <-time.After(4 * time.Second):
					t.Error("timed out waiting for in-flight OnMinimize")
					return nil, nil
				}
				if tc.waitRestore {
					select {
					case <-restoreCh:
						mygo.RunOnMain(func() { restoredVisible.Store(windowVisible(opts.Parent)) })
					case <-time.After(4 * time.Second):
						t.Error("timed out waiting for active-picker OnRestore")
						return nil, nil
					}
				}
				return nil, nil
			}

			// Start real AppKit miniaturize animation BEFORE picker acquires parent,
			// then acquire parent immediately while the window is still animating/visible.
			mygo.RunOnMain(func() { win.Minimize() })
			if _, err := d.PreflightPickDir(context.Background()); err != nil {
				t.Fatalf("PreflightPickDir failed: %v", err)
			}
			t.Logf("+%v PreflightPickDir returned", time.Since(t0))
			if tc.waitRestore && !restoredVisible.Load() {
				t.Fatal("parent was not visible after active-picker OnRestore")
			}
			// Wait past the async OnRestore and the subsequent deferred OnMinimize.
			waitLive(t, "async restore and deferred minimize settled", 6*time.Second, func() bool {
				return restoreCount.Load() >= 1 && minCount.Load() >= 2 && win.IsMinimized() && !windowVisible(win)
			})
			time.Sleep(400 * time.Millisecond)
			var settled bool
			mygo.RunOnMain(func() { settled = win.IsMinimized() && !windowVisible(win) })
			if !settled {
				t.Fatal("window did not remain minimized after async restore + deferred minimize")
			}
			wakeDelta := wakeRefreshCount.Load() - wakesBefore
			watchDelta := watchRefreshCount.Load() - watchesBefore
			scanDelta := r.scans.Load() - scansBefore
			if wakeDelta != 0 || scanDelta != 0 {
				t.Fatalf("async restore triggered unexpected refreshes: scans=%d wake=%d watch=%d", scanDelta, wakeDelta, watchDelta)
			}
		})
	}
}

func TestLiveDarwinPickerCloseThenHide(t *testing.T) {
	_, r, main, win := launchLiveDesktop(t)
	scansBefore := r.scans.Load()
	wakesBefore := wakeRefreshCount.Load()
	watchesBefore := watchRefreshCount.Load()

	var closeBeforeHide, closeAfterHide, visibleAfterHide atomic.Bool
	orig := openDirDialog
	t.Cleanup(func() { openDirDialog = orig })
	openDirDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		win.Update(func() {
			main.closeWindow()
			closeBeforeHide.Store(main.names.closeAfterPick)
		})
		waitLive(t, "closeAfterPick recorded", 2*time.Second, func() bool { return closeBeforeHide.Load() })
		mygo.RunOnMain(func() {
			win.Hide()
			visibleAfterHide.Store(windowVisible(win))
		})
		time.Sleep(150 * time.Millisecond)
		var checked atomic.Bool
		win.Update(func() {
			closeAfterHide.Store(main.names.closeAfterPick)
			checked.Store(true)
		})
		waitLive(t, "closeAfterPick rechecked after Hide bounce", 2*time.Second, func() bool { return checked.Load() })
		return nil, nil
	}

	win.Update(func() { main.scanDirectory(false) })
	waitLive(t, "deferred destroy after close+hide", 4*time.Second, win.IsDestroyed)
	if !visibleAfterHide.Load() {
		t.Fatal("parent did not stay visible after native Hide during picker")
	}
	if !closeAfterHide.Load() {
		t.Fatal("native Hide bounce cleared closeAfterPick")
	}
	wakeDelta := wakeRefreshCount.Load() - wakesBefore
	watchDelta := watchRefreshCount.Load() - watchesBefore
	scanDelta := r.scans.Load() - scansBefore
	if wakeDelta != 0 || scanDelta != 0 {
		t.Fatalf("closeWindow+Hide triggered unexpected refreshes: scans=%d wake=%d watch=%d", scanDelta, wakeDelta, watchDelta)
	}
}

func TestLiveDarwinConfigDirWatch(t *testing.T) {
	d, r, main, _ := launchLiveDesktop(t)
	scansBefore := r.scans.Load()
	wakesBefore := wakeRefreshCount.Load()
	watchesBefore := watchRefreshCount.Load()
	// Idle window must not receive spurious startup FSEvents replays from configDir.
	time.Sleep(800 * time.Millisecond)
	if delta, wakes, watches := r.scans.Load()-scansBefore, wakeRefreshCount.Load()-wakesBefore, watchRefreshCount.Load()-watchesBefore; delta != 0 || wakes != 0 || watches != 0 {
		t.Fatalf("idle window had spurious startup refreshes: scans=%d wake=%d watch=%d", delta, wakes, watches)
	}
	// A real config.json change must still trigger a live refresh via watch.
	cfg := config.Default()
	cfg.AutoOpenFinder = true
	if err := config.Save(d.configDir, cfg); err != nil {
		t.Fatalf("config.Save failed: %v", err)
	}
	waitLive(t, "live config change refresh", 4*time.Second, func() bool {
		snap := main.snapshot.Peek()
		return watchRefreshCount.Load() > watchesBefore && r.scans.Load() > scansBefore && snap != nil && snap.Config.AutoOpenFinder && !main.refreshing
	})
}
