//go:build darwin && arm64

package desktop

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Use the effective web/tokens.css values, including the stronger ink-3
// overrides in desktop.css. The 004 concentric radii are in logical points.
const (
	rWindow     = 20
	rCard       = 12
	rControl    = 8
	rChip       = 6
	rTag        = 4
	space       = 4
	fontBody    = 13
	fontControl = 12
	fontDetail  = 11.5
	fontCaption = 11
)

type buttonKind int

const (
	primary buttonKind = iota
	secondary
	tertiary
	ghost
	danger
)

type nativeTokens struct {
	dark, still                                          bool
	ground, card, cardEdge, fill, fillStrong             s.Color
	line, lineStrong, hover, activeRow                   s.Color
	ink, ink2, ink3, accent, accentSoft, accentLine      s.Color
	switchOff, ok, okBG, caution, cautionBG, cautionLine s.Color
	danger, dangerBG, dangerLine, info, infoBG           s.Color
	popBG, toastRim, loaderInk, loaderSurface            s.Color
	activeShadow, wellShadow, floatShadow, toastFace     s.Attr
	keyInk                                               s.Color
	buttons                                              [danger + 1]s.Attr
}

// Match the 011 easing curves. Reduced motion also suppresses the fades
// that mygo normally retains for color and opacity changes.
var (
	easeOut       = ui.CubicBezier(0, 0, .58, 1)
	easeStrong    = ui.CubicBezier(.22, 1, .36, 1)
	easeOvershoot = ui.CubicBezier(.34, 1.56, .64, 1)
	easeInOut     = ui.CubicBezier(.42, 0, .58, 1)
)

func (t *nativeTokens) motion(ms int, ease ui.Easing) s.Attr {
	if t.still {
		return ui.Animate(nil)
	}
	return ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: time.Duration(ms) * time.Millisecond, Ease: ease}})
}

func shadow(y, blur, spread float32, c s.Color) s.BoxShadow {
	return s.BoxShadow{Y: y, Blur: blur, Spread: spread, Color: c}
}

func inset(y, blur, spread float32, c s.Color) s.BoxShadow {
	return s.BoxShadow{Inset: true, Y: y, Blur: blur, Spread: spread, Color: c}
}

func gradient(top, bottom string) s.Attr {
	// WebKit repeats the padding-box gradient underneath the translucent
	// border. Keep one physical pair of pixels at each edge at 2x for both
	// 30 and 34 pt keycaps, with the inset highlights just inside the rim.
	const rim = 1.0 / 32
	a, b := s.Hex(top), s.Hex(bottom)
	return ui.GradientFill(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
		{Color: b, At: 0}, {Color: b, At: rim}, {Color: a, At: rim},
		{Color: b, At: 1 - rim}, {Color: a, At: 1 - rim}, {Color: a, At: 1},
	}})
}

// 001. Each face owns the complete shadow list, so a pressed key cannot
// inherit a resting ambient shadow. The rim is a separate 1pt border.
func face(top, bottom string, layers ...s.BoxShadow) s.Attr {
	return s.Of(gradient(top, bottom), s.Shadow(layers))
}

func keycap(ink, rim s.Color, normal, hover, down s.Attr) s.Attr {
	return s.Of(s.TextColor(ink), s.BorderColor(rim), normal, s.Hover(hover), s.Pressed(down, s.Y(1)))
}

