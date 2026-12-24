//go:build darwin && arm64 && !live_darwin

package desktop

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ntfsgo-apptest-")
	if err != nil {
		panic(err)
	}
	for _, path := range []mygo.PathName{mygo.PathUserData, mygo.PathLogs, mygo.PathCache} {
		mygo.App.SetPath(path, dir)
	}
	apptest.Install()
	code := apptest.Run(m)
	os.RemoveAll(dir)
	os.Exit(code)
}

type testApp struct {
	main    *mainController
	tray    *trayController
	window  *mygo.Window
	popover *mygo.Window
}

func launchTestApp(t *testing.T, d *Desktop) testApp {
	t.Helper()
	apptest.Reset()
	var app testApp
	mygo.RunOnMain(func() { app.main, app.tray = launch(d) })
	// Let the real shutdown handler cancel timers and watchers but keep the
	// fake event loop running so the next test has its own windows.
	off := mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) { e.PreventDefault() })
	t.Cleanup(func() {
		d.quit()
		mygo.RunOnMain(func() {
			for _, win := range apptest.Windows() {
				win.Destroy()
			}
		})
		off()
	})
	windows := apptest.Windows()
	if len(windows) != 2 {
		t.Fatalf("got %d windows, want workbench and popover", len(windows))
	}
	app.window, app.popover = windows[0], windows[1]
	return app
}

func waitForApp(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		var ok bool
		mygo.RunOnMain(func() { ok = ready() })
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func withOpenDirHook(t *testing.T, hook func(opts mygo.OpenDialogOptions)) {
	t.Helper()
	orig := openDirDialog
	t.Cleanup(func() { openDirDialog = orig })
	openDirDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		if hook != nil {
			hook(opts)
		}
		return orig(opts)
	}
}

func TestAppPickerCloseKeepsLiveParent(t *testing.T) {
	d, _ := fixture(t, "off")
	app := launchTestApp(t, d)
	parent := app.window
	for i := range 12 {
		if i > 0 {
			mygo.RunOnMain(func() { d.showMain("preflight", "") })
			windows := apptest.Windows()
			parent = windows[len(windows)-1]
		}
		waitForApp(t, "visible workbench", func() bool { return windowVisible(parent) })
		before := len(apptest.Dialogs())
		var countAtClose int
		parent.OnClosed(func() { countAtClose = len(apptest.Dialogs()) })
		// Inject a concurrent picker and Close() once the first picker owns the parent.
		concurrent := make(chan error, 1)
		var hooked atomic.Bool
		var destroyedAtClose atomic.Bool
		withOpenDirHook(t, func(opts mygo.OpenDialogOptions) {
			if !hooked.CompareAndSwap(false, true) {
				return
			}
			go func() {
				_, err := d.PreflightPickDir(t.Context())
				concurrent <- err
			}()
			mygo.RunOnMain(func() {
				parent.Close()
				destroyedAtClose.Store(parent.IsDestroyed())
			})
		})
		_, pickErr := d.PreflightPickDir(t.Context())
		if pickErr != nil {
			t.Fatalf("picker %d: %v", i, pickErr)
		}
		if err := <-concurrent; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("overlapping picker %d: %v", i, err)
		}
		if destroyedAtClose.Load() {
			t.Fatalf("iteration %d: parent destroyed while picker owned it", i)
		}
		waitForApp(t, "deferred close", parent.IsDestroyed)
		dialogs := apptest.Dialogs()
		if countAtClose != len(dialogs) || countAtClose <= before {
			t.Fatalf("iteration %d: dialogs before=%d at close=%d after=%d", i, before, countAtClose, len(dialogs))
		}
		for _, dialog := range dialogs[before:] {
			if dialog.Open == nil || !dialog.Open.Directory || dialog.Open.Parent != parent {
				t.Fatalf("iteration %d: picker lost its live parent: %+v", i, dialog.Open)
			}
		}
		if _, err := d.PreflightPickDir(t.Context()); !errors.Is(err, context.Canceled) || len(apptest.Dialogs()) != countAtClose {
			t.Fatalf("picker dispatched after destruction: %v", err)
		}
	}
}

