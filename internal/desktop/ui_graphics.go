//go:build darwin && arm64

package desktop

import (
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func lampColor(access string) s.Color {
	switch access {
	case "rw", "ok":
		return s.Hex("69f0c2")
	case "ro", "warn":
		return s.Hex("ffd073")
	case "sync":
		return s.Hex("66b2ff")
	case "err":
		return s.Palette.Danger
	default:
		return s.Hex("8295ad")
	}
}

// The painters only read these shapes. Keep the viewBox coordinates at full precision.
var (
	iconBody  = ui.MustParsePath("M3 23 7.5 7Q8 4 12 4H28Q32 4 32.5 7L37 23V27Q37 31 33 31H7Q3 31 3 27Z")
	iconLid   = ui.MustParsePath("M3.7 22 8 7Q8.6 4.6 12 4.6H28Q31.4 4.6 32 7L36.3 22Q35.6 20.2 33 20.2H7Q4.4 20.2 3.7 22Z")
	iconSlope = ui.MustParsePath("M9 8 6 18H34L31 8Z")
	// A centered stroke follows the SVG rectangle, including its circular
	// corners. Painter.Border would inset the stroke and snap the bounds.
	iconFront = ui.MustParsePath("M7.6 20.8H32.4a3.3 3.3 0 0 1 3.3 3.3v2.1a3.3 3.3 0 0 1-3.3 3.3H7.6a3.3 3.3 0 0 1-3.3-3.3v-2.1a3.3 3.3 0 0 1 3.3-3.3Z")
	iconLight = new(ui.Path).Circle(30, 25, 1.9)

	hardwareBody   = ui.MustParsePath("M21 109L41 38Q44 24 61 24H174Q191 24 194 38L214 109V121Q214 134 199 134H36Q21 134 21 121Z")
	hardwareTop    = ui.MustParsePath("M21 108L41 37Q44 24 61 24H174Q191 24 194 37L214 108Q212 101 200 101H35Q24 101 21 108Z")
	hardwareRim    = ui.MustParsePath("M22 107L42 37Q45 25 61 25H174Q190 25 193 37L213 107")
	hardwareSlot   = ui.MustParsePath("M24 110Q24 101.5 36 101.5H199Q211 101.5 211 110V121Q211 131 199 131H36Q24 131 24 121Z")
	cable          = ui.MustParsePath("M85 155H205Q250 155 250 112V71")
	cableHighlight = ui.MustParsePath("M85 153H205Q248 153 248 112V71")
	cableTip       = ui.MustParsePath("M250 19V11m-10 12-6-7m26 7 6-7")

	hardwareCuts, hardwareHighlights = lidGrooves()

	hardwareLid   = lidGradient("b2bfcc", "9aa9b7")
	unpluggedLid  = lidGradient("c5cdd8", "b0bac6")
	hardwareSide  = ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{hardwareStop(0, "697788"), hardwareStop(.05, "cfd8e2"), hardwareStop(.16, "8b9bae"), hardwareStop(.74, "c3cdd7"), hardwareStop(.95, "768799"), hardwareStop(1, "637486")}}
	hardwareFront = ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{hardwareStop(0, "1b2433"), hardwareStop(.22, "3f4d61"), hardwareStop(.76, "2a3547"), hardwareStop(1, "18202d")}}
)

func hardwareStop(at float32, hex string) ui.GradientStop {
	return ui.GradientStop{At: at, Color: s.Hex(hex)}
}

func lidGradient(start, end string) ui.LinearGradient {
	return ui.LinearGradient{Angle: 132, Stops: []ui.GradientStop{hardwareStop(0, start), hardwareStop(.34, "f7fafd"), hardwareStop(.64, "e5ebf1"), hardwareStop(1, end)}}
}

