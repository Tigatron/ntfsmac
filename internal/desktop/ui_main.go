//go:build darwin && arm64

package desktop

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/Tigatron/ntfsgo/internal/config"
	"github.com/Tigatron/ntfsgo/internal/ops"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	mainWidth     = 960
	mainHeight    = 640
	mainMinWidth  = 740
	mainMinHeight = 500
)

type mainPage struct {
	id, label, title, icon, shortcut string
	key                              ui.Key
}

var mainPages = []mainPage{
	{"drives", "磁盘", "磁盘详情", "drive", "⌘1", ui.Key1},
	{"preflight", "文件名预检", "文件名与目录预检", "file", "⌘2", ui.Key2},
	{"system", "系统与诊断", "系统与诊断", "pulse", "⌘3", ui.Key3},
	{"settings", "设置", "设置", "settings", "⌘,", ui.KeyComma},
}

// Each window owns its own queue and signals. Only immutable arguments and
// Desktop cross the worker boundary. A request during a scan guarantees one
// trailing scan, including when a mutation finishes before the first reply.
type nativeWindow struct {
	ctx                  context.Context
	d                    *Desktop
	snapshot             *ui.Signal[*Snapshot]
	toast                *ui.Signal[toastMessage]
	cancelToast          func()
	refreshing, disposed bool
	repeat, repeatFresh  bool
	commitGen            uint64 // UI thread only. Counts successful settings saves.
	accept               func(snap Snapshot, staleCommit bool)
	visible              func() bool
	refreshBoth          func(fresh bool)
}

func newNativeWindow(ctx context.Context, d *Desktop) nativeWindow {
	return nativeWindow{ctx: ctx, d: d, snapshot: ui.NewSignal[*Snapshot](nil), toast: ui.NewSignal(toastMessage{})}
}

// Manual requests share the menu refresh path when both windows are attached.
func (w *nativeWindow) rescan() {
	if w.refreshBoth != nil {
		w.refreshBoth(true)
		return
	}
	w.refreshFresh()
}

func (w *nativeWindow) refresh()      { w.scheduleRefresh(false) }
func (w *nativeWindow) refreshFresh() { w.scheduleRefresh(true) }

func (w *nativeWindow) scheduleRefresh(fresh bool) {
	if w.disposed || w.ctx.Err() != nil || (w.visible != nil && !w.visible()) {
		w.repeat, w.repeatFresh = false, false
		return
	}
	if w.refreshing {
		w.repeat = true
		// A later watch notification must preserve a queued manual scan.
		w.repeatFresh = w.repeatFresh || fresh
		return
	}
	w.refreshing = true
	startedGen := w.commitGen
	window := ui.Current()
	go func() {
		var snap Snapshot
		if fresh {
			snap = w.d.RefreshFresh(w.ctx)
		} else {
			snap = w.d.Refresh(w.ctx)
		}
		window.Post(func() {
			w.refreshing = false
			if w.disposed || w.ctx.Err() != nil {
				w.repeat, w.repeatFresh = false, false
				return
			}
			w.accept(snap, startedGen != w.commitGen)
			if w.repeat {
				nextFresh := w.repeatFresh
				w.repeat, w.repeatFresh = false, false
				w.scheduleRefresh(nextFresh)
			}
		})
	}()
}

func (w *nativeWindow) clearToast() {
	if w.cancelToast != nil {
		w.cancelToast()
		w.cancelToast = nil
	}
	w.toast.Set(toastMessage{})
}

func (w *nativeWindow) notify(text string, failed bool) {
	if text == "" || w.disposed {
		return
	}
	w.clearToast()
	w.toast.Set(toastMessage{text, failed})
	window := ui.Current()
	window.Announce(text)
	duration := 2300 * time.Millisecond
	if failed {
		duration = 5200 * time.Millisecond
	}
	w.cancelToast = window.After(duration, w.clearToast)
}

