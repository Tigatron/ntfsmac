//go:build darwin && arm64

package desktop

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"

	"github.com/Tigatron/ntfsgo/internal/identity"
	"github.com/Tigatron/ntfsgo/internal/volume"
	"github.com/Tigatron/ntfsgo/internal/xpc"
	"github.com/egoist/mygo"
)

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
	mygo.App.SetName("NTFSGo")
	mygo.App.WhenReady(func() { launch(d) })
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "无法启动 NTFSGo 桌面。")
		return 1
	}
	return 0
}

func launch(d *Desktop) {
	ctx, cancel := context.WithCancel(context.Background())
	var quitting atomic.Bool
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { quitting.Store(true); cancel() })
	updates := make(chan struct{}, 1)
	d.changed = func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	}
	main := newMainController(ctx, d)
	trayUI := newTrayController(ctx, d)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: "NTFSGo", Width: mainWidth, Height: mainHeight, MinWidth: mainMinWidth, MinHeight: mainMinHeight,
		TitleBarStyle: mygo.TitleBarHiddenInset, TrafficLightPosition: &mygo.Point{X: 20, Y: 20},
		Transparent: true, Vibrancy: mygo.VibrancySidebar, StateKey: identity.BundleID + ".main",
		ConsumeActivationClick: true, Content: main.View(),
	})
	main.hide = w.Hide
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
	refresh := func(fresh bool) {
		update(w, func() { main.scheduleRefresh(fresh) })
		update(popover, func() { trayUI.scheduleRefresh(fresh) })
	}
	main.refreshBoth, trayUI.refreshBoth = refresh, refresh
	hideOnClose := func(win *mygo.Window, dismiss func()) {
		win.OnHide(func() { update(win, dismiss) })
		win.OnClose(func(e *mygo.CloseEvent) {
			if !quitting.Load() {
				e.PreventDefault()
				update(win, dismiss)
				win.Hide()
			}
		})
	}
	hideOnClose(w, main.conceal)
	w.OnMinimize(func() { update(w, main.conceal) })
	wake := func() { update(w, func() { main.hidden = false; main.refresh() }) }
	w.OnShow(wake)
	w.OnRestore(wake)
	d.quit = mygo.App.Quit
	d.hideTray = func() {
		if popover != nil {
			popover.Hide()
		}
	}
	d.showMain = func(tab, device string) {
		update(w, func() {
			d.hideTray()
			if w.IsMinimized() {
				w.Restore()
			}
			main.Navigate(tab, device)
			w.Show()
			mygo.App.Focus()
			w.Focus()
			main.refresh()
		})
	}
	item := func(label, key, tab string) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: key, Click: func(*mygo.MenuItem, *mygo.Window) { d.showMain(tab, "") }}
	}
	refreshItem := func(key string) *mygo.MenuItem {
		return &mygo.MenuItem{Label: "刷新", Accelerator: key, Click: func(*mygo.MenuItem, *mygo.Window) { refresh(true) }}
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
	tray, err := mygo.NewTray(mygo.TrayOptions{ID: identity.BundleID + ".tray", Icon: trayPNG, IconIsTemplate: true, ToolTip: "NTFSGo"})
	if err == nil && tray != nil {
		popover = mygo.NewFlyout(mygo.FlyoutOptions{Tray: tray, Popover: true, Placement: mygo.PlacementBottom,
			Width: trayWidth, Height: trayHeight, Focusable: true, Hidden: true, Content: trayUI.View()})
		hideOnClose(popover, trayUI.dismiss)
		popover.OnShow(func() { update(popover, func() { trayUI.dismiss(); trayUI.refresh() }) })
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
			d.showMain("refresh", "")
		}
	})
	update(w, main.refresh)
	go d.watch(ctx, updates, func(bool) { refresh(false) })
}
