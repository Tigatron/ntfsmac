//go:build darwin && arm64

package desktop

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	"github.com/egoist/mygo"
)

//go:embed assets/tray.png
var trayPNG []byte

var (
	openDirDialog     = mygo.Dialog.Open
	wakeRefreshCount  atomic.Int64
	watchRefreshCount atomic.Int64
)

func systemReader(client *xpc.Client) volume.Reader { return volume.Darwin{XPC: client} }

func Run(args []string) int {
	d := newDesktop(slices.Contains(args, "--demo"))
	if slices.Contains(args, "--inspect") {
		s := d.Refresh(context.Background())
		fmt.Println(s.report())
		if s.Fault != "" {
			return 2
		}
		return 0
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(25)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(40 << 20)
	}
	mygo.App.SetName("NTFSGo")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() { launch(d) })
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "无法启动 NTFSGo 桌面。")
		return 1
	}
	return 0
}

func windowVisible(win *mygo.Window) bool {
	return win != nil && !win.IsDestroyed() && win.IsVisible() && !win.IsMinimized()
}

// flushMainLoop drains already-queued main-loop events (such as a same-turn
// App.Quit() or posted close/hide) before admitting a directory picker. Off
// the main thread RunOnMain already lands behind the FIFO; on the main thread
// RunOnMain shortcuts, whereas Native.Call on desktop (non-mobile) posts a
// zero-side-effect barrier behind the FIFO and steps the event loop.
func flushMainLoop(ctx context.Context) {
	if !mygo.Native("").Available() {
		_ = mygo.Native("").Call(ctx, "", nil, nil)
	}
}