// Keep only data that is independent of the window's UI context.
type mainState struct {
	snapshot  *Snapshot
	commitGen uint64
	page      mainPage
	selected  string
	folded    bool
	panel     int
}

type mainController struct {
	nativeWindow
	page       *ui.Signal[mainPage]
	selected   *ui.Signal[string]
	target     string // explicit tray target, even while absent from a scan
	folded     *ui.Signal[bool]
	panel      *ui.Signal[int]
	body, side *ui.ScrollState
	reveal     string
	pending    *ui.Signal[string]
	notice     *ui.Signal[*ops.Record]
	motions    map[string]*loaderMotion
	popup      *ui.Signal[bool]
	dialog     *ui.Signal[bool]
	sheet      mainDialog
	names      preflightState

	hide, destroy         func()
	hidden, destroyOnIdle bool
}

func newMainController(ctx context.Context, d *Desktop) *mainController {
	c := &mainController{nativeWindow: newNativeWindow(ctx, d), page: ui.NewSignal(mainPages[0]), selected: ui.NewSignal(""),
		folded: ui.NewSignal(false), panel: ui.NewSignal(0), body: ui.NewScrollState(), side: ui.NewScrollState(),
		pending: ui.NewSignal(""), notice: ui.NewSignal[*ops.Record](nil), dialog: ui.NewSignal(false), names: newPreflightState()}
	c.accept = c.apply
	return c
}

func (c *mainController) saveState() mainState {
	return mainState{
		snapshot: c.snapshot.Peek(), commitGen: c.commitGen, page: c.page.Peek(),
		selected: c.selected.Peek(), folded: c.folded.Peek(), panel: c.panel.Peek(),
	}
}

func (c *mainController) restoreState(st mainState) {
	if st.page.id != "" {
		c.page.Set(st.page)
	}
	c.selected.Set(st.selected)
	c.folded.Set(st.folded)
	c.panel.Set(st.panel)
	c.commitGen = st.commitGen
	if st.snapshot != nil {
		c.syncMotions(st.snapshot)
		c.snapshot.Set(st.snapshot)
	}
}

func (c *mainController) View() *ui.Content { return ui.View(c.render) }

func driveByID(snap *Snapshot, id string) *DriveView {
	if snap != nil {
		for i := range snap.Drives {
			if snap.Drives[i].ID == id {
				return &snap.Drives[i]
			}
		}
	}
	return nil
}

func (c *mainController) commitSetting(update func(*Snapshot)) {
	c.commitGen++
	if prev := c.snapshot.Peek(); prev != nil {
		next := *prev
		update(&next)
		c.snapshot.Set(&next)
	}
}

func (c *mainController) commitConfig(cfg config.Config) {
	c.commitSetting(func(next *Snapshot) { next.Config = cfg })
}

func (c *mainController) commitDSStore(disabled bool) {
	c.commitSetting(func(next *Snapshot) { next.DSStoreNetworkDisabled = disabled })
}

func (c *mainController) apply(snap Snapshot, staleCommit bool) {
	if c.disposed || c.ctx.Err() != nil {
		return
	}
	prev := c.snapshot.Peek()
	if staleCommit && prev != nil {
		// The save queued a trailing scan. Keep its settings until that scan returns.
		snap.Config = prev.Config
		snap.DSStoreNetworkDisabled = prev.DSStoreNetworkDisabled
	}
	current := driveByID(&snap, c.selected.Peek())
	if c.dialog.Peek() && c.sheet.action != "" && (current == nil || current.ID != c.sheet.drive.ID || current.Fingerprint != c.sheet.drive.Fingerprint || current.Format != "BitLocker" || !slices.Contains(current.Actions, c.sheet.action)) {
		c.closeDialog()
	}
	if c.target != "" {
		if current != nil && driveByID(prev, c.target) == nil {
			c.reveal = c.target
		}
	} else if current == nil {
		id := ""
		if len(snap.Drives) > 0 {
			id = snap.Drives[0].ID
		}
		c.selected.Set(id)
	}
	c.syncMotions(&snap)
	c.snapshot.Set(&snap)
}