func lidGrooves() (*ui.Path, *ui.Path) {
	// Painter.Line is axis-aligned. Keep the lid's perspective in the paths.
	var cuts, highlights ui.Path
	for i := range 15 {
		x1 := 17 + .9*(72+6.4*float32(i))
		cuts.MoveTo(x1, 46).LineTo(x1-7.65, 86)
		highlights.MoveTo(x1+1.26, 46).LineTo(x1+1.26-7.65, 86)
	}
	return &cuts, &highlights
}

// Preserve the 40×36 viewBox centered in the tray's 30×28 slot. Draw at
// display scale from the original vector paths.
func nativeDriveIcon(access string, height float32) ui.Element {
	lamp := lampColor(access)
	return ui.Box().Style(s.Width(height*30/28), s.Height(height), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		k := min(r.W/40, r.H/36)
		p.Transform(ui.Matrix{A: k, D: k, X: r.X + (r.W-40*k)/2, Y: r.Y + (r.H-36*k)/2}, func() {
			p.FillPath(iconBody, s.Hex("a8b5c5"))
			p.StrokePath(iconBody, .85, s.Hex("6d7d90"))
			p.FillPath(iconLid, s.Hex("dde4ec"))
			p.FillPath(iconSlope, s.Hex("f0f4f8"))
			p.FillPath(iconFront, s.Hex("324256"))
			p.StrokePath(iconFront, 1, s.Hex("f5f9fb"))
			p.Fill(ui.Rect{X: 7, Y: 24, W: 7, H: 2.3}, s.Hex("132336"), 1.2)
			p.FillPath(iconLight, lamp)
		})
	})
}

// Full hardware illustration. The disconnected variant
// includes the cable in its larger viewBox. Two soft shadows replace the
// SVG filters and keep the two contact distances independent of scale.
func nativeHardware(access string, width float32, unplugged bool) ui.Element {
	w, h, x, y := float32(227), float32(155), float32(4), float32(8)
	lid := hardwareLid
	shade, soft, groove, glint := float32(.18), float32(.24), float32(.26), float32(.62)
	if unplugged {
		w, h, x, y = 306, 185, 0, 0
		lid = unpluggedLid
		shade, soft, groove, glint = .10, .14, .14, .42
	}
	lamp := lampColor(access)
	return ui.Box().Style(s.Width(width), s.Height(width*h/w), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		k := r.W / w
		p.Transform(ui.Matrix{A: k, D: k, X: r.X - x*k, Y: r.Y - y*k}, func() {
			base := s.Hex("15283c")
			p.Shadow(ui.Rect{X: 28, Y: 120, W: 180, H: 17}, 8.5, 0, 11.5, 11, 0, base.Alpha(shade))
			p.Shadow(ui.Rect{X: 42, Y: 124, W: 150, H: 7.6}, 3.8, 0, 9.2, 5, 0, base.Alpha(soft))
			for _, left := range []float32{45, 164} {
				p.Fill(ui.Rect{X: left, Y: 129, W: 26, H: 8}, s.Hex("2b3547"), 3)
			}
			p.FillPathGradient(hardwareBody, hardwareSide)
			p.StrokePath(hardwareBody, .8, s.Hex("627080"))
			p.FillPathGradient(hardwareTop, lid)
			p.StrokePath(hardwareRim, 1.4, s.RGBA(255, 255, 255, .82))
			p.StrokePath(hardwareCuts, .99, s.RGBA(17, 31, 51, groove))
			p.StrokePath(hardwareHighlights, 1.17, s.RGBA(255, 255, 255, glint))
			p.FillPathGradient(hardwareSlot, hardwareFront)
			p.StrokePath(hardwareSlot, 1.25, s.Hex("eaf2f8"))
			bay := ui.Rect{X: 29, Y: 106, W: 177, H: 20}
			p.FillGradient(bay, hardwareFront, 6)
			p.Border(bay, s.Hex("172337"), .8, 6)
			port := ui.Rect{X: 40, Y: 112, W: 36, H: 9.5}
			p.Fill(port, s.Hex("111c2d"), 4.75)
			p.Border(port, s.Hex("a7b4c2"), 1.3, 4.75)
			p.Line(46, 116.8, 70, 116.8, 2, s.Hex("778a9c"))
			led := ui.Rect{X: 173, Y: 112.5, W: 19, H: 7.5}
			p.Fill(led, s.Hex("162332"), 3.75)
			p.Border(led, s.Hex("617185"), 1, 3.75)
			p.Fill(ui.Rect{X: 175, Y: 114.5, W: 15, H: 3.5}, lamp, 1.75)
			if unplugged {
				p.Transform(ui.Translation(19, 4), func() {
					p.StrokePath(cable, 10, s.Hex("6d7887").Alpha(.76))
					p.StrokePath(cableHighlight, 4.5, s.Hex("9aa4b2").Alpha(.76))
					p.FillGradient(ui.Rect{X: 41, Y: 146, W: 21, H: 18}, lid, 4)
					p.FillGradient(ui.Rect{X: 55, Y: 142, W: 39, H: 26}, hardwareFront, 7)
					p.FillGradient(ui.Rect{X: 241, Y: 30, W: 18, H: 25}, hardwareSide, 4)
					p.FillGradient(ui.Rect{X: 237, Y: 46, W: 26, H: 38}, hardwareFront, 7)
					p.StrokePath(cableTip, 2.5, s.Hex("7a869d").Alpha(.76))
				})
			}
		})
	})
}