func TestAppPickerProtectsAgainstPostedDestroyAndHide(t *testing.T) {
	// Queued before the picker starts: FIFO flush drains the close/hide first,
	// so the picker never dispatches a dialog against a closing/hidden window.
	for _, path := range []string{"destroy", "hide"} {
		t.Run("queued-before/"+path, func(t *testing.T) {
			d, _ := fixture(t, "off")
			app := launchTestApp(t, d)
			waitForApp(t, "visible workbench", func() bool { return windowVisible(app.window) })
			var pickErr error
			mygo.RunOnMain(func() {
				if path == "destroy" {
					app.main.closeWindow()
				} else {
					mygo.App.WhenReady(app.main.hide)
				}
				_, pickErr = d.PreflightPickDir(t.Context())
			})
			if !errors.Is(pickErr, context.Canceled) || len(apptest.Dialogs()) != 0 {
				t.Fatalf("queued-before %s: err=%v dialogs=%+v", path, pickErr, apptest.Dialogs())
			}
			if path == "destroy" {
				waitForApp(t, "window destroyed", app.window.IsDestroyed)
			} else {
				waitForApp(t, "window hidden", func() bool { return !windowVisible(app.window) })
			}
		})
	}

	// Arriving while a picker already owns the parent: keep the parent alive and
	// visible until Dialog.Open finishes, then apply the deferred transition.
	for _, path := range []string{"closeWindow", "controllerHide", "nativeHide", "nativeMinimize"} {
		t.Run("during-active/"+path, func(t *testing.T) {
			d, r := fixture(t, "off")
			app := launchTestApp(t, d)
			waitForApp(t, "initial scan", func() bool { return app.main.snapshot.Peek() != nil && !app.main.refreshing })
			scansBefore := r.scans.Load()
			var visibleDuring atomic.Bool
			withOpenDirHook(t, func(opts mygo.OpenDialogOptions) {
				mygo.RunOnMain(func() {
					switch path {
					case "closeWindow":
						app.main.closeWindow()
					case "controllerHide":
						app.main.hide()
					case "nativeHide":
						app.window.Hide()
					case "nativeMinimize":
						app.window.Minimize()
					}
					visibleDuring.Store(windowVisible(app.window))
				})
			})
			_, pickErr := d.PreflightPickDir(t.Context())
			if pickErr != nil {
				t.Fatalf("%s interrupted picker: %v", path, pickErr)
			}
			if !visibleDuring.Load() {
				t.Fatalf("%s hid/destroyed parent before Dialog.Open", path)
			}
			dialogs := apptest.Dialogs()
			if len(dialogs) != 1 || dialogs[0].Open == nil || dialogs[0].Open.Parent != app.window {
				t.Fatalf("%s lost live parent: %+v", path, dialogs)
			}
			switch path {
			case "closeWindow", "controllerHide":
				waitForApp(t, "deferred destruction", app.window.IsDestroyed)
			case "nativeHide":
				waitForApp(t, "deferred native hide", func() bool { return !app.window.IsVisible() })
				if got := r.scans.Load() - scansBefore; got != 0 {
					t.Fatalf("nativeHide bounce caused %d extra scans", got)
				}
			case "nativeMinimize":
				waitForApp(t, "deferred native minimize", app.window.IsMinimized)
				if got := r.scans.Load() - scansBefore; got != 0 {
					t.Fatalf("nativeMinimize bounce caused %d extra scans", got)
				}
			}
		})
	}

	t.Run("during-active/closeWindow-then-nativeHide-preserves-destroy", func(t *testing.T) {
		d, r := fixture(t, "off")
		app := launchTestApp(t, d)
		waitForApp(t, "initial scan", func() bool { return app.main.snapshot.Peek() != nil && !app.main.refreshing })
		scansBefore := r.scans.Load()
		var closeFlagBeforeReturn atomic.Bool
		withOpenDirHook(t, func(opts mygo.OpenDialogOptions) {
			app.window.Update(func() { app.main.closeWindow() })
			flushMainLoop(t.Context())
			mygo.RunOnMain(func() { app.window.Hide() })
			flushMainLoop(t.Context())
			app.window.Update(func() { closeFlagBeforeReturn.Store(app.main.names.closeAfterPick) })
			flushMainLoop(t.Context())
		})
		app.window.Update(func() { app.main.scanDirectory(false) })
		waitForApp(t, "deferred destruction after close+hide", app.window.IsDestroyed)
		if !closeFlagBeforeReturn.Load() {
			t.Fatal("native Hide bounce cleared closeAfterPick before picker returned")
		}
		if got := r.scans.Load() - scansBefore; got != 0 {
			t.Fatalf("closeWindow+nativeHide caused %d extra scans", got)
		}
	})
}