func (c *mainController) syncMotions(snap *Snapshot) {
	motions := make(map[string]*loaderMotion)
	keep := func(id string) {
		m := c.motions[id]
		if m == nil {
			m = &loaderMotion{}
		}
		motions[id] = m
	}
	for _, op := range snap.Ops {
		keep(op.OpID)
	}
	for _, v := range snap.Drives {
		if v.ActiveOp != nil {
			keep(v.ActiveOp.OpID)
		}
	}
	c.motions = motions
}

// Navigate receives validated tray and menu requests. Local navigation cannot
// change a dialog's target. A new tray drive always retires the old credential.
func (c *mainController) Navigate(tab, device string) {
	if c.disposed || c.ctx.Err() != nil {
		return
	}
	if tab == "drives" && device != "" {
		c.closeDialog()
		c.folded.Set(false)
		c.target, c.reveal = device, device
	}
	c.navigate(tab, device)
}

func (c *mainController) navigate(tab, device string) {
	if c.dialog.Peek() {
		return
	}
	for _, page := range mainPages {
		if page.id != tab {
			continue
		}
		c.dismiss()
		if device != "" {
			c.selected.Set(device)
		}
		if tab != "drives" || c.selected.Peek() != c.target {
			c.target, c.reveal = "", ""
			if snap := c.snapshot.Peek(); snap != nil && len(snap.Drives) > 0 && driveByID(snap, c.selected.Peek()) == nil {
				c.selected.Set(snap.Drives[0].ID)
			}
		}
		c.page.Set(page)
		c.body.ScrollTo(0, 0)
		return
	}
}

func (c *mainController) dismiss() {
	if c.popup != nil {
		c.popup.Set(false)
		c.popup = nil
	}
}

func (c *mainController) toggle(open *ui.Signal[bool]) {
	wasOpen := open.Peek()
	c.dismiss()
	if !wasOpen {
		c.popup = open
		open.Set(true)
	}
}

func (c *mainController) conceal() {
	c.hidden = true
	c.dismiss()
	c.closeDialog()
	c.clearToast()
}

func (c *mainController) reopen() {
	c.destroyOnIdle = false
	c.names.closeAfterPick = false
	c.hidden = false
}

func (c *mainController) closeWindow() {
	// Cmd+W can arrive before the worker has acquired its native parent.
	if c.names.scanning.Peek() == "picker" {
		c.names.closeAfterPick = true
		return
	}
	c.conceal()
	if c.pending.Peek() != "" {
		// Keep the context alive until the mutation commits or rolls back.
		c.destroyOnIdle = true
	} else if c.destroy != nil {
		c.destroy()
		return
	}
	if c.hide != nil {
		c.hide()
	}
}

func (c *mainController) notify(text string, failed bool) {
	if c.hidden {
		return
	}
	c.nativeWindow.notify(text, failed)
}

func (c *mainController) working(name string) func() bool {
	return func() bool { return c.pending.Get() == name }
}

// Return the completion separately so all navigation, notifications and
// dialog changes happen in the requesting window's UI context.
func (c *mainController) run(name string, work func() (ActionResult, error)) {
	c.perform(name, func() func() {
		r, err := work()
		return func() { c.notifyResult(r.Message, err) }
	})
}

func (c *mainController) notifyResult(message string, err error) {
	if err != nil {
		c.notify(err.Error(), true)
	} else {
		c.notify(message, false)
	}
}

func (c *mainController) perform(name string, work func() func()) {
	if c.disposed || c.ctx.Err() != nil {
		return
	}
	if c.pending.Peek() != "" {
		c.notify(busy.Error(), true)
		return
	}
	c.pending.Set(name)
	window := ui.Current()
	go func() {
		finish := work()
		window.Post(func() {
			if c.disposed || c.ctx.Err() != nil {
				return
			}
			c.pending.Set("")
			// An unchanged snapshot won't rebuild controls that need a rollback.
			finish()
			if c.destroyOnIdle && c.hidden && c.destroy != nil {
				c.destroyOnIdle = false
				c.destroy()
				return
			}
			c.refresh()
		})
	}()
}

