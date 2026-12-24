//go:build darwin && arm64

package desktop

import (
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The 24-unit strokes from web/ui.js. Parse only the application's local
// path data, once, when a native view first needs an icon.
var nativeIcons = sync.OnceValue(func() map[string]*ui.SVG {
	paths := map[string]string{
		"drive":    "M3 14l3-10h12l3 10v5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1zM3 14h18M6 17h4m7 0h1",
		"folder":   "M3 18V5a1 1 0 0 1 1-1h5l3 3h7a1 1 0 0 1 1 1v2M3 19l3-8h16l-3 8z",
		"file":     "M5 2h9l5 5v15H5zM14 2v6h5M8 14l3 3 5-5",
		"pulse":    "M2 12h5l3-9 4 18 3-9h5",
		"settings": "M10 2h4l1 3 3-1 3 3-1 3 2 1v3l-3 1 1 3-3 3-3-1-1 2h-3l-1-3-3 1-3-3 1-3-2-1v-3l3-1-1-3 3-3 3 1zM15.5 12a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0",
		"panel":    "M4 4h16q1 0 1 1v14q0 1-1 1H4q-1 0-1-1V5q0-1 1-1zM9 4v16",
		"refresh":  "M20 9a8.5 8.5 0 1 0 0 6M20 3v6h-6",
		"eject":    "M3 15l9-10 9 10zM3 19h18",
		"more":     "M5 11a1 1 0 1 0 0 2 1 1 0 1 0 0-2M12 11a1 1 0 1 0 0 2 1 1 0 1 0 0-2M19 11a1 1 0 1 0 0 2 1 1 0 1 0 0-2",
		"lock":     "M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v2",
		"shield":   "M12 2l8 3v6q0 7-8 11-8-4-8-11V5zM8 11l3 3 5-5",
		"copy":     "M8 8h12v13H8zM4 16V3h11",
		"terminal": "M4 5l7 7-7 7m9 0h7",
		"info":     "M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0M12 11v5m0-9v.3",
		"warning":  "M12 3l10 17H2zM12 9v4m0 3v.3",
		"check":    "M4 12l6 6L21 6",
		"close":    "M6 6l12 12M18 6L6 18",
		"window":   "M13 4h7v7m0-7L10 14m-1-9H4v15h15v-5",
		"power":    "M12 2v10m-5-7a9 9 0 1 0 10 0",
	}
	icons := make(map[string]*ui.SVG, len(paths))
	for name, d := range paths {
		icon, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="` + d + `"/></svg>`))
		if err != nil {
			panic(name + ": " + err.Error())
		}
		icons[name] = icon
	}
	return icons
})

func nativeIcon(name string, size float32, ink s.Color) ui.Element {
	el := ui.Icon(nativeIcons()[name]).Style(s.Size(size), s.NoShrink(true))
	if ink.IsSet() {
		el.Style(s.TextColor(ink))
	}
	return el
}