func TestAppPickerBeforeQuitStopsQueuedAndNewDialogs(t *testing.T) {
	d, _ := fixture(t, "off")
	app := launchTestApp(t, d)
	waitForApp(t, "visible workbench", func() bool { return windowVisible(app.window) })
	app.window.Minimize()
	if _, err := d.PreflightPickDir(t.Context()); !errors.Is(err, context.Canceled) || len(apptest.Dialogs()) != 0 {
		t.Fatalf("picker dispatched while minimized: %v", err)
	}
	app.window.Restore()
	if _, err := d.PreflightPickDir(t.Context()); err != nil || len(apptest.Dialogs()) != 1 {
		t.Fatalf("expected an attached picker before quitting: %v", err)
	}
	atQuit := -1
	off := mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { atQuit = len(apptest.Dialogs()) })
	defer off()
	var queuedErr error
	mygo.RunOnMain(func() {
		// d.quit marks shutdown synchronously before posting App.Quit to the FIFO.
		d.quit()
		_, queuedErr = d.PreflightPickDir(t.Context())
	})
	mygo.RunOnMain(func() {})
	if atQuit != 1 || len(apptest.Dialogs()) != atQuit || !errors.Is(queuedErr, context.Canceled) {
		t.Fatalf("queued picker: at quit=%d after=%d err=%v", atQuit, len(apptest.Dialogs()), queuedErr)
	}
	for range 10 {
		if _, err := d.PreflightPickDir(t.Context()); !errors.Is(err, context.Canceled) {
			t.Fatalf("new picker after quit returned %v", err)
		}
	}
	if got := len(apptest.Dialogs()); got != atQuit {
		t.Fatalf("dialogs after quit increased from %d to %d", atQuit, got)
	}
}