// 031 samples at equal arc lengths, not equal angles. In particular the
// astroid would otherwise bunch its points at each cusp.
const curveCount = 240

type curvePoints [curveCount]ui.Point

func superellipse(n, radius float64) curvePoints {
	const steps = 480
	var raw [steps + 1][2]float64
	var length [steps + 1]float64
	coord := func(v float64) float64 { return 32 + radius*math.Copysign(math.Pow(math.Abs(v), 2/n), v) }
	for i := range raw {
		sin, cos := math.Sincos(float64(i) / steps * 2 * math.Pi)
		raw[i] = [2]float64{coord(cos), coord(sin)}
		if i > 0 {
			length[i] = length[i-1] + math.Hypot(raw[i][0]-raw[i-1][0], raw[i][1]-raw[i-1][1])
		}
	}
	var out curvePoints
	j := 0
	for k := range out {
		target := float64(k) * length[steps] / curveCount
		for j < steps-1 && length[j+1] < target {
			j++
		}
		f := (target - length[j]) / (length[j+1] - length[j])
		out[k] = ui.Point{X: float32(raw[j][0] + f*(raw[j+1][0]-raw[j][0])), Y: float32(raw[j][1] + f*(raw[j+1][1]-raw[j][1]))}
	}
	return out
}

type curveStyle struct {
	points                    curvePoints
	speed, spin, trail, guide float64
}

var loaderCurves = sync.OnceValue(func() map[string]*curveStyle {
	return map[string]*curveStyle{
		"thinking": {superellipse(4, 22), 60, 0, .28, 1},
		"working":  {superellipse(.68, 25), 96, .9, .22, 1},
		"waiting":  {superellipse(2, 22.5), 26, 0, .42, .6},
		"done":     {}, "error": {},
	}
})

func loaderState(phase string) string {
	switch phase {
	case "probing":
		return "thinking"
	case "securing":
		return "waiting"
	case "done":
		return "done"
	case "failed":
		return "error"
	default:
		return "working"
	}
}

// One state per operation. Phase changes keep the head, rotation and
// velocity even when a fresh snapshot replaces the row.
type loaderMotion struct {
	last                        time.Time
	state                       string
	from, to                    *curveStyle
	morph, head, rotation, mark float64
	speed, spin, trail, guide   float64
}

