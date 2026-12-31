package main

import (
	"testing"
	"time"

	"ypm-plugin-desktop-lyrics/internal/position"
	"ypm-plugin-desktop-lyrics/internal/protocol"
)

// One edge at a time, as the tests of the edges in main_test.go ask for it.

func dragged(side string, w, h int, dx, dy float64, clampW, clampH func(int) int) position.Rect {
	return resizedBounds(&resizeDrag{side: side, startWidth: w, startHeight: h}, dx, dy, clampW, clampH)
}

func asIs(n int) int { return n }

func resizedWidth(start int, dx float64) int {
	return dragged("right", start, 51, dx, 0, position.ClampWidth, asIs).W
}

func resizedLeft(start int, dx float64) int {
	return dragged("left", start, 51, dx, 0, position.ClampWidth, asIs).W
}

func resizedSpectrumWidth(start int, dx float64) int {
	return dragged("right", start, 36, dx, 0, position.ClampSpectrumWidth, asIs).W
}

func resizedSpectrumLeft(start int, dx float64) int {
	return dragged("left", start, 36, dx, 0, position.ClampSpectrumWidth, asIs).W
}

func resizedBottomHeight(start int, dy float64, clamp func(int) int) int {
	return dragged("bottom", 640, start, 0, dy, asIs, clamp).H
}

func resizedTopHeight(start int, dy float64, clamp func(int) int) int {
	return dragged("top", 640, start, 0, dy, asIs, clamp).H
}

func TestCornerDragResizesBothWaysAndKeepsTheOppositeCorner(t *testing.T) {
	clampH := func(n int) int { return clampLyricsHeight(n, protocol.Config{}.Normalize()) }
	start := resizeDrag{startX: 100, startY: 200, startWidth: 640, startHeight: 60}
	for _, tc := range []struct {
		side   string
		dx, dy float64
		want   position.Rect
	}{
		{"bottom-right", 50, 20, position.Rect{X: 100, Y: 200, W: 690, H: 80}},
		{"bottom-left", 50, 20, position.Rect{X: 150, Y: 200, W: 590, H: 80}},
		{"top-right", 50, 20, position.Rect{X: 100, Y: 220, W: 690, H: 40}},
		{"top-left", -50, -20, position.Rect{X: 50, Y: 180, W: 690, H: 80}},
		// At the least size the window stops instead of sliding along.
		{"top-left", 5000, 5000, position.Rect{X: 100 + 640 - position.MinWidth, Y: 200 + 60 - 35, W: position.MinWidth, H: 35}},
		// A width of exactly 0 is not "unset", which would be the default one.
		{"bottom-left", 640, 0, position.Rect{X: 100 + 640 - position.MinWidth, Y: 200, W: position.MinWidth, H: 60}},
		// An edge changes one way only, however the pointer strays.
		{"right", 50, 20, position.Rect{X: 100, Y: 200, W: 690, H: 60}},
		{"top", 50, -20, position.Rect{X: 100, Y: 180, W: 640, H: 80}},
	} {
		d := start
		d.side = tc.side
		if got := resizedBounds(&d, tc.dx, tc.dy, position.ClampWidth, clampH); got != tc.want {
			t.Errorf("%s by (%v, %v) = %+v, want %+v", tc.side, tc.dx, tc.dy, got, tc.want)
		}
	}
}

func TestResizeBadgeNamesWhatChanges(t *testing.T) {
	for side, want := range map[string]string{"left": badgeWidth, "right": badgeWidth, "top": badgeHeight, "bottom": badgeHeight, "top-left": badgeBoth, "bottom-right": badgeBoth} {
		if got := resizeBadge(side); got != want {
			t.Errorf("resizeBadge(%q) = %q, want %q", side, got, want)
		}
	}
}