func lightTokens() nativeTokens {
	white, black, slate, elevation := s.Hex("ffffff"), s.Hex("000000"), s.Hex("0f172a"), s.Hex("111827")
	t := nativeTokens{
		ground: s.Hex("f2f3f7"), card: white, cardEdge: s.Hex("e2e5ec"), fill: s.Hex("f6f7fa"), fillStrong: s.Hex("eceef4"),
		line: slate.Alpha(.09), lineStrong: slate.Alpha(.15), hover: slate.Alpha(.045), activeRow: white,
		ink: s.Hex("12161f"), ink2: s.Hex("4b5563"), ink3: s.Hex("596577"), accent: s.Hex("1d5bd6"),
		switchOff: s.Hex("cdd6e2"), ok: s.Hex("117350"), okBG: s.Hex("e7f6f0"),
		caution: s.Hex("88540c"), cautionBG: s.Hex("fcf4df"), cautionLine: s.RGBA(136, 84, 12, .22),
		danger: s.Hex("b3382a"), dangerBG: s.Hex("fdf0ee"), dangerLine: s.RGBA(179, 56, 42, .22),
		info: s.Hex("1d5494"), infoBG: s.Hex("edf5ff"), loaderInk: s.Hex("12161f"), loaderSurface: white,
		activeShadow: s.Shadow(shadow(1, 2, 0, slate.Alpha(.06)), shadow(0, 0, 1, slate.Alpha(.06))),
		wellShadow:   s.Shadow(inset(1, 2, 0, slate.Alpha(.06)), inset(0, 0, 1, slate.Alpha(.06))),
		popBG:        white, floatShadow: s.Shadow(shadow(16, 38, 0, slate.Alpha(.14)), shadow(3, 10, 0, slate.Alpha(.06)), shadow(0, 0, 1, slate.Alpha(.09))),
		toastRim: s.RGBA(206, 213, 224, .95), toastFace: face("ffffff", "f7f9fc", shadow(14, 32, 0, elevation.Alpha(.09)), shadow(3, 10, 0, elevation.Alpha(.05))),
	}
	t.accentSoft, t.accentLine = t.accent.Alpha(.10), t.accent.Alpha(.22)
	t.buttons[primary] = s.Of(ui.TextShadow(0, -1, 0, black.Alpha(.28)), keycap(white, t.ink,
		face("404859", "273042", inset(1, 0, 0, white.Alpha(.20)), inset(-1, 0, 0, black.Alpha(.24)), shadow(1, 2, 0, slate.Alpha(.18)), shadow(4, 10, -3, slate.Alpha(.28))),
		face("4b5569", "303a4f", inset(1, 0, 0, white.Alpha(.24)), inset(-1, 0, 0, black.Alpha(.24)), shadow(1, 2, 0, slate.Alpha(.20)), shadow(7, 14, -4, slate.Alpha(.34))),
		face("242c3c", "374052", inset(1.5, 2.5, 0, black.Alpha(.42)), shadow(1, 1, 0, slate.Alpha(.16)))))
	ink := s.Hex("1b2230")
	t.keyInk = ink
	t.buttons[secondary] = keycap(ink, t.lineStrong,
		face("ffffff", "f4f5f7", inset(1, 0, 0, white.Alpha(.96)), inset(-1, 0, 0, slate.Alpha(.06)), shadow(1, 2, 0, slate.Alpha(.06)), shadow(3, 7, -2, slate.Alpha(.10))),
		face("ffffff", "f8f9fb", inset(1, 0, 0, white), inset(-1, 0, 0, slate.Alpha(.07)), shadow(1, 2, 0, slate.Alpha(.08)), shadow(5, 11, -3, slate.Alpha(.14))),
		face("eef0f3", "f7f8fa", inset(1, 2, 0, slate.Alpha(.15)), shadow(1, 0, 0, white.Alpha(.92))))
	t.buttons[tertiary] = keycap(ink, slate.Alpha(.11),
		face("f3f4f7", "e8eaef", inset(1, 0, 0, white.Alpha(.85)), inset(-1, 0, 0, slate.Alpha(.05)), shadow(1, 1.5, 0, slate.Alpha(.05)), shadow(2, 5, -2, slate.Alpha(.08))),
		gradient("f7f8fa", "edeff3"), face("e2e5eb", "eceef3", inset(1, 2, 0, slate.Alpha(.14)), shadow(1, 0, 0, white.Alpha(.85))))
	t.quietButtons(slate.Alpha(.055), slate.Alpha(.085), slate.Alpha(.14))
	return t
}