func (m *loaderMotion) advance(now time.Time, state string, still bool) {
	target := loaderCurves()[state]
	terminal := target.guide == 0
	if m.last.IsZero() || still {
		*m = loaderMotion{last: now, state: state, from: target, to: target, morph: 1, head: .22,
			speed: target.speed, spin: target.spin, trail: target.trail, guide: target.guide}
		if terminal {
			m.mark = 1
		}
		return
	}
	dt := min(.05, max(0, now.Sub(m.last).Seconds()))
	m.last = now
	if m.state != state {
		if terminal {
			m.mark = 0
		} else {
			m.from, m.to, m.morph = m.to, target, 0
		}
		m.state = state
	}
	rate := 7.0
	if state == "done" {
		rate = 4
	} else if state == "error" {
		rate = 16
	}
	lerp := func(a, b float64) float64 { return a + (b-a)*min(1, dt*rate) }
	m.speed, m.spin = lerp(m.speed, target.speed), lerp(m.spin, target.spin)
	m.trail, m.guide = lerp(m.trail, target.trail), lerp(m.guide, target.guide)
	m.morph = min(1, m.morph+dt/.52)
	m.head = math.Mod(m.head+m.speed*dt/150, 1)
	m.rotation += m.spin * dt
	if terminal {
		m.mark = min(1, m.mark+dt/.42)
	} else {
		m.mark = max(0, m.mark-dt/.16)
	}
}

func nativeLoader(t *nativeTokens, motion *loaderMotion, phase string, size float32) ui.Element {
	state := loaderState(phase)
	return ui.Box().Style(s.Size(size), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		motion.advance(p.Now(), state, p.ReduceMotion())
		ink := t.loaderInk
		if state == "error" {
			ink = t.danger
		} else if state == "done" {
			ink = t.ok
		}
		p.Transform(ui.Scaling(r.W/64, r.H/64).Then(ui.Translation(r.X, r.Y)), func() {
			if motion.guide > .02 {
				motion.curve(p, t.loaderSurface, ink)
			}
			m := float32(motion.mark)
			if m > .01 && state == "done" {
				f := min(1, m/.42)
				var mark ui.Path
				mark.MoveTo(17, 33).LineTo(17+10*f, 33+10*f)
				if m > .42 {
					f = (m - .42) / .58
					mark.LineTo(27+20*f, 43-21*f)
				}
				p.StrokePath(&mark, 4.8, ink)
			} else if m > .01 && state == "error" {
				f := min(1, 2*m)
				var mark ui.Path
				mark.MoveTo(21, 21).LineTo(21+22*f, 21+22*f)
				if m > .5 {
					f = 2*m - 1
					mark.MoveTo(43, 21).LineTo(43-22*f, 21+22*f)
				}
				p.StrokePath(&mark, 4.8, ink)
			}
		})
		if !p.ReduceMotion() && motion.mark < 1 {
			p.AnimationFrame()
		}
	})
}

func (m *loaderMotion) curve(p *ui.Painter, bg, fg s.Color) {
	var pts curvePoints
	var path ui.Path
	ease := float32(1 - math.Pow(1-m.morph, 3))
	sin, cos := math.Sincos(m.rotation)
	for i, a := range m.from.points {
		b := m.to.points[i]
		x, y := float64(a.X+(b.X-a.X)*ease-32), float64(a.Y+(b.Y-a.Y)*ease-32)
		v := ui.Point{X: 32 + float32(x*cos-y*sin), Y: 32 + float32(x*sin+y*cos)}
		pts[i] = v
		if i == 0 {
			path.MoveTo(v.X, v.Y)
		} else {
			path.LineTo(v.X, v.Y)
		}
	}
	p.StrokePath(path.Close(), 2.8, bg.Mix(fg, float32(.16*m.guide)))
	n := max(4, int(math.Round(curveCount*m.trail)))
	head := int(m.head * curveCount)
	for k := range n {
		f := float64(k) / float64(n)
		i := (head - n + k + curveCount) % curveCount
		a, b := pts[i], pts[(i+1)%curveCount]
		ink := bg.Mix(fg, float32((.16+.84*math.Pow(f, 1.6))*m.guide))
		var segment ui.Path
		segment.MoveTo(a.X, a.Y).LineTo(b.X, b.Y)
		p.StrokePath(&segment, float32(2.8+2.4*math.Pow(f, 1.1)), ink)
	}
}