func (c *mainController) copy(text string) {
	// Reports and verified mount paths can arrive after the window hides.
	if c.hidden {
		return
	}
	c.notifyResult(c.d.CopyText(c.ctx, text))
}

func (c *mainController) windowShortcuts() {
	ui.Shortcut(ui.Cmd, ui.KeyW, c.closeWindow)
	ui.Shortcut(ui.Cmd, ui.KeyQ, func() { c.d.QuitApp(c.ctx) })
	ui.Shortcut(ui.Cmd, ui.KeyR, c.rescan)
}

func (c *mainController) render() {
	window := ui.Current()
	ui.Watch(window.WindowHidden().Get, func(hidden, _ bool) {
		if hidden {
			c.conceal()
		} else {
			// A momentary Hide/Show bounce while protecting an active picker
			// must not clear a pending Cmd+W closeAfterPick request.
			c.destroyOnIdle = false
			c.hidden = false
		}
	})
	ui.Watch(window.WindowActive().Get, func(active, _ bool) {
		if !active {
			c.dismiss()
		}
	})
	ui.Watch(window.Size().Get, func(_, _ ui.Size) { c.dismiss() })
	ui.Watch(c.dialog.Get, func(open, _ bool) {
		if !open {
			c.clearDialog()
		}
	})
	ui.Watch(c.snapshot.Get, func(snap, _ *Snapshot) {
		if snap == nil {
			return
		}
		op, remaining := cliNotice(snap.Ops, time.Now())
		c.notice.Set(op)
		if remaining > 0 {
			ui.OnCleanup(window.After(remaining, func() { c.notice.Set(nil) }))
		}
	})
	ui.OnCleanup(func() { c.disposed = true; c.conceal(); c.names.stop() })
	c.windowShortcuts()
	ui.Shortcut(0, ui.KeyEscape, c.dismiss)
	for _, page := range mainPages {
		ui.Shortcut(ui.Cmd, page.key, func() { c.navigate(page.id, "") })
	}
	nativeRoot(func(t *nativeTokens) {
		ui.DynamicOn(func() [2]bool { size := window.Size().Get(); return [2]bool{size.Width <= 890, size.Height <= 570} }, func(compact [2]bool) {
			c.shell(t, compact[0], compact[1])
		})
		nativeToast(t, c.toast, 66)
		c.modal(t)
	})
}

