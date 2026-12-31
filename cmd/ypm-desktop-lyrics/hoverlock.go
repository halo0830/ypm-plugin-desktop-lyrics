package main

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ypm-plugin-desktop-lyrics/internal/overlay"
	"ypm-plugin-desktop-lyrics/internal/position"
)

const (
	// hoverPoll is how often a locked window is checked for the cursor. A
	// click-through window gets no mouse messages, so it has to ask.
	hoverPoll = 150 * time.Millisecond
	// hoverDwell is how long the cursor rests on a locked window before the
	// unlock button shows; hoverLinger is how long it stays once it has left.
	hoverDwell  = 1200 * time.Millisecond
	hoverLinger = 500 * time.Millisecond

	lockButtonH    = 26
	lockButtonIcon = 28 // width of the icon-only button
	lockButtonZh   = 64
	lockButtonEn   = 82

	cornerW = 18
	cornerH = 12
)

// hoverGate decides when the unlock button of a locked window shows: after the
// cursor stayed on the window for hoverDwell, until it left for hoverLinger.
type hoverGate struct {
	shown         bool
	entered, left time.Time
}

// step takes where the cursor is now and reports whether shown changed.
func (g *hoverGate) step(inside bool, now time.Time) bool {
	if inside {
		g.left = time.Time{}
		if g.entered.IsZero() {
			g.entered = now
		}
		if !g.shown && now.Sub(g.entered) >= hoverDwell {
			g.shown = true
			return true
		}
		return false
	}
	g.entered = time.Time{}
	if !g.shown {
		return false
	}
	if g.left.IsZero() {
		g.left = now
	}
	if now.Sub(g.left) >= hoverLinger {
		*g = hoverGate{}
		return true
	}
	return false
}

// hoverLoop watches the cursor over w while it is locked. It only enters the
// UI thread when the button has to show or hide.
func (a *app) hoverLoop(w *overlayWindow, hwnd uintptr) {
	var gate hoverGate
	for range time.Tick(hoverPoll) {
		if !w.watchHover.Load() {
			gate = hoverGate{}
			continue
		}
		if gate.step(overlay.CursorInside(hwnd), time.Now()) {
			shown := gate.shown
			w.win.Update(func() { a.showUnlock(w, shown) })
		}
	}
}

// showUnlock shows or hides the unlock button of a locked window.
func (a *app) showUnlock(w *overlayWindow, on bool) {
	on = on && a.cfg.Locked
	if w.unlockShown.Get() == on {
		return
	}
	w.unlockShown.Set(on)
	a.applyMouse(w)
	a.repaintWindow(w)
}

// controlsShown reports whether w shows something to click. Lines then change
// without fading: a fade is of the whole window, buttons and grips included.
func (a *app) controlsShown(w *overlayWindow) bool {
	return !a.cfg.Locked || w.unlockShown.Get()
}

// hostLocked merges the "unlock" setting with the buttons in the windows. The
// plugin sends its whole config when any setting changes, so the setting only
// wins when it is the one that changed.
func (a *app) hostLocked(setting bool) bool {
	changed := !a.lockKnown || setting != a.lockSetting
	a.lockKnown, a.lockSetting = true, setting
	if changed {
		return setting
	}
	return a.cfg.Locked
}

// toggleLock is a click on the lock button of either window.
func (a *app) toggleLock() {
	a.cfg.Locked = !a.cfg.Locked
	a.lockChanged(!a.cfg.Locked)
	a.layoutSig.Set(a.layoutSig.Get() + 1)
	a.render()
}

// lockChanged brings both windows in line with a.cfg.Locked. unlocked is
// whether they were locked until now, which shows their sizes for a moment.
func (a *app) lockChanged(unlocked bool) {
	a.locked.Set(a.cfg.Locked)
	for _, w := range []*overlayWindow{a.lyr, a.spec} {
		w.unlockShown.Set(false)
		if a.cfg.Locked {
			if w.resize != nil {
				w.resize = nil
				a.saveWindow(w)
			}
			a.showBadge(w, false, "")
		} else if unlocked {
			a.showBadge(w, true, badgeBoth)
			a.hideBadgeSoon(w)
		}
		w.watchHover.Store(a.cfg.Locked)
		a.applyMouse(w)
		a.repaintWindow(w)
	}
}