func launch(d *Desktop) (*mainController, *trayController) {
	ctx, cancel := context.WithCancel(context.Background())
	var quitting atomic.Bool
	updates := make(chan struct{}, 1)
	d.changed = func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	}

	// Only the main thread reads or replaces the windows, controller, saved
	// state and timer. Watchers, the picker and the timer enter via RunOnMain.
	var w, popover *mygo.Window
	var main *mainController
	var saved mainState
	var idleTrim *time.Timer
	var pickers int
	var pickOwner *mygo.Window
	var deferCloseAfterPick bool
	var deferHideAfterPick bool
	var deferMinimizeAfterPick bool
	var quitAfterPick bool
	var restoringPickParent bool
	var pickRestored chan struct{}
	closePickRestored := func() {
		restoringPickParent = false
		if pickRestored != nil {
			close(pickRestored)
			pickRestored = nil
		}
	}
	trayUI := newTrayController(ctx, d)
	allHidden := func() bool { return !windowVisible(w) && !windowVisible(popover) }
	cancelIdleTrim := func() {
		if idleTrim != nil {
			idleTrim.Stop()
			idleTrim = nil
		}
	}
	scheduleIdleTrim := func() {
		cancelIdleTrim()
		if quitting.Load() || !allHidden() {
			return
		}
		var timer *time.Timer
		timer = time.AfterFunc(4*time.Second, func() {
			var trim bool
			mygo.RunOnMain(func() {
				// Stop cannot retract a callback already queued on the main loop.
				if idleTrim == timer {
					idleTrim = nil
					trim = !quitting.Load() && allHidden()
				}
			})
			if trim && !quitting.Load() {
				debug.FreeOSMemory()
			}
		})
		idleTrim = timer
	}
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		quitting.Store(true)
		cancelIdleTrim()
		cancel()
		if e.SessionEnding {
			closePickRestored()
			return
		}
		// Keep the sheet's parent window alive until an active/in-flight picker
		// (or its async AppKit restore) unwinds, then resume quitting cleanly.
		if pickers > 0 || restoringPickParent {
			e.PreventDefault()
			quitAfterPick = true
		}
	})

	// Update also runs after content detaches. Check lifetime in the posted
	// callback, before entering any controller that needs ui.Current().
	update := func(win *mygo.Window, fn func()) {
		if win == nil || ctx.Err() != nil {
			return
		}
		win.Update(func() {
			if ctx.Err() == nil && !win.IsDestroyed() {
				fn()
			}
		})
	}
	updateVisible := func(win *mygo.Window, fn func()) {
		if windowVisible(win) {
			update(win, func() {
				// The window may have hidden while Update was queued.
				if windowVisible(win) {
					fn()
				}
			})
		}
	}
	refreshVisible := func(fresh bool) {
		mygo.RunOnMain(func() {
			refresh := func(win *mygo.Window, ui *nativeWindow) {
				if fresh {
					updateVisible(win, ui.refreshFresh)
				} else {
					updateVisible(win, ui.refresh)
				}
			}
			if main != nil {
				refresh(w, &main.nativeWindow)
			}
			refresh(popover, &trayUI.nativeWindow)
		})
	}
	finishDeferredPick := func(target *mygo.Window) {
		if quitAfterPick {
			quitAfterPick = false
			deferCloseAfterPick = false
			deferHideAfterPick = false
			deferMinimizeAfterPick = false
			mygo.App.Quit()
			return
		}
		if w == target && target != nil && !target.IsDestroyed() && !quitting.Load() {
			if deferCloseAfterPick && main != nil {
				deferCloseAfterPick = false
				deferHideAfterPick = false
				deferMinimizeAfterPick = false
				update(target, main.closeWindow)
				return
			}
			if deferHideAfterPick {
				deferHideAfterPick = false
				deferMinimizeAfterPick = false
				target.Hide()
				return
			}
			if deferMinimizeAfterPick {
				deferMinimizeAfterPick = false
				target.Minimize()
				return
			}
		}
		deferCloseAfterPick = false
		deferHideAfterPick = false
		deferMinimizeAfterPick = false
	}
	trayUI.refreshBoth = refreshVisible
	ensureMain := func() (*mygo.Window, *mainController) {
		cancelIdleTrim()
		if w != nil && !w.IsDestroyed() {
			return w, main
		}
		c := newMainController(ctx, d)
		c.restoreState(saved)
		saved = mainState{}
		target := mygo.NewWindow(mygo.WindowOptions{
			Title: "NTFSGo", Width: mainWidth, Height: mainHeight, MinWidth: mainMinWidth, MinHeight: mainMinHeight,
			TitleBarStyle: mygo.TitleBarHiddenInset, TrafficLightPosition: &mygo.Point{X: 20, Y: 20},
			Transparent: true, Vibrancy: mygo.VibrancySidebar, StateKey: identity.BundleID + ".main",
			ConsumeActivationClick: true, Content: c.View(),
		})
		w, main = target, c
		c.refreshBoth = refreshVisible
		c.visible = func() bool { return windowVisible(target) }
		// Darwin falls back to an application-modal panel if the sheet's
		// parent is hidden or destroyed before the dialog reaches AppKit.
		deferClose := func() bool {
			if pickOwner == target && pickers > 0 {
				deferCloseAfterPick = true
				return true
			}
			return false
		}
		c.hide = func() {
			if !deferClose() {
				target.Hide()
			}
		}
		c.destroy = func() {
			// Once ready, WhenReady posts to the main loop. Destroy detaches
			// content synchronously, so it must run outside the UI handler.
			mygo.App.WhenReady(func() {
				if w != target || quitting.Load() || deferClose() || !c.hidden {
					return
				}
				if c.pending.Peek() != "" {
					update(target, c.closeWindow)
					return
				}
				saved = c.saveState()
				target.Destroy()
			})
		}
		// Resolve the controller at event time. A retained native window
		// handle must not keep its controller alive after OnClosed.
		target.OnClose(func(e *mygo.CloseEvent) {
			if w != target {
				return
			}
			// Keep an active or queued picker's parent window alive even if
			// d.quit() already flipped quitting=true before App.Quit drained.
			if (pickOwner == target && pickers > 0) || restoringPickParent {
				e.PreventDefault()
				if quitting.Load() {
					quitAfterPick = true
				} else {
					deferCloseAfterPick = true
				}
				return
			}
			if !quitting.Load() {
				e.PreventDefault()
				update(target, main.closeWindow)
			}
		})
		target.OnClosed(func() {
			if w == target {
				w, main = nil, nil
				deferCloseAfterPick = false
				deferHideAfterPick = false
				deferMinimizeAfterPick = false
				closePickRestored()
			}
			scheduleIdleTrim()
		})
		target.OnHide(func() {
			if w != target {
				return
			}
			if pickOwner == target && pickers > 0 && !target.IsDestroyed() {
				if !quitting.Load() {
					deferHideAfterPick = true
				}
				target.Show()
				return
			}
			update(target, main.conceal)
			scheduleIdleTrim()
		})
		target.OnMinimize(func() {
			if w != target {
				return
			}
			if pickOwner == target && pickers > 0 && !target.IsDestroyed() {
				if !quitting.Load() {
					deferMinimizeAfterPick = true
				}
				if !restoringPickParent {
					restoringPickParent = true
					if pickRestored == nil {
						pickRestored = make(chan struct{})
					}
					target.Restore()
				}
				return
			}
			update(target, main.conceal)
			scheduleIdleTrim()
		})
		wake := func() {
			cancelIdleTrim()
			// Restoring visibility while a picker owns target is only a guard
			// against direct native Hide/Minimize; don't rescan or clear closeAfterPick.
			if (pickOwner == target && pickers > 0) || restoringPickParent {
				return
			}
			update(target, func() {
				if w == target && windowVisible(target) {
					wakeRefreshCount.Add(1)
					main.reopen()
					main.refresh()
				}
			})
		}
		target.OnShow(wake)
		target.OnRestore(func() {
			if w != target {
				return
			}
			if restoringPickParent {
				closePickRestored()
				if pickers == 0 {
					if !target.IsDestroyed() {
						target.SetMinimizable(true)
					}
					runDeferred := func() {
						if w == target && pickers == 0 && !restoringPickParent {
							finishDeferredPick(target)
						}
					}
					if deferMinimizeAfterPick && !quitAfterPick && !deferCloseAfterPick && !deferHideAfterPick {
						// Give AppKit a fresh run-loop pass after windowDidDeminiaturize:
						// before invoking miniaturize:, otherwise WindowServer may drop it.
						time.AfterFunc(40*time.Millisecond, func() { mygo.RunOnMain(runDeferred) })
					} else {
						mygo.App.WhenReady(runDeferred)
					}
				}
				return
			}
			wake()
		})
		return target, c
	}
	if !d.pinned {
		d.copyText = mygo.Clipboard.WriteText
		d.open = func(ctx context.Context, target string) error {
			return exec.CommandContext(ctx, "/usr/bin/open", "--", target).Run()
		}
		d.pickDir = func(reqCtx context.Context) ([]string, error) {
			canceled := func() bool { return quitting.Load() || ctx.Err() != nil || reqCtx.Err() != nil }
			if canceled() {
				return nil, context.Canceled
			}
			flushMainLoop(reqCtx)
			if canceled() {
				return nil, context.Canceled
			}
			var parent *mygo.Window
			mygo.RunOnMain(func() {
				if !canceled() && !restoringPickParent && windowVisible(w) {
					parent, pickOwner = w, w
					pickers++
					if pickers == 1 {
						parent.SetMinimizable(false)
					}
				}
			})
			if parent == nil {
				return nil, context.Canceled
			}
			defer mygo.RunOnMain(func() {
				pickers--
				if pickers == 0 {
					pickOwner = nil
					if !parent.IsDestroyed() {
						parent.SetMinimizable(true)
					}
					// If AppKit is still finishing an async deminiaturize: triggered while
					// this picker owned parent, defer final actions until OnRestore arrives.
					if restoringPickParent {
						return
					}
					finishDeferredPick(parent)
				}
			})
			waitParentReady := func() bool {
				deadline := time.Now().Add(3 * time.Second)
				for {
					if canceled() {
						return false
					}
					var ready bool
					var waitCh chan struct{}
					mygo.RunOnMain(func() {
						if canceled() || w != parent || parent.IsDestroyed() {
							return
						}
						if !restoringPickParent && windowVisible(parent) {
							ready = true
							return
						}
						if !restoringPickParent && parent.IsMinimized() {
							if !quitting.Load() {
								deferMinimizeAfterPick = true
							}
							restoringPickParent = true
							if pickRestored == nil {
								pickRestored = make(chan struct{})
							}
							parent.Restore()
							if !restoringPickParent && windowVisible(parent) {
								ready = true
								return
							}
						} else if !restoringPickParent && !parent.IsVisible() {
							if !quitting.Load() {
								deferHideAfterPick = true
							}
							parent.Show()
							if windowVisible(parent) {
								ready = true
								return
							}
						}
						waitCh = pickRestored
					})
					if ready {
						return true
					}
					if waitCh == nil || !time.Now().Before(deadline) {
						return false
					}
					select {
					case <-waitCh:
						continue
					case <-ctx.Done():
						return false
					case <-reqCtx.Done():
						return false
					default:
					}
					flushMainLoop(reqCtx)
					select {
					case <-waitCh:
					case <-ctx.Done():
						return false
					case <-reqCtx.Done():
						return false
					case <-time.After(15 * time.Millisecond):
					}
				}
			}
			if !waitParentReady() {
				return nil, context.Canceled
			}
			paths, err := openDirDialog(mygo.OpenDialogOptions{Parent: parent, Directory: true, Title: "选择本机目录", ButtonLabel: "只读预检"})
			if canceled() {
				return nil, context.Canceled
			}
			return paths, err
		}
	}
	d.quit = func() {
		quitting.Store(true)
		cancel()
		mygo.App.Quit()
	}
	d.hideTray = func() {
		if popover != nil {
			popover.Hide()
		}
	}
	openMain := func(tab, device string) {
		if quitting.Load() {
			return
		}
		deferCloseAfterPick = false
		deferHideAfterPick = false
		deferMinimizeAfterPick = false
		if pickers == 0 {
			closePickRestored()
		}
		d.hideTray()
		// Show or Restore supplies the refresh when bringing a window back.
		alreadyVisible := windowVisible(w)
		target, c := ensureMain()
		// Cancel a posted Destroy now, and a preceding queued OnClose in FIFO order.
		c.reopen()
		update(target, func() {
			c.reopen()
			if target.IsMinimized() {
				target.Restore()
			}
			c.Navigate(tab, device)
			target.Show()
			mygo.App.Focus()
			target.Focus()
			if alreadyVisible {
				c.refresh()
			}
		})
	}
	d.showMain = openMain
	item := func(label, key, tab string) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: key, Click: func(*mygo.MenuItem, *mygo.Window) { openMain(tab, "") }}
	}
	refreshItem := func(key string) *mygo.MenuItem {
		return &mygo.MenuItem{Label: "刷新", Accelerator: key, Click: func(*mygo.MenuItem, *mygo.Window) {
			refreshVisible(true)
		}}
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: "NTFSGo", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout}, item("设置…", "Cmd+,", "settings"), mygo.Separator(),
			{Role: mygo.RoleHide}, {Role: mygo.RoleHideOthers}, {Role: mygo.RoleUnhide}, mygo.Separator(),
			{Role: mygo.RoleQuit, Label: "退出 NTFSGo", Accelerator: "Cmd+Q"},
		}},
		{Label: "显示", Submenu: []*mygo.MenuItem{
			item("磁盘", "Cmd+1", "drives"), item("文件名预检", "Cmd+2", "preflight"), item("系统与诊断", "Cmd+3", "system"),
			mygo.Separator(), refreshItem("Cmd+R"), {Role: mygo.RoleClose, Label: "关闭窗口", Accelerator: "Cmd+W"},
		}},
		{Role: mygo.RoleEditMenu}, {Role: mygo.RoleWindowMenu},
	}))
	ensureMain()
	tray, err := mygo.NewTray(mygo.TrayOptions{ID: identity.BundleID + ".tray", Icon: trayPNG, IconIsTemplate: true, ToolTip: "NTFSGo"})
	if err == nil && tray != nil {
		popover = mygo.NewFlyout(mygo.FlyoutOptions{Tray: tray, Popover: true, Placement: mygo.PlacementBottom,
			Width: trayWidth, Height: trayHeight, Focusable: true, Hidden: true, Content: trayUI.View()})
		trayUI.visible = func() bool { return windowVisible(popover) }
		popover.OnClose(func(e *mygo.CloseEvent) {
			if !quitting.Load() {
				e.PreventDefault()
				popover.Hide()
			}
		})
		popover.OnHide(func() {
			update(popover, trayUI.dismiss)
			scheduleIdleTrim()
		})
		popover.OnShow(func() {
			cancelIdleTrim()
			updateVisible(popover, func() { trayUI.dismiss(); trayUI.refresh() })
		})
		tray.OnClick(func() {
			if popover.IsVisible() {
				popover.Hide()
				return
			}
			popover.Show()
		})
		menu := mygo.NewMenu([]*mygo.MenuItem{item("打开主工作台", "", "drives"), item("设置…", "", "settings"),
			refreshItem(""), mygo.Separator(), {Role: mygo.RoleQuit, Label: "退出 NTFSGo"}})
		tray.OnRightClick(func() { popover.Hide(); menu.Popup(nil) })
	} else {
		fmt.Fprintln(os.Stderr, "无法显示菜单栏图标。")
	}
	mygo.App.OnActivate(func(visible bool) {
		if !visible {
			openMain("refresh", "")
		}
	})
	go d.watch(ctx, updates, func(bool) {
		watchRefreshCount.Add(1)
		refreshVisible(false)
	})
	return main, trayUI
}