func (c *mainController) shell(t *nativeTokens, narrow, short bool) {
	side, pad, vertical := float32(240), float32(28), float32(20)
	if narrow {
		side, pad, vertical = 202, 18, 16
	}
	ui.Show(func() bool { return !c.folded.Get() }, func() { c.sidebar(t, side, narrow, short) })
	ui.Column().Style(s.Position(s.Absolute), s.Top(8), s.Right(8), s.Bottom(8), s.Left(func() float32 {
		if c.folded.Get() {
			return 8
		}
		return side
	}),
		s.Background(t.card), s.BorderWidth(1), s.BorderColor(t.cardEdge), s.Radius(rCard), s.Overflow(s.Clip)).Children(func() {
		c.topbar(t, narrow)
		ui.DynamicOn(func() string {
			if snap := c.snapshot.Get(); snap != nil {
				return snap.Fault
			}
			return ""
		}, func(fault string) {
			if fault != "" {
				cautionStrip(t, fault).Style(s.Margin(10, 16, 0))
			}
		})
		body := ui.ScrollView().TrackScroll(c.body).Scrollbars(false).Style(s.Grow(1), s.Height(0), s.Padding(vertical, pad))
		viewport := body.Size()
		body.Children(func() {
			// Scroll content is otherwise measured with unbounded height. Fill
			// the available space while still letting short windows scroll.
			ui.Column().Style(s.MinHeight(func() float32 { return max(0, viewport.Get().Height-2*vertical) }), s.NoShrink(true)).Children(func() {
				ui.Show(func() bool { return c.snapshot.Get() != nil }, func() {
					ui.DynamicOn(c.page.Get, func(page mainPage) {
						switch page.id {
						case "drives":
							c.drives(t, narrow, short)
						case "preflight":
							c.preflight(t, narrow)
						case "settings":
							c.settings(t, narrow)
						case "system":
							c.system(t, narrow)
						}
					})
				}, func() {
					ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() { nativeLoader(t, &loaderMotion{}, "probing", 34) })
				})
			})
		})
	})
	ui.ButtonBase().Label("折叠或展开侧边栏").Tooltip("折叠或展开侧边栏").Expanded(func() bool { return !c.folded.Get() }).OnClick(func() {
		c.dismiss()
		c.folded.Set(!c.folded.Peek())
	}).Style(s.Position(s.Absolute), s.Top(12), s.Left(func() float32 {
		if c.folded.Get() {
			return 86
		}
		if narrow {
			return 162
		}
		return 196
	}),
		s.Size(32, 36), s.Radius(rControl), s.Hover(s.Background(t.hover)), s.TextColor(t.ink2)).Children(func() { nativeIcon("panel", 15, t.ink2) })
	ui.Dynamic(func() {
		if op := c.notice.Get(); op != nil && c.page.Get().id == "drives" {
			c.progress(t, *op)
		}
	})
}

func sideRow(t *nativeTokens, title string, active bool, click func()) ui.Element {
	row := ui.ButtonBase().Label(title).AccessSelected(active).OnClick(click).Style(s.NoShrink(true), s.Justify(s.Start), s.PaddingX(8), s.Align(s.Center), s.Radius(rControl), s.Hover(s.Background(t.hover)), t.motion(140, easeOut))
	if active {
		row.Style(s.Background(t.activeRow), t.activeShadow, s.Hover(s.Background(t.activeRow)))
	}
	return row
}

func (c *mainController) sidebar(t *nativeTokens, width float32, narrow, short bool) {
	pad, gap := 12, 2
	if narrow {
		pad = 8
	}
	if short {
		gap = 0
	}
	ui.Column().Style(s.Width(width), s.Height(s.Fill), s.Padding(12, float32(pad)), s.Gap(8)).Children(func() {
		ui.Row().DragWindow().Style(s.Height(36), s.PaddingLeft(80), s.Align(s.Center), s.NoShrink(true)).Children(func() { nativeLabel("ntfsgo", 15, s.Semibold, t.ink, -.3) })
		ui.ScrollView().TrackScroll(c.side).Scrollbars(false).Style(s.Height(0), s.Grow(1), s.Padding(2)).Children(func() {
			ui.Row().Style(s.Height(32), s.NoShrink(true), s.Align(s.Center), s.PaddingX(8)).Children(func() {
				nativeLabel("外置磁盘", 12, s.Medium, t.ink3, 0)
				ui.Spacer()
				ui.Dynamic(func() {
					if snap := c.snapshot.Get(); snap != nil {
						ui.Row().Style(s.Height(20), s.MinWidth(20), s.PaddingX(6), s.Justify(s.Center), s.Align(s.Center), s.Background(t.fillStrong), s.Radius(rChip)).Children(func() { nativeLabel(fmt.Sprint(len(snap.Drives)), 11, s.Semibold, t.ink2, 0) })
					}
				})
			})
			ui.Column().Style(s.Gap(2), s.NoShrink(true)).Children(func() {
				ui.For(func() []DriveView {
					if snap := c.snapshot.Get(); snap != nil {
						return snap.Drives
					}
					return nil
				}, func(d DriveView) string { return d.ID }, func(d DriveView) {
					ui.DynamicOn(func() bool { return c.page.Get().id == "drives" && c.selected.Get() == d.ID }, func(active bool) {
						c.sideDrive(t, d, active)
					})
				})
				ui.Show(func() bool { snap := c.snapshot.Get(); return snap != nil && len(snap.Drives) == 0 }, func() { nativeLabel("等待接入外置盘", 12, s.Regular, t.ink3, 0).Style(s.Margin(9, 8)) })
			})
		})
		ui.Column().Style(s.NoShrink(true), s.PaddingTop(8), s.Gap(gap)).Children(func() {
			for _, page := range mainPages {
				ui.DynamicOn(func() bool { return c.page.Get() == page }, func(active bool) {
					ink := t.ink2
					if active {
						ink = t.ink
					}
					sideRow(t, page.label, active, func() { c.navigate(page.id, "") }).Style(s.Height(36), s.Gap(9)).Children(func() {
						nativeIcon(page.icon, 15, ink)
						nativeLabel(page.label, 13, s.Medium, ink, 0)
						ui.Spacer()
						nativeLabel(page.shortcut, 11, s.Regular, t.ink3, 0)
					})
				})
			}
		})
	})
}