// applyMouse sets which part of w takes the mouse: all of it when unlocked,
// only the unlock button while that shows, and none of it otherwise.
func (a *app) applyMouse(w *overlayWindow) {
	if w.win == nil {
		return
	}
	switch {
	case !a.cfg.Locked:
		if w.hasRegion {
			w.win.SetInputRegion(nil)
			w.hasRegion = false
		}
		w.win.SetIgnoreMouseEvents(false)
	case w.unlockShown.Get():
		b := a.lockButtonRect(w)
		w.win.SetInputRegion([]mygo.Rectangle{{X: b.X, Y: b.Y, Width: b.W, Height: b.H}})
		w.hasRegion = true
		w.win.SetIgnoreMouseEvents(false)
	default:
		w.win.SetIgnoreMouseEvents(true)
	}
}

// ---- the lock button ----

func parseIcon(body string) *ui.SVG {
	icon, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="11" width="16" height="10" rx="2.5"/>` + body + `</svg>`))
	if err != nil {
		panic(err)
	}
	return icon
}

var (
	lockIcon   = parseIcon(`<path d="M8 11V7a4 4 0 0 1 8 0v4"/>`)
	unlockIcon = parseIcon(`<path d="M8 11V7a4 4 0 0 1 7.7-1.5"/>`)
)

func (a *app) zh() bool { return strings.HasPrefix(strings.ToLower(a.cfg.Lang), "zh") }

// lockLabel is what a click on the button does now.
func (a *app) lockLabel() string {
	switch {
	case a.cfg.Locked && a.zh():
		return "解锁"
	case a.cfg.Locked:
		return "Unlock"
	case a.zh():
		return "锁定"
	default:
		return "Lock"
	}
}

// lockButtonRect is where the lock button is in w: at its right end, clear of
// the grips. It is also what takes clicks while w is locked. The spectrum
// window is too narrow for a label.
func (a *app) lockButtonRect(w *overlayWindow) position.Rect {
	width := lockButtonIcon
	if w.role == "lyrics" {
		width = lockButtonEn
		if a.zh() {
			width = lockButtonZh
		}
	}
	h := min(lockButtonH, w.height)
	return position.Rect{X: w.width - cornerW - 2 - width, Y: (w.height - h) / 2, W: width, H: h}
}

func (a *app) lockButton(w *overlayWindow) {
	ui.Show(func() bool { return !a.locked.Get() || w.unlockShown.Get() }, func() {
		white := s.RGBA(255, 255, 255, 0.96)
		ui.ButtonBase().TabStop(false).Label(a.lockLabel()).OnClick(a.toggleLock).Style(s.Dynamic(func() s.Attr {
			a.layoutSig.Get()
			b := a.lockButtonRect(w)
			return s.Of(
				s.Position(s.Absolute), s.Left(float32(b.X)), s.Top(float32(b.Y)), s.Width(float32(b.W)), s.Height(float32(b.H)),
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(5), s.Radius(8),
				s.Background(s.RGBA(20, 20, 24, 0.86)), s.Hover(s.Background(s.RGBA(64, 64, 74, 0.96))), s.Cursor(s.CursorPointer),
			)
		})).Children(func() {
			ui.Icon(func() *ui.SVG {
				if a.locked.Get() {
					return unlockIcon
				}
				return lockIcon
			}).Style(s.Size(14), s.TextColor(white))
			if w.role == "lyrics" {
				ui.Text(func() string {
					a.locked.Get()
					a.layoutSig.Get()
					return a.lockLabel()
				}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(white))
			}
		})
	})
}

// ---- resizing ----

// grips are the edges and, on top of them, the corners of an unlocked window.
func (a *app) grips(w *overlayWindow, sideBar func(*overlayWindow) s.Attr) {
	grip := func(side string, style s.Attr) ui.Element {
		return ui.Box().Style(style).
			OnHover(func(in bool) { a.onGripHover(w, in) }).
			OnPointerMove(func(x, y float32) { a.onGripMove(w) }).
			OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, side, ev) })
	}
	for _, side := range []string{"left", "right"} {
		grip(side, a.gripStyle(side)).Children(func() { ui.Box().Style(sideBar(w)) })
	}
	for _, side := range []string{"top", "bottom"} {
		grip(side, a.hGripStyle(side)).Children(func() { ui.Box().Style(a.heightGripBar(w)) })
	}
	for _, side := range []string{"top-left", "top-right", "bottom-left", "bottom-right"} {
		grip(side, cornerStyle(side)).Draw(func(p *ui.Painter, r ui.Rect) { a.drawCorner(w, side, p, r) })
	}
}

func cornerStyle(side string) s.Attr {
	attrs := []s.Attr{s.Position(s.Absolute), s.Width(cornerW), s.Height(cornerH)}
	if side == "top-left" || side == "bottom-right" {
		attrs = append(attrs, s.Cursor(s.CursorResizeNWSE))
	} else {
		attrs = append(attrs, s.Cursor(s.CursorResizeNESW))
	}
	if strings.HasPrefix(side, "top") {
		attrs = append(attrs, s.Top(0))
	} else {
		attrs = append(attrs, s.Bottom(0))
	}
	if strings.HasSuffix(side, "left") {
		attrs = append(attrs, s.Left(0))
	} else {
		attrs = append(attrs, s.Right(0))
	}
	return s.Of(attrs...)
}

// drawCorner draws the two strokes of a corner grip.
func (a *app) drawCorner(w *overlayWindow, side string, p *ui.Painter, r ui.Rect) {
	const thick, long, tall = 3, 14, 10
	col := rgba(a.cfg.Color, 0.6)
	if w.role == "spectrum" {
		col = spectrumColor(a.cfg.SpectrumColor, 0.6)
	}
	x, y, up := r.X+1, r.Y+1, r.Y+1
	lx := x
	if strings.HasSuffix(side, "right") {
		x, lx = r.X+r.W-1-thick, r.X+r.W-1-long
	}
	if strings.HasPrefix(side, "bottom") {
		y, up = r.Y+r.H-1-thick, r.Y+r.H-1-tall
	}
	p.Fill(ui.Rect{X: lx, Y: y, W: long, H: thick}, col, 1.5)
	p.Fill(ui.Rect{X: x, Y: up, W: thick, H: tall}, col, 1.5)
}

// resizedBounds is the window after dragging one edge or corner by (dx, dy)
// from where the drag d started. The opposite edges stay where they were.
func resizedBounds(d *resizeDrag, dx, dy float64, clampW, clampH func(int) int) position.Rect {
	b := position.Rect{X: d.startX, Y: d.startY, W: d.startWidth, H: d.startHeight}
	// A clamp takes 0 for unset, which a drag past the other edge isn't.
	grow := func(start int, by float64, clamp func(int) int) int {
		return clamp(max(start+int(math.Round(by)), 1))
	}
	if strings.HasSuffix(d.side, "left") {
		b.W = grow(d.startWidth, -dx, clampW)
		b.X = d.startX + d.startWidth - b.W
	} else if strings.HasSuffix(d.side, "right") {
		b.W = grow(d.startWidth, dx, clampW)
	}
	if strings.HasPrefix(d.side, "top") {
		b.H = grow(d.startHeight, -dy, clampH)
		b.Y = d.startY + d.startHeight - b.H
	} else if strings.HasPrefix(d.side, "bottom") {
		b.H = grow(d.startHeight, dy, clampH)
	}
	return b
}

// resizeBadge is what the size badge says while side is dragged.
func resizeBadge(side string) string {
	switch side {
	case "left", "right":
		return badgeWidth
	case "top", "bottom":
		return badgeHeight
	default:
		return badgeBoth
	}
}
