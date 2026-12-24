//go:build darwin && arm64

package desktop

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	"github.com/egoist/mygo"
)

//go:embed web
var files embed.FS

//go:embed assets/tray.png
var trayPNG []byte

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
	webFS, err := fs.Sub(files, "web")
	if err != nil {
		return 1
	}
	mygo.App.SetName("NTFSGo")
	mygo.SetFrontend(webFS)
	mygo.Bind(d)
	mygo.App.WhenReady(func() { launch(d) })
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "无法启动 NTFSGo 桌面。")
		return 1
	}
	return 0
}

const mainURL = "mygo://localhost/"

func secure(w *mygo.Window) {
	w.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL != mainURL {
			e.PreventDefault()
		}
	})
	w.Page().SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
}

func windowOptions() mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: "NTFSGo", URL: mainURL, Width: 960, Height: 640, MinWidth: 740, MinHeight: 500,
		TitleBarStyle: mygo.TitleBarHiddenInset, TrafficLightPosition: &mygo.Point{X: 20, Y: 20},
		Hidden: true, Transparent: true, Vibrancy: mygo.VibrancySidebar,
		StateKey: "io.github.tigatron.ntfsgo.main", ConsumeActivationClick: true,
		Page: mygo.PageOptions{DevTools: mygo.DevToolsDisabled, Session: mygo.NewEphemeralSession()},
	}
}

type windowCommand struct {
	Tab    string `json:"tab"`
	Device string `json:"device"`
}

func launch(d *Desktop) {
	ctx, cancel := context.WithCancel(context.Background())
	var quitting atomic.Bool
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { quitting.Store(true); cancel() })
	command := mygo.NewEvent[windowCommand]("command")
	refresh := mygo.NewEvent[string]("refresh")
	hint := mygo.NewEvent[string]("state-hint")
	updates := make(chan struct{}, 1)
	d.changed = func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	}
	w := mygo.NewWindow(windowOptions())
	secure(w)
	if !d.pinned {
		d.copyText = mygo.Clipboard.WriteText
		d.open = func(ctx context.Context, target string) error {
			return exec.CommandContext(ctx, "/usr/bin/open", "--", target).Run()
		}
		d.pickDir = func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: w, Directory: true, Title: "选择本机目录", ButtonLabel: "只读预检"})
		}
	}
	var popover *mygo.Window
	d.quit = mygo.App.Quit
	d.hideTray = func() {
		if popover != nil {
			popover.Hide()
		}
	}
	// An early tray click can precede installation of the workbench's JS
	// listeners. Deliver the latest target after its first page is ready.
	var ready bool
	var pending windowCommand
	show := func(target windowCommand) {
		if w.IsMinimized() {
			w.Restore()
		}
		w.Show()
		mygo.App.Focus()
		w.Focus()
		_ = command.Emit(w, target)
	}
	d.showMain = func(tab, device string) {
		w.Update(func() {
			if ctx.Err() != nil || w.IsDestroyed() {
				return
			}
			d.hideTray()
			target := windowCommand{Tab: tab, Device: device}
			if !ready {
				// An activation refresh must not discard an explicit tray target.
				if tab != "refresh" {
					pending = target
				}
				return
			}
			show(target)
		})
	}
	w.OnReadyToShow(func() {
		ready = true
		if pending.Tab != "" {
			show(pending)
		} else {
			w.Show()
		}
	})
	controller := newTrayController(ctx, d)
	// Update still invokes its callback after the native content detaches,
	// so check the lifetime inside the posted callback, before ui.Current.
	updateTray := func(fn func()) {
		popover.Update(func() {
			if ctx.Err() == nil && !popover.IsDestroyed() {
				fn()
			}
		})
	}
	item := func(label, key, tab string) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: key, Click: func(*mygo.MenuItem, *mygo.Window) { d.showMain(tab, "") }}
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: "NTFSGo", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout}, item("设置…", "Cmd+,", "settings"), mygo.Separator(),
			{Role: mygo.RoleHide}, {Role: mygo.RoleHideOthers}, {Role: mygo.RoleUnhide}, mygo.Separator(),
			{Role: mygo.RoleQuit, Label: "退出 NTFSGo", Accelerator: "Cmd+Q"},
		}},
		{Label: "显示", Submenu: []*mygo.MenuItem{
			item("磁盘", "Cmd+1", "drives"), item("文件名预检", "Cmd+2", "preflight"), item("系统与诊断", "Cmd+3", "system"),
			mygo.Separator(), {Label: "刷新", Accelerator: "Cmd+R", Click: func(*mygo.MenuItem, *mygo.Window) {
				if popover != nil && popover.IsVisible() {
					updateTray(controller.refresh)
				} else {
					d.showMain("refresh", "")
				}
			}}, {Role: mygo.RoleClose, Label: "关闭窗口", Accelerator: "Cmd+W"},
		}},
		{Role: mygo.RoleEditMenu}, {Role: mygo.RoleWindowMenu},
	}))
	tray, err := mygo.NewTray(mygo.TrayOptions{ID: identity.BundleID + ".tray", Icon: trayPNG, IconIsTemplate: true, ToolTip: "NTFSGo"})
	if err == nil && tray != nil {
		popover = mygo.NewFlyout(mygo.FlyoutOptions{Tray: tray, Popover: true, Placement: mygo.PlacementBottom,
			Width: trayWidth, Height: trayHeight, Focusable: true, Hidden: true, Content: controller.View()})
		// AppKit can dismiss an NSPopover without an explicit Window.Hide.
		// Never carry a pending confirmation into the next opening.
		popover.OnShow(func() {
			updateTray(func() {
				controller.dismiss()
				controller.refresh()
			})
		})
		popover.OnHide(func() { updateTray(controller.dismiss) })
		for _, win := range []*mygo.Window{w, popover} {
			win.OnClose(func(e *mygo.CloseEvent) {
				if !quitting.Load() {
					e.PreventDefault()
					win.Hide()
				}
			})
		}
		tray.OnClick(func() {
			if popover.IsVisible() {
				popover.Hide()
				return
			}
			popover.Show()
		})
		menu := mygo.NewMenu([]*mygo.MenuItem{item("打开主工作台", "", "drives"), item("设置…", "", "settings"),
			{Label: "刷新", Click: func(*mygo.MenuItem, *mygo.Window) {
				_ = refresh.Emit(w, "menu")
				updateTray(controller.refresh)
			}}, mygo.Separator(), {Role: mygo.RoleQuit, Label: "退出 NTFSGo"}})
		tray.OnRightClick(func() { popover.Hide(); menu.Popup(nil) })
	} else {
		fmt.Fprintln(os.Stderr, "无法显示菜单栏图标。")
	}
	w.OnShow(func() { _ = refresh.Emit(w, "show") })
	mygo.App.OnActivate(func(visible bool) {
		if !visible {
			d.showMain("refresh", "")
		}
	})
	go d.watch(ctx, updates, func(active bool) {
		if !w.IsDestroyed() && (active || w.IsVisible()) {
			_ = hint.Emit(w, "refresh")
		}
		if popover != nil && (active || popover.IsVisible()) {
			updateTray(controller.refresh)
		}
	})
}