func (c *mainController) sideDrive(t *nativeTokens, d DriveView, active bool) {
	ink := t.ink2
	if active {
		ink = t.ink
	}
	label := driveTitle(d)
	status, _ := driveStatus(t, d)
	op := d.ActiveOp
	live := op != nil && !op.Finished()
	row := sideRow(t, label, active, func() { c.navigate("drives", d.ID) }).Description(d.Format+" · "+status).Style(s.Height(51.75), s.Gap(10))
	row.Children(func() {
		if live {
			nativeLoader(t, c.motions[op.OpID], op.Phase, 30)
		} else {
			nativeDriveIcon(d.Access, 28)
		}
		ui.Column().Style(s.Width(0), s.Grow(1), s.Gap(1)).Children(func() {
			ui.Row().Style(s.Height(19.5), s.Align(s.Center), s.Gap(6)).Children(func() {
				nativeLabel(label, 13, s.Medium, ink, 0).TooltipTruncated()
				if live {
					nativeBadge(opSource(op.Source), t.accent, t.accentSoft)
				}
			})
			ui.Row().Style(s.Height(17.25), s.Align(s.Center)).Children(func() {
				nativeLabel(d.Format+" · "+status, fontDetail, s.Regular, t.ink2, 0).Style(s.Grow(1)).TooltipTruncated()
			})
		})
	})
	if active {
		ui.AfterFrame(func() {
			if c.reveal == d.ID {
				c.reveal = ""
				row.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
	}
}

func quietStatus(t *nativeTokens, text string, ink s.Color) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() { nativeDot(ink); nativeLabel(text, 12, s.Regular, t.ink2, 0) })
}

func (c *mainController) topbar(t *nativeTokens, narrow bool) {
	ui.Row().DragWindow().Style(s.NoShrink(true), s.Height(48), s.PaddingRight(20), s.PaddingLeft(func() float32 {
		if c.folded.Get() {
			return 126
		}
		return 24
	}), s.Gap(10), s.Align(s.Center), s.BorderWidth(0, 0, 1), s.BorderColor(t.lineStrong)).Children(func() {
		ui.Dynamic(func() {
			page := c.page.Get()
			title := page.title
			if page.id == "drives" && driveByID(c.snapshot.Get(), c.selected.Get()) == nil {
				title = "外置磁盘"
			}
			nativeLabel(title, 13.5, s.Semibold, t.ink, 0)
		})
		ui.Spacer()
		ui.Dynamic(func() {
			snap := c.snapshot.Get()
			if snap == nil {
				return
			}
			syncing := slices.ContainsFunc(snap.Ops, func(op ops.Record) bool { return op.Source == "cli" && !op.Finished() })
			if snap.Demo {
				label := "模拟 CLI"
				if syncing {
					label = "停止模拟"
				}
				nativeButton(t, label, buttonOptions{kind: tertiary, small: true, icon: "terminal", busy: c.working("sync")}, func() {
					c.run("sync", func() (ActionResult, error) { _, err := c.d.DemoSync(c.ctx, !syncing); return ActionResult{}, err })
				})
				if snap.Pinned {
					nativeLabel("演示", 12, s.Regular, t.ink3, 0)
				} else {
					nativeButton(t, "退出演示", buttonOptions{kind: ghost, small: true}, func() { c.demo(false) })
				}
			}
			if !narrow || !snap.Demo {
				ui.Dynamic(func() {
					label, ink := shimLabel(snap), t.ink2
					switch {
					case c.pending.Get() != "":
						label, ink = "正在处理…", t.accent
					case syncing:
						label, ink = "CLI 同步中", t.accent
					case snap.ShimStatus.State == "managed":
						ink = t.ok
					}
					quietStatus(t, label, ink)
				})
			}
			if !narrow {
				nativeLabel(time.UnixMilli(snap.Updated).Format("15:04:05"), 12, s.Regular, t.ink3, 0).Style(s.Y(.5))
			}
		})
		nativeButton(t, "重新扫描", buttonOptions{kind: ghost, small: true, iconOnly: true, icon: "refresh"}, c.rescan)
	})
}

func phaseLabel(phase string) string {
	label := map[string]string{"probing": "探测设备", "booting_vm": "启动 microVM", "mounting_nfs": "挂载 NFS", "securing": "核验网络隔离", "unmounting": "安全卸载", "done": "完成", "failed": "失败"}[phase]
	if label == "" {
		return "正在处理…"
	}
	return label
}

func opSource(source string) string {
	if source == "cli" {
		return "CLI"
	}
	return "工作台"
}

func cliNotice(records []ops.Record, now time.Time) (*ops.Record, time.Duration) {
	var best *ops.Record
	var latest time.Time
	for i := range records {
		op := &records[i]
		if op.Source != "cli" {
			continue
		}
		updated, _ := time.Parse(time.RFC3339Nano, op.UpdatedAt)
		if best == nil || (best.Finished() && !op.Finished()) || (best.Finished() == op.Finished() && updated.After(latest)) {
			best, latest = op, updated
		}
	}
	if best == nil || !best.Finished() {
		return best, 0
	}
	remaining := min(5*time.Second, latest.Add(5*time.Second).Sub(now))
	if remaining <= 0 {
		return nil, 0
	}
	return best, remaining
}

func (c *mainController) progress(t *nativeTokens, op ops.Record) {
	action := "读写挂载"
	if op.Action == "unmount" {
		action = "卸载"
	} else if op.Mode == "read-only" {
		action = "只读挂载"
	}
	line := phaseLabel(op.Phase)
	if op.PID != nil {
		line += fmt.Sprintf(" · PID %d", *op.PID)
	}
	ui.Row().IgnoreInput(true).Style(s.Position(s.Absolute), s.Bottom(14), s.Right(14), s.Width(332), s.Padding(12, 14), s.Align(s.Center), s.Gap(10), s.Background(t.popBG), s.Radius(16), t.floatShadow).Children(func() {
		nativeLoader(t, c.motions[op.OpID], op.Phase, 34)
		ui.Column().Style(s.Gap(2)).Children(func() {
			nativeLabel("CLI "+action+" "+op.Device, 13, s.Bold, t.ink, 0)
			nativeLabel(line, fontDetail, s.Regular, t.ink2, 0)
		})
	})
}

// A clock tick must not replace a focused control, a menu or an editor.
func (c *mainController) pageSnapshot(settings bool) *ui.Memo[Snapshot] {
	return ui.NewMemoFunc(func() Snapshot {
		snap := *c.snapshot.Get()
		snap.Updated = 0
		if settings {
			snap.Ops = nil
			snap.Drives = nil
			snap.Security = nil
		}
		return snap
	}, func(a, b Snapshot) bool { return reflect.DeepEqual(a, b) })
}