func TestUnlockButtonShowsAfterRestingOnTheWindow(t *testing.T) {
	var g hoverGate
	at := time.Unix(100, 0)
	step := func(inside bool, after time.Duration, shown bool) {
		t.Helper()
		at = at.Add(after)
		before := g.shown
		if changed := g.step(inside, at); g.shown != shown || changed != (before != shown) {
			t.Errorf("shown %v (changed %v), want %v", g.shown, changed, shown)
		}
	}
	// Passing over it, twice, doesn't add up to a rest.
	step(true, 0, false)
	step(true, hoverDwell-time.Millisecond, false)
	step(false, time.Millisecond, false)
	step(true, time.Millisecond, false)
	step(true, hoverDwell/2, false)
	step(true, hoverDwell/2, true)
	// Slipping off for a moment keeps the button.
	step(false, time.Millisecond, true)
	step(false, hoverLinger/2, true)
	step(true, time.Millisecond, true)
	step(false, time.Millisecond, true)
	step(false, hoverLinger-time.Millisecond, true)
	step(false, time.Millisecond, false)
	step(true, time.Millisecond, false)
}

func TestLockButtonAndSettingShareTheLock(t *testing.T) {
	a := newApp(t.TempDir())
	config := func(locked bool, size int) {
		a.apply(protocol.Message{Kind: "config", Config: protocol.Config{Locked: locked, FontSize: size}.Normalize()})
	}
	expect := func(locked bool, when string) {
		t.Helper()
		if a.cfg.Locked != locked || a.locked.Get() != locked || a.lyr.watchHover.Load() != locked || a.spec.watchHover.Load() != locked {
			t.Errorf("%s: locked %v, want %v", when, a.cfg.Locked, locked)
		}
	}
	config(true, 28)
	expect(true, "at the start")
	a.showUnlock(a.lyr, true)
	a.toggleLock()
	expect(false, "after the unlock button")
	if a.lyr.unlockShown.Get() {
		t.Error("the unlock button still shows")
	}
	config(true, 30)
	expect(false, "after another setting changed")
	config(false, 30)
	expect(false, "after the setting was ticked too")
	a.toggleLock()
	expect(true, "after the lock button")
	config(false, 32)
	expect(true, "after another setting changed again")
	config(true, 32)
	expect(true, "after the setting was unticked")
	config(false, 32)
	expect(false, "after the setting was ticked again")
}

func TestUnlockButtonNeedsALockedWindow(t *testing.T) {
	a := newApp(t.TempDir())
	a.apply(protocol.Message{Kind: "config", Config: protocol.Config{Locked: false}.Normalize()})
	a.showUnlock(a.lyr, true) // the cursor rested there just before it unlocked
	if a.lyr.unlockShown.Get() {
		t.Error("shows an unlock button while unlocked")
	}
}

func TestLockButtonStaysInsideTheWindow(t *testing.T) {
	a := newApp(t.TempDir())
	for _, lang := range []string{"zh-CN", "en"} {
		a.cfg.Lang = lang
		for _, w := range []*overlayWindow{a.lyr, a.spec} {
			w.width, w.height = w.clampWidth(1), minSpectrumH
			b := a.lockButtonRect(w)
			if b.X < cornerW || b.Right() > w.width-cornerW || b.Y < 0 || b.Bottom() > w.height {
				t.Errorf("%s %s: button at %+v in %dx%d", lang, w.role, b, w.width, w.height)
			}
		}
	}
}

func TestLinesDontFadeUnderTheButtons(t *testing.T) {
	a := newApp(t.TempDir())
	a.cfg.Locked = true
	if a.controlsShown(a.lyr) {
		t.Error("a locked window shows controls")
	}
	a.showUnlock(a.lyr, true)
	if !a.controlsShown(a.lyr) || a.controlsShown(a.spec) {
		t.Error("the unlock button is not told apart by window")
	}
	a.cfg.Locked = false
	if !a.controlsShown(a.spec) {
		t.Error("an unlocked window shows no controls")
	}
}