func TestAppNativeQuitDefersActivePickerAndBlocksWorkerPicker(t *testing.T) {
	t.Run("same-turn App.Quit on main thread blocks new picker", func(t *testing.T) {
		d, _ := fixture(t, "off")
		app := launchTestApp(t, d)
		waitForApp(t, "visible workbench", func() bool { return windowVisible(app.window) })
		atQuit := -1
		off := mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
			if atQuit < 0 {
				atQuit = len(apptest.Dialogs())
			}
		})
		defer off()
		var sameTurnErr error
		mygo.RunOnMain(func() {
			mygo.App.Quit()
			_, sameTurnErr = d.PreflightPickDir(t.Context())
		})
		if !errors.Is(sameTurnErr, context.Canceled) {
			t.Fatalf("same-turn picker after App.Quit = %v, want context.Canceled", sameTurnErr)
		}
		if atQuit != 0 || len(apptest.Dialogs()) != 0 {
			t.Fatalf("same-turn App.Quit dispatched picker: atQuit=%d total=%d", atQuit, len(apptest.Dialogs()))
		}
	})

	t.Run("worker queued behind App.Quit", func(t *testing.T) {
		d, _ := fixture(t, "off")
		app := launchTestApp(t, d)
		waitForApp(t, "visible workbench", func() bool { return windowVisible(app.window) })
		workerErr := make(chan error, 1)
		mygo.RunOnMain(func() {
			mygo.App.Quit()
			go func() {
				_, err := d.PreflightPickDir(t.Context())
				workerErr <- err
			}()
		})
		if err := <-workerErr; !errors.Is(err, context.Canceled) {
			t.Fatalf("worker picker after App.Quit = %v, want context.Canceled", err)
		}
		if got := len(apptest.Dialogs()); got != 0 {
			t.Fatalf("worker picker dispatched %d dialogs after App.Quit", got)
		}
	})

	t.Run("App.Quit while picker active keeps parent alive and resumes quit", func(t *testing.T) {
		d, _ := fixture(t, "off")
		app := launchTestApp(t, d)
		waitForApp(t, "visible workbench", func() bool { return windowVisible(app.window) })
		var quits atomic.Int32
		var liveAtFirstQuit atomic.Bool
		off := mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
			if quits.Add(1) == 1 {
				liveAtFirstQuit.Store(!app.window.IsDestroyed())
			}
		})
		defer off()
		withOpenDirHook(t, func(opts mygo.OpenDialogOptions) {
			mygo.App.Quit()
			flushMainLoop(t.Context())
		})
		_, pickErr := d.PreflightPickDir(t.Context())
		waitForApp(t, "resumed quit after picker", func() bool { return quits.Load() >= 2 })
		if !liveAtFirstQuit.Load() {
			t.Fatal("parent window destroyed before active picker finished")
		}
		if !errors.Is(pickErr, context.Canceled) {
			t.Fatalf("active picker during quit = %v, want context.Canceled (skip post-quit scan)", pickErr)
		}
		dialogs := apptest.Dialogs()
		if len(dialogs) != 1 || dialogs[0].Open == nil || dialogs[0].Open.Parent != app.window {
			t.Fatalf("active picker lost parent: %+v", dialogs)
		}
		if _, err := d.PreflightPickDir(t.Context()); !errors.Is(err, context.Canceled) || len(apptest.Dialogs()) != 1 {
			t.Fatalf("picker dispatched after resumed quit: %v, dialogs=%d", err, len(apptest.Dialogs()))
		}
	})

	t.Run("d.quit plus parent.Close while scanDirectory picker active keeps parent alive", func(t *testing.T) {
		d, _ := fixture(t, "off")
		app := launchTestApp(t, d)
		waitForApp(t, "visible workbench", func() bool { return windowVisible(app.window) })
		var quits atomic.Int32
		var destroyedAtClose atomic.Bool
		var liveAtFirstQuit atomic.Bool
		off := mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
			if quits.Add(1) == 1 {
				liveAtFirstQuit.Store(!app.window.IsDestroyed())
			}
		})
		defer off()
		withOpenDirHook(t, func(opts mygo.OpenDialogOptions) {
			mygo.RunOnMain(func() {
				d.quit()
				app.window.Close()
				destroyedAtClose.Store(app.window.IsDestroyed())
			})
			flushMainLoop(t.Context())
		})
		app.window.Update(func() { app.main.scanDirectory(false) })
		waitForApp(t, "resumed quit after UI picker", func() bool { return quits.Load() >= 2 })
		if destroyedAtClose.Load() || !liveAtFirstQuit.Load() {
			t.Fatalf("parent destroyed during active UI picker: destroyedAtClose=%v liveAtFirstQuit=%v", destroyedAtClose.Load(), liveAtFirstQuit.Load())
		}
		dialogs := apptest.Dialogs()
		if len(dialogs) != 1 || dialogs[0].Open == nil || dialogs[0].Open.Parent != app.window {
			t.Fatalf("active UI picker lost parent: %+v", dialogs)
		}
		if _, err := d.PreflightPickDir(t.Context()); !errors.Is(err, context.Canceled) || len(apptest.Dialogs()) != 1 {
			t.Fatalf("picker dispatched after d.quit+Close: %v, dialogs=%d", err, len(apptest.Dialogs()))
		}
	})
}

// Count entry into List, including scans still blocked inside it. The real
// volume scanner, mount verification and window queues all use this reader.
type appReader struct {
	*reader
	started atomic.Int32
	gates   map[int32]chan struct{}
}

func (r *appReader) List(ctx context.Context) ([]byte, error) {
	if gate := r.gates[r.started.Add(1)]; gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return r.reader.List(ctx)
}

func TestAppMinimizeDropsQueuedWatchRefresh(t *testing.T) {
	d, r := fixture(t, "off")
	firstScan := make(chan struct{})
	reads := &appReader{reader: r, gates: map[int32]chan struct{}{1: firstScan}}
	d.reader = reads
	app := launchTestApp(t, d)
	waitForApp(t, "blocked initial scan", func() bool { return reads.started.Load() == 1 })
	d.notifyChange()
	waitForApp(t, "watch repeat", func() bool { return app.main.refreshing && app.main.repeat })
	app.window.Minimize()
	close(firstScan)
	waitForApp(t, "first scan completion", func() bool { return !app.main.refreshing })
	if got := reads.started.Load(); got != 1 {
		t.Fatalf("minimized workbench started %d scans, want 1", got)
	}
	app.window.Restore()
	waitForApp(t, "restore refresh", func() bool { return reads.started.Load() >= 2 && !app.main.refreshing })
	if got := reads.started.Load(); got != 2 {
		t.Fatalf("restored workbench started %d scans, want 2", got)
	}
}