func darkTokens() nativeTokens {
	white, black, pale := s.Hex("ffffff"), s.Hex("000000"), s.Hex("e8eefa")
	t := nativeTokens{
		dark: true, ground: s.Hex("13151a"), card: s.Hex("1d2027"), cardEdge: pale.Alpha(.09), fill: s.Hex("242831"), fillStrong: s.Hex("2d323e"),
		line: pale.Alpha(.09), lineStrong: pale.Alpha(.17), hover: s.RGBA(235, 240, 252, .065), activeRow: s.Hex("252933"),
		ink: s.Hex("f1f4f9"), ink2: s.Hex("bcc5d4"), ink3: s.Hex("a2adbf"), accent: s.Hex("7ab7ff"),
		switchOff: s.Hex("444d5b"), ok: s.Hex("6adab5"), okBG: s.Hex("1b342c"),
		caution: s.Hex("f6c777"), cautionBG: s.Hex("3d3220"), cautionLine: s.RGBA(246, 199, 119, .25),
		danger: s.Hex("ff998f"), dangerBG: s.Hex("3d2424"), dangerLine: s.RGBA(255, 153, 143, .25),
		info: s.Hex("a8d2ff"), infoBG: s.Hex("23354a"), loaderInk: s.Hex("f1f4f9"), loaderSurface: s.Hex("1d2027"),
		activeShadow: s.Shadow(inset(1, 0, 0, white.Alpha(.07)), shadow(1, 2, 0, black.Alpha(.35)), shadow(0, 0, 1, pale.Alpha(.08))),
		wellShadow:   s.Shadow(inset(1, 2, 0, black.Alpha(.42)), inset(0, 0, 1, white.Alpha(.06))),
		popBG:        s.Hex("22262f"), floatShadow: s.Shadow(shadow(18, 44, 0, black.Alpha(.54)), shadow(4, 12, 0, black.Alpha(.32)), shadow(0, 0, 1, pale.Alpha(.12))),
		toastRim: pale.Alpha(.14), toastFace: face("2a2f3a", "232730", shadow(14, 32, 0, black.Alpha(.48)), shadow(3, 10, 0, black.Alpha(.32))),
	}
	t.accentSoft, t.accentLine = t.accent.Alpha(.14), t.accent.Alpha(.28)
	t.buttons[primary] = s.Of(ui.TextShadow(0, 1, 0, white.Alpha(.45)), keycap(s.Hex("11151d"), black.Alpha(.65),
		face("eceef2", "d8dce4", inset(1, 0, 0, white.Alpha(.92)), inset(-2, 2, -1, black.Alpha(.16)), shadow(1, 2, 0, black.Alpha(.45)), shadow(4, 10, -2, black.Alpha(.55))),
		face("f4f6f9", "e1e5ec", inset(1, 0, 0, white), inset(-2, 2, -1, black.Alpha(.16)), shadow(1, 2, 0, black.Alpha(.45)), shadow(6, 14, -3, black.Alpha(.62))),
		face("cfd4dd", "dfe3ea", inset(1.5, 3, 0, black.Alpha(.35)), shadow(1, 0, 0, white.Alpha(.08)))))
	ink := s.Hex("eef2f8")
	t.keyInk = ink
	t.buttons[secondary] = keycap(ink, black.Alpha(.65),
		face("323743", "272b35", inset(1, 0, 0, white.Alpha(.09)), inset(-1, 0, 0, black.Alpha(.25)), shadow(1, 2, 0, black.Alpha(.45)), shadow(2, 5, -2, black.Alpha(.55))),
		face("393f4d", "2d323e", inset(1, 0, 0, white.Alpha(.12)), inset(-1, 0, 0, black.Alpha(.25)), shadow(1, 2, 0, black.Alpha(.45)), shadow(4, 8, -2, black.Alpha(.62))),
		face("22262f", "2a2f3a", inset(1.5, 2.5, 0, black.Alpha(.55)), shadow(1, 0, 0, white.Alpha(.06))))
	t.buttons[tertiary] = keycap(ink, black.Alpha(.55),
		face("292d37", "22262f", inset(1, 0, 0, white.Alpha(.06)), inset(-1, 0, 0, black.Alpha(.20)), shadow(1, 2, 0, black.Alpha(.35)), shadow(2, 4, -2, black.Alpha(.45))),
		gradient("303540", "282c36"), face("1d2028", "242831", inset(1.5, 2.5, 0, black.Alpha(.50)), shadow(1, 0, 0, white.Alpha(.05))))
	t.quietButtons(white.Alpha(.075), black.Alpha(.35), black.Alpha(.55))
	return t
}

func (t *nativeTokens) quietButtons(over, down, shade s.Color) {
	t.buttons[ghost] = keycap(t.ink2, s.Transparent, s.Background(s.Transparent),
		s.Of(s.Background(over), s.TextColor(t.ink)), s.Of(s.Background(down), s.Shadow(inset(1, 2, 0, shade))))
	t.buttons[danger] = s.Of(t.buttons[secondary], s.TextColor(t.danger), s.BorderColor(t.dangerLine))
}

func (t *nativeTokens) theme() *ui.Theme {
	return &ui.Theme{Dark: t.dark, DisabledOpacity: .52, Background: t.ground,
		Surface: t.card, SurfaceHover: t.fill, SurfacePressed: t.fillStrong, Border: t.line, BorderStrong: t.lineStrong,
		Text: t.ink, TextMuted: t.ink2, Accent: t.accent, AccentHover: t.accent, AccentPressed: t.accent, AccentText: t.card,
		Danger: t.danger, Warning: t.caution, Success: t.ok, Selection: t.accent, Focus: t.accent, FocusRingWidth: 2, FocusRingOffset: 2,
		Scrollbar: t.ink3, Radius: rControl, FontSize: fontBody, Spacing: space}
}

// Install once per native window. Dynamic tracks only the desktop settings;
// data bindings and keyed rows live inside the selected palette.
func nativeRoot(view func(*nativeTokens)) {
	c := ui.Current()
	light, dark := lightTokens(), darkTokens()
	c.SetThemes(light.theme(), dark.theme())
	ui.Dynamic(func() {
		t := light
		if c.Theme().Dark {
			t = dark
		}
		prefs := c.Preferences()
		t.still = prefs.ReduceMotion
		if prefs.HighContrast {
			t.ink3, t.line = t.ink2, t.lineStrong
		}
		if c.Vibrancy().Get() && !prefs.ReduceTransparency {
			t.ground = t.ground.Alpha(.96)
		}
		ui.Column().Lang("zh-CN").Style(s.Size(s.Fill), s.Background(t.ground), s.TextColor(t.ink),
			s.FontSize(fontBody), s.FontFeatures("tnum")).Children(func() { view(&t) })
	})
}

func labelStyle(size float32, weight s.Weight) s.Attr {
	return s.Of(s.FontSize(size), s.FontWeight(weight), s.SingleLine(true), s.TextBoxTrim(s.TrimBoth), s.TextBoxEdge(s.EdgeIdeographic))
}