func TestAppPopoverShowHideSkipsScanAndReopenRefreshes(t *testing.T) {
	d, r := fixture(t, "off")
	app := launchTestApp(t, d)
	waitForApp(t, "initial scan", func() bool { return app.main.snapshot.Peek() != nil && !app.main.refreshing })
	app.window.Minimize()
	before := r.scans.Load()
	mygo.RunOnMain(func() {
		app.popover.Show()
		app.popover.Hide()
	})
	waitForApp(t, "popover updates", func() bool { return !app.tray.refreshing })
	if delta := r.scans.Load() - before; delta != 0 {
		t.Fatalf("same-turn Show/Hide scanned %d times", delta)
	}
	app.popover.Show()
	waitForApp(t, "automatic popover scan", func() bool { return app.tray.snapshot.Peek() != nil && !app.tray.refreshing })
	if delta := r.scans.Load() - before; delta != 1 {
		t.Fatalf("reopening popover scanned %d times, want 1", delta)
	}
}

func TestAppMenuRefreshOutlivesMountVerification(t *testing.T) {
	d, r := fixture(t, "off")
	v := first(t, d)
	initial, verify := make(chan struct{}), make(chan struct{})
	reads := &appReader{reader: r, gates: map[int32]chan struct{}{1: initial, 3: verify}}
	d.reader = reads
	// The initial window scan is blocked before it reads the medium. Act
	// revalidates off and verifies rw. Only the manual scan will see ro.
	r.next = []medium{disk("off"), disk("rw"), disk("off"), disk("ro")}
	app := launchTestApp(t, d)
	waitForApp(t, "blocked initial scan", func() bool { return reads.started.Load() == 1 })
	mounted := make(chan error, 1)
	go func() {
		_, err := d.Act(t.Context(), device, v.Fingerprint, "mount", "")
		mounted <- err
	}()
	waitForApp(t, "mount verification", func() bool { return reads.started.Load() == 3 })
	var clicked bool
	mygo.RunOnMain(func() {
		for _, top := range mygo.App.Menu().Items() {
			for _, item := range top.Submenu {
				if item.Label == "刷新" && item.Accelerator == "Cmd+R" && item.Click != nil {
					item.Click(item, app.window)
					clicked = true
				}
			}
		}
	})
	if !clicked {
		t.Fatal("missing workbench refresh menu item")
	}
	waitForApp(t, "queued menu refresh", func() bool { return app.main.repeat && app.main.repeatFresh })
	close(verify)
	if err := <-mounted; err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	cached := d.recentScan
	d.mu.Unlock()
	if cached == nil || len(cached.listing.Drives) != 1 || cached.listing.Drives[0].Access != "rw" {
		t.Fatal("mount did not publish the verified listing")
	}
	// A later ordinary request must not downgrade the menu request. Record
	// the second reply itself, before any delayed mutation hint can rescan.
	var snapshot *Snapshot
	var scans int32
	app.window.Update(func() {
		app.main.refresh()
		accepted := 0
		app.main.accept = func(s Snapshot, stale bool) {
			app.main.apply(s, stale)
			accepted++
			if accepted == 2 {
				snapshot, scans = app.main.snapshot.Peek(), reads.started.Load()
			}
		}
	})
	mygo.RunOnMain(func() {})
	close(initial)
	waitForApp(t, "manual refresh completion", func() bool { return snapshot != nil && !app.main.refreshing })
	if scans != 4 || len(snapshot.Drives) != 1 || snapshot.Drives[0].Access != "ro" {
		t.Fatalf("menu refresh did not read live state: scans=%d snapshot=%+v", scans, snapshot)
	}
	if _, ok := d.takeRecentScan(); ok {
		t.Fatal("verified listing survived a manual refresh")
	}
}

func TestAppIdleTrimForcesOneGC(t *testing.T) {
	app := launchTestApp(t, newDesktop(true))
	waitForApp(t, "visible workbench", func() bool { return windowVisible(app.window) })
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	app.window.Hide()
	time.Sleep(4 * time.Second)
	waitForApp(t, "four-second idle trim", func() bool {
		runtime.ReadMemStats(&after)
		return after.NumForcedGC > before.NumForcedGC
	})
	// Give a redundant second collection time to finish as well.
	time.Sleep(150 * time.Millisecond)
	runtime.ReadMemStats(&after)
	if delta := after.NumForcedGC - before.NumForcedGC; delta != 1 {
		t.Fatalf("idle trim forced %d collections, want 1", delta)
	}
}
