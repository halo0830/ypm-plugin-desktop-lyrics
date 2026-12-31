// Command ypm-desktop-lyrics is the companion overlay for the YesPlayMusic
// desktop-lyrics plugin. It reads newline-delimited JSON on stdin (protocol v1)
// and draws two independent transparent, topmost windows: the lyrics window
// (original and translation aligned to its two ends, or one centred) and the
// optional spectrum window (its own place, width and color).
package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ypm-plugin-desktop-lyrics/internal/lyrics"
	"ypm-plugin-desktop-lyrics/internal/overlay"
	"ypm-plugin-desktop-lyrics/internal/position"
	"ypm-plugin-desktop-lyrics/internal/protocol"
	"ypm-plugin-desktop-lyrics/internal/spectrum"
	"ypm-plugin-desktop-lyrics/internal/timeline"
	"ypm-plugin-desktop-lyrics/internal/wasapi"
)

const (
	windowTitle   = "YPM Desktop Lyrics Overlay"
	spectrumTitle = "YPM Desktop Spectrum Overlay"
	fastTick      = 33 * time.Millisecond
	dualTick      = 25 * time.Millisecond
	specTick      = 50 * time.Millisecond
	slowTick      = 200 * time.Millisecond
	staticTick    = 800 * time.Millisecond
	minWakeGap    = 10 * time.Millisecond
	fadeTick      = 16 * time.Millisecond
	raiseEvery    = 800 * time.Millisecond
	saveEvery     = 500 * time.Millisecond
	gripW         = 14
	gripH         = 10
	heightBarW    = 36
	heightBarH    = 4
	contentPadX   = 10
	contentPadY   = 8
	// Default heights. Both windows can be resized; the spectrum window keeps
	// 4 DIP top/bottom padding inside whatever height the user drags.
	spectrumWindowH = 36
	minSpectrumH    = 28
	maxSpectrumH    = 600
	maxLyricsH      = 400
	spectrumPadX    = 4
	spectrumPadY    = 4
	spectrumBarH    = 28
	spectrumGap     = 16
	textGap         = 10
	captureRetry    = 2 * time.Second
	fadeInDuration  = 220 * time.Millisecond
	fadeOutDuration = 140 * time.Millisecond
	lineOutDuration = 120 * time.Millisecond
	lineInDuration  = 200 * time.Millisecond
)

// pendingLyric is a lyric line waiting for the old line to finish fading out.
type pendingLyric struct {
	mainText, subText     string
	mainTiming, subTiming []lyrics.RuneTiming
}

// overlayWindow is the per-window state shared by the lyrics window and the
// separate spectrum window: place and width persistence, visibility, the
// current side-resize drag and the temporary width badge.
type overlayWindow struct {
	role     string // "lyrics" or "spectrum"
	title    string
	win      *mygo.Window
	store    *position.Store
	width    int
	height   int
	saved    position.Saved
	hasSaved bool
	// hasCustomHeight means the user dragged this window's height; without it
	// the lyrics window follows heightFor(fontSize).
	hasCustomHeight bool

	// visible is whether the native window is currently shown; wantVisible is
	// the logical target (fading out keeps visible true until opacity reaches 0).
	visible     bool
	wantVisible bool
	hwnd        uintptr
	opacity     float64
	fadeActive  bool
	fadeFrom    float64
	fadeTo      float64
	fadeStart   time.Time
	fadeDur     time.Duration
	lineOut     bool
	linePending *pendingLyric

	resize     *resizeDrag
	badgeOn    bool
	badgeMode  string // "both", "width" or "height"
	badgeTimer *time.Timer

	elsReady bool
	rootEl   ui.Element
	canvasEl ui.Element

	saveTimer *time.Timer
}

func (w *overlayWindow) clampWidth(n int) int { return w.store.ClampWidth(n) }

type app struct {
	dataDir string
	lyr     *overlayWindow
	spec    *overlayWindow
	cfg     protocol.Config

	hasState bool
	state    protocol.State
	anchor   timeline.Anchor
	lyrics   lyrics.View
	loading  bool

	// What the custom painter draws. Only touched on the main thread.
	mainText   string
	subText    string
	mainTiming []lyrics.RuneTiming
	subTiming  []lyrics.RuneTiming
	layoutSig  *ui.Signal[int]
	locked     *ui.Signal[bool]

	// Cached TextLayouts for the lyrics canvas.
	cacheValid             bool
	cacheMainText          string
	cacheSubText           string
	cacheFontSize          float32
	cacheWidth             float32
	cacheMain              *ui.TextLayout
	cacheSub               *ui.TextLayout
	cacheMainX, cacheMainY float32
	cacheSubX, cacheSubY   float32

	// Karaoke timings are recomputed only when the lyric line, lyric data,
	// translation mode or karaoke switch changes, not on every 30 fps frame.
	lyricsGen      uint64
	timingsValid   bool
	timingsGen     uint64
	timingsLine    int
	timingsMode    string
	timingsKaraoke bool
	timingsMain    []lyrics.RuneTiming
	timingsSub     []lyrics.RuneTiming

	// Lyric animation gating. While no rune is actively sweeping, the UI wakes
	// only at the next rune/line start (or at the static maintenance tick).
	karaokeWasActive bool
	karaokeNextAt    time.Time

	lastRaise  time.Time
	lastRender time.Time
	// framePhase cycles through the four dual-window animation slots while both
	// the karaoke sweep and the spectrum are animating.
	framePhase uint8

	// Spectrum capture and the latest bars copied for painting.
	capture          *wasapi.Capture
	captureStarting  bool
	captureErrLogged bool
	nextCaptureTry   time.Time
	bands            []float32
	// Cached spectrum inputs last painted by tick. While both the bars and
	// highlight levels stay identical, repainting would draw the same frame.
	spectrumDrawn   bool
	drawnBands      [spectrum.Bands]float32
	drawnHighlights [spectrum.Bands]float32
	// Effective painter scale, recorded by drawSpectrum for tick's pixel
	// quantization. The painter reads these snapped values, not the raw bars.
	specScale     float32
	specMaxH      float32
	fadeScheduled bool
	// Random highlight effect for the spectrum window. Updated on the UI
	// thread in tick; drawSpectrum only reads highlights.
	highlighter  *spectrum.Highlighter
	highlights   []float32
	specBars     [spectrum.Bands]float32
	specHi       [spectrum.Bands]float32
	lastSpecTick time.Time
	// Adaptive UI tick: tickGap is written on the UI thread and read by the
	// timer goroutine; tickWake nudges that goroutine when the gap shrinks.
	tickGap  atomic.Int64
	tickWake chan struct{}

	// Palette parsed once per config change instead of once per frame.
	textR, textG, textB       uint8
	specR, specG, specB       uint8
	specHiR, specHiG, specHiB uint8
}

// resizeDrag is one press-drag-release on a side grip. side is "left" or
// "right"; dragging left keeps the right edge fixed and moves the left edge.
type resizeDrag struct {
	side                       string
	startWidth, startX         int
	startHeight, startY        int
	startScreenX, startScreenY float64
}

func newApp(dataDir string) *app {
	cfg := protocol.Config{Locked: true, Karaoke: true, Lang: "zh-CN"}.Normalize()
	a := &app{
		dataDir: dataDir,
		lyr: &overlayWindow{
			role:    "lyrics",
			title:   windowTitle,
			store:   position.NewStore(dataDir),
			width:   position.DefaultWidth,
			height:  heightFor(cfg),
			opacity: 1,
		},
		spec: &overlayWindow{
			role:    "spectrum",
			title:   spectrumTitle,
			store:   position.NewSpectrumStore(dataDir),
			width:   position.DefaultSpectrumWidth,
			height:  spectrumWindowH,
			opacity: 1,
		},
		cfg:         cfg,
		layoutSig:   ui.NewSignal(0),
		locked:      ui.NewSignal(true),
		bands:       make([]float32, spectrum.Bands),
		highlighter: spectrum.NewHighlighter(time.Now().UnixNano()),
		highlights:  make([]float32, spectrum.Bands),
		specScale:   1,
		tickWake:    make(chan struct{}, 1),
	}
	a.tickGap.Store(int64(slowTick))
	a.refreshPalette()
	return a
}

// mainLineHeight is the height of the lyric row in DIP (the translation
// shares its row and never adds height of its own).
func mainLineHeight(cfg protocol.Config) float32 {
	return float32(math.Round(float64(cfg.MainSize() * 1.25)))
}

// heightFor is the default lyrics window height: vertical padding plus the
// main line. Once the user drags the height, the stored height is used instead.
func heightFor(cfg protocol.Config) int {
	return int(math.Round(float64(16 + mainLineHeight(cfg))))
}

func spectrumWindowHeight() int { return spectrumWindowH }

// clampLyricsHeight keeps a dragged lyric height between the current line
// height (so text is never clipped) and maxLyricsH.
func clampLyricsHeight(h int, cfg protocol.Config) int {
	minH, maxH := int(mainLineHeight(cfg)), maxLyricsH
	if h < minH {
		return minH
	}
	if h > maxH {
		return maxH
	}
	return h
}

func clampSpectrumHeight(h int) int {
	if h <= 0 {
		return spectrumWindowH
	}
	if h < minSpectrumH {
		return minSpectrumH
	}
	if h > maxSpectrumH {
		return maxSpectrumH
	}
	return h
}

// resizedBottomHeight / resizedTopHeight apply a vertical drag: bottom grows
// downward with the top fixed; top grows upward with the bottom fixed.
func resizedBottomHeight(startHeight int, dy float64, clamp func(int) int) int {
	return clamp(startHeight + int(math.Round(dy)))
}

func resizedTopHeight(startHeight int, dy float64, clamp func(int) int) int {
	return clamp(startHeight - int(math.Round(dy)))
}

func rgba(hex string, alpha float32) s.Color {
	hex = protocol.NormalizeColor(hex)
	v, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		v = 0xFFFFFF
	}
	return s.RGBA(uint8(v>>16), uint8(v>>8), uint8(v), alpha)
}

func spectrumColor(hex string, alpha float32) s.Color {
	if r, g, b, ok := parseHexRGB(hex); ok {
		return s.RGBA(r, g, b, alpha)
	}
	return s.RGBA(0x8F, 0xD3, 0xFF, alpha)
}

func parseHexRGB(hex string) (r, g, b uint8, ok bool) {
	hex = strings.TrimSpace(hex)
	if len(hex) != 7 || hex[0] != '#' {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(v >> 16), uint8(v >> 8), uint8(v), true
}

func highlightMix(c uint8) uint8 {
	return uint8(math.Round(float64(c) + (255-float64(c))*0.72))
}

// refreshPalette parses the configured colors after a config change. Drawing
// code then builds colors from these bytes without parsing hex on every frame.
func (a *app) refreshPalette() {
	r, g, b, ok := parseHexRGB(a.cfg.Color)
	if !ok {
		r, g, b = 0xFF, 0xFF, 0xFF
	}
	a.textR, a.textG, a.textB = r, g, b
	sr, sg, sb, ok := parseHexRGB(a.cfg.SpectrumColor)
	if !ok {
		sr, sg, sb = 0x8F, 0xD3, 0xFF
	}
	a.specR, a.specG, a.specB = sr, sg, sb
	a.specHiR, a.specHiG, a.specHiB = highlightMix(sr), highlightMix(sg), highlightMix(sb)
}

func bandsEqual(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

const highlightQuantSteps = 32

// spectrumBarValue snaps a normalized bar height to whole device pixels so
// changes smaller than a pixel do not cause a full-window repaint. contentH is
// the spectrum content height in DIP and scale is device pixels per DIP.
func spectrumBarValue(v, contentH, scale float32) float32 {
	if v < 0 || math.IsNaN(float64(v)) {
		v = 0
	} else if v > 1 {
		v = 1
	}
	if contentH <= 2 || scale <= 0 {
		return v
	}
	bh := 2 + v*(contentH-2)
	px := math.Round(float64(bh * scale))
	minPx := math.Round(float64(2 * scale))
	maxPx := math.Round(float64(contentH * scale))
	if px < minPx {
		px = minPx
	}
	if px > maxPx {
		px = maxPx
	}
	out := float32((px/float64(scale) - 2) / float64(contentH-2))
	if out < 0 {
		out = 0
	} else if out > 1 {
		out = 1
	}
	return out
}

// spectrumHighlightValue snaps the highlight level to 1/32 steps. Alpha changes
// below that are imperceptible but would otherwise repaint every fade frame.
func spectrumHighlightValue(h float32) float32 {
	if h < 0 || math.IsNaN(float64(h)) {
		return 0
	}
	if h > 1 {
		h = 1
	}
	return float32(math.Round(float64(h*highlightQuantSteps))) / highlightQuantSteps
}

func displays() []position.Rect {
	out := []position.Rect{}
	for _, d := range mygo.Screen.Displays() {
		out = append(out, position.Rect{X: d.Bounds.X, Y: d.Bounds.Y, W: d.Bounds.Width, H: d.Bounds.Height})
	}
	return out
}

func primaryWorkArea() position.Rect {
	d := mygo.Screen.PrimaryDisplay()
	return position.Rect{X: d.WorkArea.X, Y: d.WorkArea.Y, W: d.WorkArea.Width, H: d.WorkArea.Height}
}

func (a *app) initialPosition(w, h int) position.Point {
	if a.lyr.hasSaved {
		q, _ := position.Clamp(a.lyr.saved.Point, w, h, displays(), 24)
		return q
	}
	p := position.Default(w, h, primaryWorkArea(), 96)
	q, _ := position.Clamp(p, w, h, displays(), 24)
	return q
}

// defaultSpectrumPosition puts the first spectrum window to the right of the
// lyrics window, vertically centred on it, and pulls it inside that display.
func defaultSpectrumPosition(lp position.Point, lyricsW, lyricsH, specW, specH int, ds []position.Rect) position.Point {
	p := position.Point{X: lp.X + lyricsW + spectrumGap, Y: lp.Y + (lyricsH-specH)/2}
	if len(ds) == 0 {
		return p
	}
	// The display showing most of the lyrics window owns the default place.
	d := ds[0]
	bestArea := -1
	for _, dd := range ds {
		ox := min(lp.X+lyricsW, dd.Right()) - max(lp.X, dd.X)
		oy := min(lp.Y+lyricsH, dd.Bottom()) - max(lp.Y, dd.Y)
		area := max(ox, 0) * max(oy, 0)
		if area > bestArea {
			bestArea = area
			d = dd
		}
	}
	if p.X+specW > d.Right()-8 {
		p.X = d.Right() - 8 - specW
	}
	if p.X < d.X+8 {
		p.X = d.X + 8
	}
	loY, hiY := d.Y+8, d.Bottom()-8-specH
	if hiY < loY {
		hiY = loY
	}
	p.Y = min(max(p.Y, loY), hiY)
	return p
}

func (a *app) initialSpecPosition(w, h int) position.Point {
	ds := displays()
	if a.spec.hasSaved {
		q, _ := position.Clamp(a.spec.saved.Point, w, h, ds, 24)
		return q
	}
	lp := a.initialPosition(a.lyr.width, a.lyr.height)
	p := defaultSpectrumPosition(lp, a.lyr.width, a.lyr.height, w, h, ds)
	q, _ := position.Clamp(p, w, h, ds, 24)
	return q
}

func (a *app) saveWindow(w *overlayWindow) {
	// Windows parks a minimized window at (-32000, -32000). Saving that would
	// bring the window back with only its corner on the screen.
	if w.win == nil || w.win.IsMinimized() {
		return
	}
	x, y := w.win.Position()
	if err := w.store.SaveSized(position.Point{X: x, Y: y}, w.width, w.height); err != nil {
		log.Printf("save %s position: %v", w.role, err)
	}
}

func (a *app) loadSaved() {
	if saved, err := a.lyr.store.Load(); err == nil {
		a.lyr.saved = saved
		a.lyr.hasSaved = true
		a.lyr.width = a.lyr.store.ClampWidth(saved.Width)
		if saved.Height > 0 {
			a.lyr.height = clampLyricsHeight(saved.Height, a.cfg)
			a.lyr.hasCustomHeight = true
		} else {
			a.lyr.height = heightFor(a.cfg)
		}
	}
	if saved, err := a.spec.store.Load(); err == nil {
		a.spec.saved = saved
		a.spec.hasSaved = true
		a.spec.width = a.spec.store.ClampWidth(saved.Width)
		a.spec.height = clampSpectrumHeight(saved.Height)
	}
}

// ---- width geometry and width badges ----

func resizedWidth(startWidth int, dx float64) int {
	return position.ClampWidth(startWidth + int(math.Round(dx)))
}

func resizedLeft(startWidth int, dx float64) int {
	return position.ClampWidth(startWidth - int(math.Round(dx)))
}

func resizedSpectrumWidth(startWidth int, dx float64) int {
	return position.ClampSpectrumWidth(startWidth + int(math.Round(dx)))
}

func resizedSpectrumLeft(startWidth int, dx float64) int {
	return position.ClampSpectrumWidth(startWidth - int(math.Round(dx)))
}

func (a *app) repaintWindow(w *overlayWindow) {
	if !w.elsReady {
		return
	}
	if w.role == "spectrum" {
		a.spectrumDrawn = false
	}
	w.rootEl.Repaint()
	w.canvasEl.Repaint()
}

const (
	badgeBoth   = "both"
	badgeWidth  = "width"
	badgeHeight = "height"
)

func (a *app) showBadge(w *overlayWindow, on bool, mode string) {
	if w.badgeTimer != nil {
		w.badgeTimer.Stop()
		w.badgeTimer = nil
	}
	w.badgeOn = on
	if mode != "" {
		w.badgeMode = mode
	}
	if w.elsReady {
		w.rootEl.Repaint()
	}
}

func (a *app) hideBadgeSoon(w *overlayWindow) {
	if w.badgeTimer != nil {
		w.badgeTimer.Stop()
	}
	w.badgeTimer = time.AfterFunc(900*time.Millisecond, func() {
		if w.win != nil {
			w.win.Update(func() {
				if w.resize == nil {
					a.showBadge(w, false, "")
				}
			})
		}
	})
}

func (a *app) onGripHover(w *overlayWindow, in bool) {
	if a.cfg.Locked {
		return
	}
	if in {
		// While dragging, the resize handler owns the badge mode: a window that
		// grows under the cursor can re-enter the grip and fire hover again.
		if w.resize == nil {
			a.showBadge(w, true, badgeBoth)
		}
	} else if w.resize == nil {
		a.showBadge(w, false, "")
	}
}

func (a *app) onGripMove(w *overlayWindow) {
	if a.cfg.Locked || w.resize != nil {
		return
	}
	a.showBadge(w, true, badgeBoth)
	a.hideBadgeSoon(w)
}

func (a *app) onResizePointer(w *overlayWindow, side string, ev ui.PointerEvent) {
	if w.win == nil || a.cfg.Locked {
		return
	}
	x, y := w.win.Position()
	screenX := float64(x) + float64(ev.Window.X)
	screenY := float64(y) + float64(ev.Window.Y)
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		w.resize = &resizeDrag{
			side:         side,
			startWidth:   w.width,
			startX:       x,
			startHeight:  w.height,
			startY:       y,
			startScreenX: screenX,
			startScreenY: screenY,
		}
		mode := badgeWidth
		if side == "top" || side == "bottom" {
			mode = badgeHeight
		}
		a.showBadge(w, true, mode)
	case ui.PointerMove:
		if w.resize == nil {
			return
		}
		d := w.resize
		if side == "top" || side == "bottom" {
			dy := screenY - d.startScreenY
			var newH int
			if w.role == "spectrum" {
				if side == "top" {
					newH = resizedTopHeight(d.startHeight, dy, clampSpectrumHeight)
				} else {
					newH = resizedBottomHeight(d.startHeight, dy, clampSpectrumHeight)
				}
			} else {
				clamp := func(n int) int { return clampLyricsHeight(n, a.cfg) }
				if side == "top" {
					newH = resizedTopHeight(d.startHeight, dy, clamp)
				} else {
					newH = resizedBottomHeight(d.startHeight, dy, clamp)
				}
			}
			newY := y
			if side == "top" {
				newY = d.startY + (d.startHeight - newH)
			}
			if newH != w.height || newY != y {
				w.height = newH
				w.hasCustomHeight = true
				w.win.SetSize(w.width, newH)
				if newY != y {
					w.win.SetPosition(x, newY)
				}
				a.layoutSig.Set(a.layoutSig.Get() + 1)
				a.repaintWindow(w)
				a.showBadge(w, true, badgeHeight)
			}
			return
		}
		dx := screenX - d.startScreenX
		var newW int
		if w.role == "spectrum" {
			if side == "left" {
				newW = resizedSpectrumLeft(d.startWidth, dx)
			} else {
				newW = resizedSpectrumWidth(d.startWidth, dx)
			}
		} else {
			if side == "left" {
				newW = resizedLeft(d.startWidth, dx)
			} else {
				newW = resizedWidth(d.startWidth, dx)
			}
		}
		newW = w.clampWidth(newW)
		newX := x
		if side == "left" {
			newX = d.startX + (d.startWidth - newW)
		}
		if newW != w.width || newX != x {
			w.width = newW
			w.win.SetSize(newW, w.height)
			if newX != x {
				w.win.SetPosition(newX, y)
			}
			a.layoutSig.Set(a.layoutSig.Get() + 1)
			a.repaintWindow(w)
			a.showBadge(w, true, badgeWidth)
		}
	case ui.PointerRelease, ui.PointerCancel:
		if w.resize == nil {
			return
		}
		w.resize = nil
		a.saveWindow(w)
		a.hideBadgeSoon(w)
	}
}

// ---- spectrum capture ----

func (a *app) stopCapture() {
	if a.capture != nil {
		cap := a.capture
		a.capture = nil
		cap.Stop()
	}
	for i := range a.bands {
		a.bands[i] = 0
	}
	a.resetHighlights()
}

// resetHighlights clears the random spectrum highlight and its animation so
// no highlight is left behind while capture is stopped (paused, silent track
// changes, spectrum hidden, etc.).
func (a *app) resetHighlights() {
	if a.highlighter != nil {
		a.highlighter.Reset()
	}
	for i := range a.highlights {
		a.highlights[i] = 0
	}
	for i := range a.specBars {
		a.specBars[i], a.specHi[i] = 0, 0
	}
	a.lastSpecTick = time.Time{}
	a.spectrumDrawn = false
}

// updateCapture starts or stops loopback capture according to the settings
// and playback; it runs on the main thread.
func (a *app) updateCapture() {
	desired := a.captureDesired()
	if !desired {
		if a.capture != nil {
			a.stopCapture()
			a.repaintWindow(a.spec)
		}
		return
	}
	if a.capture != nil {
		return
	}
	if a.captureStarting || time.Now().Before(a.nextCaptureTry) {
		return
	}
	a.captureStarting = true
	go func() {
		cap, err := wasapi.Start()
		if a.lyr.win == nil {
			return
		}
		a.lyr.win.Update(func() {
			a.captureStarting = false
			if err != nil {
				if !a.captureErrLogged {
					log.Printf("spectrum: loopback capture unavailable: %v", err)
					a.captureErrLogged = true
				}
				a.nextCaptureTry = time.Now().Add(captureRetry)
				a.repaintWindow(a.spec)
				return
			}
			if !a.captureDesired() {
				cap.Stop()
				return
			}
			a.capture = cap
			a.refreshTickGap()
			go func() {
				<-cap.Done()
				if a.lyr.win == nil {
					return
				}
				a.lyr.win.Update(func() {
					if a.capture != cap {
						return
					}
					a.capture = nil
					for i := range a.bands {
						a.bands[i] = 0
					}
					a.resetHighlights()
					a.refreshTickGap()
					if err := cap.Err(); err != nil && !a.captureErrLogged {
						log.Printf("spectrum: capture stopped: %v", err)
						a.captureErrLogged = true
					}
					a.nextCaptureTry = time.Now().Add(captureRetry)
					a.repaintWindow(a.spec)
				})
			}()
		})
	}()
}

func (a *app) captureDesired() bool {
	return a.cfg.Spectrum && a.spec.wantVisible && a.hasState && a.state.Track != nil && a.anchor.Playing
}

// ---- painting ----

// fitTextWidths gives the widths to shape the original and translation with
// when both are shown. It keeps their natural widths when they fit with gap;
// otherwise it shares width-gap in proportion to their natural widths, each
// side at least 30 percent, and reports fits=false so both get an ellipsis.
func fitTextWidths(width, natMain, natSub, gap float32) (mainW, subW float32, fits bool) {
	if natMain+gap+natSub <= width {
		return natMain, natSub, true
	}
	avail := max(width-gap, 0)
	total := natMain + natSub
	if total <= 0 {
		return avail / 2, avail / 2, false
	}
	mainW = avail * natMain / total
	minW := avail * 0.3
	if mainW < minW {
		mainW = minW
	}
	if avail-mainW < minW {
		mainW = avail - minW
	}
	return mainW, avail - mainW, false
}

// textXPositions places the two texts inside width: with both shown the
// original hugs the left edge and the translation the right edge; with only
// one shown it is centred. Widths are the shaped widths.
func textXPositions(width, mainW, subW float32) (mainX, subX float32) {
	switch {
	case mainW > 0 && subW > 0:
		return 0, width - subW
	case mainW > 0:
		return (width - mainW) / 2, 0
	default:
		return 0, (width - subW) / 2
	}
}

func (a *app) ensureTextLayouts(width float32) {
	m := a.cfg.MainSize()
	if a.cacheValid && a.cacheMainText == a.mainText && a.cacheSubText == a.subText && a.cacheFontSize == m && a.cacheWidth == width {
		return
	}
	a.cacheValid = true
	a.cacheMainText, a.cacheSubText = a.mainText, a.subText
	a.cacheFontSize, a.cacheWidth = m, width
	attrsMain := s.Of(s.FontSize(m), s.FontWeight(s.Bold), s.MaxLines(1), s.FixedLineHeight(m*1.25))
	sub := a.cfg.TranslationSize()
	attrsSub := s.Of(s.FontSize(sub), s.FontWeight(s.Medium), s.MaxLines(1), s.FixedLineHeight(sub*1.25))
	a.cacheMain, a.cacheSub = nil, nil
	if width < 1 {
		return
	}
	gap := float32(textGap)
	switch {
	case a.mainText == "":
		l := ui.ShapeText(a.subText, attrsSub, width)
		a.cacheSub = l
		a.cacheSubX = (width - l.Width) / 2
	case a.subText == "":
		l := ui.ShapeText(a.mainText, attrsMain, width)
		a.cacheMain = l
		a.cacheMainX, _ = textXPositions(width, l.Width, 0)
	default:
		// Both are shown: original is left-aligned, translation right-aligned.
		natM := ui.ShapeText(a.mainText, attrsMain, 0)
		natS := ui.ShapeText(a.subText, attrsSub, 0)
		mw, sw, fits := fitTextWidths(width, natM.Width, natS.Width, gap)
		if fits {
			a.cacheMain, a.cacheSub = natM, natS
		} else {
			a.cacheMain = ui.ShapeText(a.mainText, attrsMain, mw)
			a.cacheSub = ui.ShapeText(a.subText, attrsSub, sw)
		}
		a.cacheMainX, a.cacheSubX = textXPositions(width, a.cacheMain.Width, a.cacheSub.Width)
	}
	mainH := mainLineHeight(a.cfg)
	if a.cacheMain != nil {
		a.cacheMainY = (mainH - a.cacheMain.Height) / 2
	}
	if a.cacheSub != nil {
		a.cacheSubY = (mainH - a.cacheSub.Height) / 2
	}
}

func (a *app) drawText(p *ui.Painter, r ui.Rect) {
	// The canvas spans the whole window; apply the horizontal padding and the
	// unlocked grip inset here, so the two text edges are exact regardless of
	// how the layout engine positions a padded row.
	left := float32(contentPadX)
	if !a.cfg.Locked {
		left += gripW
	}
	contentW := max(r.W-2*left, 0)
	top := (r.H - mainLineHeight(a.cfg)) / 2
	a.ensureTextLayouts(contentW)
	ox, oy := r.X+left, r.Y+top
	textColor := s.RGBA(a.textR, a.textG, a.textB, 1)
	shadowA := s.RGBA(0, 0, 0, 0.50)
	shadowB := s.RGBA(0, 0, 0, 0.35)
	drawShadows := func(l *ui.TextLayout, x, y float32) {
		if l == nil {
			return
		}
		p.TextColored(l, x, y+1, shadowA, nil)
		p.TextColored(l, x, y+2, shadowB, nil)
	}
	drawShadows(a.cacheMain, ox+a.cacheMainX, oy+a.cacheMainY)
	drawShadows(a.cacheSub, ox+a.cacheSubX, oy+a.cacheSubY)
	pos := a.anchor.PositionAt(time.Now().UnixMilli())
	if a.cacheMain != nil {
		p.TextColored(a.cacheMain, ox+a.cacheMainX, oy+a.cacheMainY, textColor, a.karaokeColorAt(a.mainTiming, pos))
	}
	if a.cacheSub != nil {
		p.TextColored(a.cacheSub, ox+a.cacheSubX, oy+a.cacheSubY, textColor, a.karaokeColorAt(a.subTiming, pos))
	}
}

// karaokeColorAt gives the per-rune colour function for one timed line: runes
// not sung yet are dim, sung runes use the full font colour, and the rune at
// the play position blends between the two. nil means draw the line plainly.
func (a *app) karaokeColorAt(timings []lyrics.RuneTiming, pos int64) func(int) (s.Color, bool) {
	if !a.cfg.Karaoke || len(timings) == 0 {
		return nil
	}
	textColor := s.RGBA(a.textR, a.textG, a.textB, 1)
	base := s.RGBA(a.textR, a.textG, a.textB, 0.40)
	return func(i int) (s.Color, bool) {
		if i < 0 || i >= len(timings) {
			return base, true
		}
		t := timings[i]
		if t.Start == 0 && t.End == 0 {
			return textColor, true
		}
		if pos >= t.End {
			return textColor, true
		}
		if pos <= t.Start {
			return base, true
		}
		f := float32(pos-t.Start) / float32(t.End-t.Start)
		return s.RGBA(a.textR, a.textG, a.textB, 0.40+0.60*f), true
	}
}

// spectrumHighlightRGB returns the lit color of a highlighted bar: the
// spectrum color mixed 72% toward white, clamped to [0,255]. Invalid hex falls
// back to the default spectrum color, matching spectrumColor.
func spectrumHighlightRGB(hex string) (uint8, uint8, uint8) {
	r, g, b, ok := parseHexRGB(hex)
	if !ok {
		r, g, b = 0x8F, 0xD3, 0xFF
	}
	return highlightMix(r), highlightMix(g), highlightMix(b)
}

// bandValue returns a clamped band height in [0,1]; missing bands are silent.
func bandValue(bands []float32, i int) float32 {
	v := float32(0)
	if i >= 0 && i < len(bands) {
		v = bands[i]
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (a *app) drawSpectrum(p *ui.Painter, r ui.Rect) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	padX := float32(spectrumPadX)
	if !a.cfg.Locked {
		padX += gripW
	}
	padY := float32(spectrumPadY)
	r = ui.Rect{X: r.X + padX, Y: r.Y + padY, W: r.W - 2*padX, H: r.H - 2*padY}
	if r.W <= 0 || r.H <= 0 {
		return
	}
	col := s.RGBA(a.specR, a.specG, a.specB, 0.85)
	gap := float32(2)
	if r.W < 180 {
		gap = 1
	}
	n := spectrum.Bands
	barW := (r.W - gap*float32(n-1)) / float32(n)
	if barW <= 0 {
		return
	}
	maxH := r.H
	hiR, hiG, hiB := a.specHiR, a.specHiG, a.specHiB
	scale := p.Scale()
	if scale <= 0 {
		scale = 1
	}
	a.specScale = scale
	a.specMaxH = maxH

	// tick already snapped specBars/specHi to device pixels and highlight
	// levels, so this frame and the dirty check use the same visual values.
	// Pass 1: soft halos behind highlighted bars, clamped to the content rect
	// so the glow never spills outside the spectrum window's padding.
	const haloPad = float32(1.25)
	for i := 0; i < n; i++ {
		h := a.specHi[i]
		if h <= 0.001 {
			continue
		}
		bh := 2 + bandValue(a.specBars[:], i)*(maxH-2)
		x := r.X + float32(i)*(barW+gap)
		y := r.Y + maxH - bh
		hx, hy := x-haloPad, y-haloPad
		hw, hh := barW+2*haloPad, bh+2*haloPad
		if hx < r.X {
			hw -= r.X - hx
			hx = r.X
		}
		if hx+hw > r.X+r.W {
			hw = r.X + r.W - hx
		}
		if hy < r.Y {
			hh -= r.Y - hy
			hy = r.Y
		}
		if hy+hh > r.Y+r.H {
			hh = r.Y + r.H - hy
		}
		if hw > 0 && hh > 0 {
			p.Fill(ui.Rect{X: hx, Y: hy, W: hw, H: hh}, s.RGBA(hiR, hiG, hiB, 0.16*h), (barW+2*haloPad)/2)
		}
	}

	// Pass 2: normal bars, with a lit-to-transparent gradient overlay on
	// highlighted ones (bright top fading to the base color at the foot).
	for i := 0; i < n; i++ {
		v := bandValue(a.specBars[:], i)
		bh := 2 + v*(maxH-2)
		x := r.X + float32(i)*(barW+gap)
		y := r.Y + maxH - bh
		barRect := ui.Rect{X: x, Y: y, W: barW, H: bh}
		p.Fill(barRect, col, barW/2)
		h := a.specHi[i]
		if h > 0.001 {
			p.FillGradient(barRect, ui.LinearGradient{
				From:  s.RGBA(hiR, hiG, hiB, 0.95*h),
				To:    s.RGBA(hiR, hiG, hiB, 0),
				Angle: 180,
			}, barW/2)
		}
	}
}

func (a *app) drawWindowBadge(w *overlayWindow, p *ui.Painter, r ui.Rect) {
	if !w.badgeOn || r.W <= 0 {
		return
	}
	zh := strings.HasPrefix(strings.ToLower(a.cfg.Lang), "zh")
	maxTextW := max(r.W-20, 20)
	shape := func(text string) *ui.TextLayout {
		size := float32(12)
		l := ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(s.Medium)), 0)
		for l.Width > maxTextW && size > 9 {
			size--
			l = ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(s.Medium)), 0)
		}
		return l
	}
	var l *ui.TextLayout
	switch w.badgeMode {
	case badgeWidth:
		if zh {
			l = shape(fmt.Sprintf("宽度 %d DIP", w.width))
		} else {
			l = shape(fmt.Sprintf("Width %d DIP", w.width))
		}
	case badgeHeight:
		if zh {
			l = shape(fmt.Sprintf("高度 %d DIP", w.height))
		} else {
			l = shape(fmt.Sprintf("Height %d DIP", w.height))
		}
	default:
		if zh {
			l = shape(fmt.Sprintf("宽 %d × 高 %d DIP", w.width, w.height))
		} else {
			l = shape(fmt.Sprintf("W %d × H %d DIP", w.width, w.height))
		}
		if l.Width+20 > r.W-4 {
			// Too wide for a narrow window: compact numeric form.
			l = shape(fmt.Sprintf("%d × %d DIP", w.width, w.height))
		}
	}
	bw := l.Width + 20
	bh := float32(24)
	x := (r.W - bw) / 2
	y := float32(3)
	p.Fill(ui.Rect{X: x, Y: y, W: bw, H: bh}, s.RGBA(20, 20, 24, 0.86), 8)
	p.Text(l, x+10, y+(bh-l.Height)/2, s.RGBA(255, 255, 255, 0.96))
}

// gripStyle is an edge grip overlaid on either side of a window. Absolute
// positioning keeps the grips out of the row's flow, so the canvas keeps the
// full remaining width and the text/spectrum cannot slide under a grip.
func (a *app) gripStyle(side string) s.Attr {
	attrs := []s.Attr{s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Width(gripW), s.Cursor(s.CursorResizeEW), s.Align(s.Center), s.Justify(s.Center)}
	if side == "left" {
		attrs = append(attrs, s.Left(0))
	} else {
		attrs = append(attrs, s.Right(0))
	}
	return s.Of(attrs...)
}

// hGripStyle is a top or bottom edge grip. It leaves the corner gripW to the
// left/right grips so every corner resizes width rather than height.
func (a *app) hGripStyle(side string) s.Attr {
	attrs := []s.Attr{s.Position(s.Absolute), s.Left(gripW), s.Right(gripW), s.Height(gripH), s.Cursor(s.CursorResizeNS), s.Align(s.Center), s.Justify(s.Center)}
	if side == "top" {
		attrs = append(attrs, s.Top(0))
	} else {
		attrs = append(attrs, s.Bottom(0))
	}
	return s.Of(attrs...)
}

func gripBarHeight(w *overlayWindow) float32 {
	h := float32(w.height - 16)
	if h > 36 {
		h = 36
	}
	if h < 12 {
		h = 12
	}
	return h
}

func (a *app) gripBar(w *overlayWindow) s.Attr {
	return s.Of(s.Width(4), s.Height(gripBarHeight(w)), s.Radius(2), s.Background(rgba(a.cfg.Color, 0.35)))
}

func (a *app) spectrumGripBar(w *overlayWindow) s.Attr {
	return s.Of(s.Width(4), s.Height(gripBarHeight(w)), s.Radius(2), s.Background(spectrumColor(a.cfg.SpectrumColor, 0.35)))
}

func (a *app) heightGripBar(w *overlayWindow) s.Attr {
	col := rgba(a.cfg.Color, 0.35)
	if w.role == "spectrum" {
		col = spectrumColor(a.cfg.SpectrumColor, 0.35)
	}
	return s.Of(s.Width(heightBarW), s.Height(heightBarH), s.Radius(2), s.Background(col))
}

func (a *app) lyricsView() {
	c := ui.Current()
	c.Root().Style(s.Background(s.Transparent))
	w := a.lyr
	root := ui.Row().DragWindow().OnWindowDoubleClick(func() {}).Style(s.Dynamic(func() s.Attr {
		attrs := []s.Attr{s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Start)}
		if a.locked.Get() {
			attrs = append(attrs, s.Background(s.Transparent))
		} else {
			attrs = append(attrs, s.Background(s.RGBA(0, 0, 0, 0.004)))
		}
		return s.Of(attrs...)
	})).DrawOver(func(p *ui.Painter, r ui.Rect) { a.drawWindowBadge(w, p, r) })
	w.rootEl = root
	root.Children(func() {
		canvas := ui.Box().Style(s.Dynamic(func() s.Attr {
			a.layoutSig.Get()
			return s.Of(s.Width(s.Fill), s.Height(s.Fill))
		})).Draw(a.drawText)
		w.canvasEl = canvas
		ui.Show(func() bool { return !a.locked.Get() }, func() {
			ui.Box().Style(a.gripStyle("left")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "left", ev) }).Children(func() {
				ui.Box().Style(a.gripBar(w))
			})
			ui.Box().Style(a.gripStyle("right")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "right", ev) }).Children(func() {
				ui.Box().Style(a.gripBar(w))
			})
			ui.Box().Style(a.hGripStyle("top")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "top", ev) }).Children(func() {
				ui.Box().Style(a.heightGripBar(w))
			})
			ui.Box().Style(a.hGripStyle("bottom")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "bottom", ev) }).Children(func() {
				ui.Box().Style(a.heightGripBar(w))
			})
		})
	})
	w.elsReady = true
}

func (a *app) spectrumView() {
	c := ui.Current()
	c.Root().Style(s.Background(s.Transparent))
	w := a.spec
	root := ui.Row().DragWindow().OnWindowDoubleClick(func() {}).Style(s.Dynamic(func() s.Attr {
		attrs := []s.Attr{s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Start)}
		if a.locked.Get() {
			attrs = append(attrs, s.Background(s.Transparent))
		} else {
			attrs = append(attrs, s.Background(s.RGBA(0, 0, 0, 0.004)))
		}
		return s.Of(attrs...)
	})).DrawOver(func(p *ui.Painter, r ui.Rect) { a.drawWindowBadge(w, p, r) })
	w.rootEl = root
	root.Children(func() {
		canvas := ui.Box().Style(s.Dynamic(func() s.Attr {
			a.layoutSig.Get()
			return s.Of(s.Width(s.Fill), s.Height(s.Fill))
		})).Draw(a.drawSpectrum)
		w.canvasEl = canvas
		ui.Show(func() bool { return !a.locked.Get() }, func() {
			ui.Box().Style(a.gripStyle("left")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "left", ev) }).Children(func() {
				ui.Box().Style(a.spectrumGripBar(w))
			})
			ui.Box().Style(a.gripStyle("right")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "right", ev) }).Children(func() {
				ui.Box().Style(a.spectrumGripBar(w))
			})
			ui.Box().Style(a.hGripStyle("top")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "top", ev) }).Children(func() {
				ui.Box().Style(a.heightGripBar(w))
			})
			ui.Box().Style(a.hGripStyle("bottom")).OnHover(func(in bool) { a.onGripHover(w, in) }).OnPointerMove(func(x, y float32) { a.onGripMove(w) }).OnPointer(func(ev ui.PointerEvent) { a.onResizePointer(w, "bottom", ev) }).Children(func() {
				ui.Box().Style(a.heightGripBar(w))
			})
		})
	})
	w.elsReady = true
}

// ---- text selection ----

func (a *app) placeholder(kind string) string {
	zh := strings.HasPrefix(strings.ToLower(a.cfg.Lang), "zh")
	switch kind {
	case "loading":
		if zh {
			return "歌词加载中…"
		}
		return "Loading lyrics…"
	case "untimed":
		if zh {
			return "歌词未同步"
		}
		return "Lyrics not synced"
	default:
		if zh {
			return "暂无歌词"
		}
		return "No lyrics"
	}
}

// ---- visibility, fading and lyric line transitions ----

func (a *app) applyOpacity(w *overlayWindow, v float64) {
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	w.opacity = v
	if w.win != nil {
		w.win.SetOpacity(v)
	}
}

func (a *app) hideActual(w *overlayWindow) {
	if w.win == nil || !w.visible {
		return
	}
	w.fadeActive = false
	w.linePending = nil
	w.lineOut = false
	w.opacity = 1
	w.win.SetOpacity(1)
	w.win.Hide()
	w.visible = false
	w.hwnd = 0
}

// fadeEase is ease-out for fading in (quick start, gentle settle) and ease-in
// for fading out (gentle start, quick finish).
func fadeEase(from, to, t float64) float64 {
	if t <= 0 {
		return from
	}
	if t >= 1 {
		return to
	}
	if to >= from {
		p := 1 - (1-t)*(1-t)*(1-t)
		return from + (to-from)*p
	}
	return from + (to-from)*(t*t)
}

func (a *app) startFadeTimer() {
	if a.fadeScheduled {
		return
	}
	a.fadeScheduled = true
	time.AfterFunc(fadeTick, func() {
		if a.lyr.win == nil {
			return
		}
		a.lyr.win.Update(func() {
			a.fadeScheduled = false
			a.stepFades()
		})
	})
}

// fadeTo starts moving a window's opacity toward target. Repeating the same
// target does not restart the transition; a new target continues from the
// current opacity. Reaching 0 either applies a pending lyric line and fades
// back in, or (when the window is no longer wanted) hides it.
func (a *app) fadeTo(w *overlayWindow, target float64, dur time.Duration) {
	if w.win == nil {
		return
	}
	if !a.cfg.Fade || dur <= 0 {
		w.fadeActive, w.fadeTo = false, target
		a.applyOpacity(w, target)
		if target <= 0 {
			if w.role == "lyrics" && w.lineOut && w.linePending != nil && w.wantVisible {
				p := w.linePending
				w.lineOut, w.linePending = false, nil
				a.applyPendingLyric(p)
				a.fadeTo(w, 1, lineInDuration)
			} else if !w.wantVisible && w.visible {
				a.hideActual(w)
			}
		}
		return
	}
	if w.fadeActive && w.fadeTo == target {
		return
	}
	if target >= 1 && w.opacity >= 0.999 && !w.fadeActive {
		a.applyOpacity(w, 1)
		return
	}
	if target <= 0 && w.opacity <= 0.001 {
		w.fadeActive, w.fadeTo = false, 0
		a.applyOpacity(w, 0)
		if w.role == "lyrics" && w.lineOut && w.linePending != nil && w.wantVisible {
			p := w.linePending
			w.lineOut, w.linePending = false, nil
			a.applyPendingLyric(p)
			a.fadeTo(w, 1, lineInDuration)
		} else if !w.wantVisible {
			a.hideActual(w)
		}
		return
	}
	w.fadeFrom = w.opacity
	w.fadeTo = target
	w.fadeStart = time.Now()
	w.fadeDur = dur
	w.fadeActive = true
	a.startFadeTimer()
}

func (a *app) stepFades() {
	now := time.Now()
	for _, w := range []*overlayWindow{a.lyr, a.spec} {
		if !w.fadeActive {
			continue
		}
		t := float64(now.Sub(w.fadeStart)) / float64(w.fadeDur)
		if t >= 1 {
			w.fadeActive = false
			a.applyOpacity(w, w.fadeTo)
			a.onFadeDone(w)
			continue
		}
		a.applyOpacity(w, fadeEase(w.fadeFrom, w.fadeTo, t))
	}
	if a.lyr.fadeActive || a.spec.fadeActive {
		a.startFadeTimer()
	}
}

func (a *app) onFadeDone(w *overlayWindow) {
	if w.fadeTo > 0 {
		return
	}
	if w.role == "lyrics" && w.lineOut && w.linePending != nil && w.wantVisible {
		p := w.linePending
		w.lineOut, w.linePending = false, nil
		a.applyPendingLyric(p)
		a.fadeTo(w, 1, lineInDuration)
		return
	}
	if !w.wantVisible {
		a.hideActual(w)
		return
	}
	a.fadeTo(w, 1, fadeInDuration)
}

// setWindowVisible drives one window's logical visibility. Showing fades in
// from transparent; hiding fades out and only then calls Hide. Calling it
// again with the same target changes nothing.
func (a *app) setWindowVisible(w *overlayWindow, want bool) {
	if w.win == nil || w.wantVisible == want {
		return
	}
	if w.role == "spectrum" {
		a.spectrumDrawn = false
	}
	w.wantVisible = want
	if want {
		w.linePending, w.lineOut = nil, false
		if !w.visible {
			w.win.ShowInactive()
			w.visible = true
			w.hwnd = 0
			a.applyOpacity(w, 0)
		}
		a.fadeTo(w, 1, fadeInDuration)
		return
	}
	w.linePending, w.lineOut = nil, false
	if !w.visible {
		return
	}
	a.fadeTo(w, 0, fadeOutDuration)
}

func (a *app) setDisplayed(p *pendingLyric) {
	a.mainText, a.subText = p.mainText, p.subText
	a.mainTiming, a.subTiming = p.mainTiming, p.subTiming
	a.repaintWindow(a.lyr)
	a.refreshTickGap()
}

// render updates what the painters draw from the current position, state and
// settings. It runs on the main thread. When fade is on, a changed lyric line
// first fades the old line out; applying the pending line and fading the new
// one in happens when that fade-out finishes.
func (a *app) render() {
	if a.lyr.win == nil {
		return
	}
	if !a.hasState || a.state.Track == nil {
		a.karaokeWasActive = false
		a.setWindowVisible(a.lyr, false)
		a.setWindowVisible(a.spec, false)
		a.stopCapture()
		return
	}
	a.setWindowVisible(a.lyr, true)
	a.setWindowVisible(a.spec, a.cfg.Spectrum)

	cand := pendingLyric{}
	tr := a.cfg.Translation
	switch {
	case a.loading && len(a.lyrics.Lines) == 0 && !a.lyrics.Untimed:
		cand.mainText = a.placeholder("loading")
	case a.lyrics.Untimed:
		cand.mainText = a.placeholder("untimed")
	case len(a.lyrics.Lines) == 0:
		cand.mainText = a.placeholder("none")
	default:
		pos := a.anchor.PositionAt(time.Now().UnixMilli())
		idx := a.lyrics.Index(pos)
		if idx < 0 {
			cand.mainText = a.placeholder("none")
			break
		}
		line := a.lyrics.Lines[idx]
		switch tr {
		case "original":
			cand.mainText = line.Text
		case "translation":
			if line.Translation != "" {
				cand.mainText = line.Translation
			} else {
				cand.mainText = line.Text
			}
		default:
			cand.mainText = line.Text
			if strings.TrimSpace(line.Translation) != "" {
				cand.subText = line.Translation
			}
		}
		cand.mainTiming, cand.subTiming = a.karaokeTimingsFor(idx, line, tr)
	}

	w := a.lyr
	changed := cand.mainText != a.mainText || cand.subText != a.subText
	switch {
	case !a.cfg.Fade:
		w.linePending, w.lineOut = nil, false
		a.setDisplayed(&cand)
	case w.lineOut:
		// Still fading the old line out: remember the newest line instead.
		w.linePending = &cand
	case changed:
		if w.opacity <= 0.001 && !w.fadeActive {
			a.setDisplayed(&cand)
			a.fadeTo(w, 1, lineInDuration)
		} else if w.fadeActive && w.fadeTo >= 1 && w.opacity < 0.999 {
			// The window (or the previous new line) is still fading in:
			// swapping the text now is less jarring than another fade-out.
			a.setDisplayed(&cand)
		} else {
			w.linePending = &cand
			w.lineOut = true
			a.fadeTo(w, 0, lineOutDuration)
		}
	default:
		if w.linePending != nil {
			w.linePending, w.lineOut = nil, false
			if w.wantVisible {
				a.fadeTo(w, 1, lineInDuration)
			}
		}
		// Same text, but karaoke toggled: keep the timings current.
		a.mainTiming, a.subTiming = cand.mainTiming, cand.subTiming
	}

	a.repaintWindow(a.lyr)
	// While capture is active tick repaints the spectrum once per frame; a
	// second repaint here would just repeat the same drawing.
	if a.cfg.Spectrum && !(a.capture != nil && a.spec.visible) {
		a.repaintWindow(a.spec)
	}
	now := time.Now()
	a.lastRender = now
	a.karaokeWasActive = a.karaokeAnimatingAt(a.anchor.PositionAt(now.UnixMilli()))
	a.updateCapture()
	a.refreshTickGap()
}
func (a *app) applyPendingLyric(p *pendingLyric) {
	if p == nil {
		return
	}
	a.setDisplayed(p)
}

// finishFadesNow makes every in-flight transition instant; used when the
// user turns the fade setting off.
func (a *app) finishFadesNow() {
	for _, w := range []*overlayWindow{a.lyr, a.spec} {
		w.fadeActive = false
		if w.wantVisible {
			if w.role == "lyrics" && w.lineOut && w.linePending != nil {
				a.setDisplayed(w.linePending)
			}
			w.lineOut, w.linePending = false, nil
			w.fadeTo = 1
			a.applyOpacity(w, 1)
		} else if w.visible {
			a.hideActual(w)
		}
	}
}

// karaokeSpan is the time span a translation is swept over. When the source
// gives timed words (which time the original), the translation uses the same
// first-word start and last-word end, so both lines finish together; without
// words it uses the line's own start and end.
func karaokeSpan(words []protocol.Word, start, end int64) (int64, int64) {
	if len(words) > 0 {
		ws, we := words[0].Start, words[len(words)-1].End
		if we > ws {
			return ws, we
		}
	}
	return start, end
}

// translationTimings estimates a per-rune sweep for a translation, which has
// no word timings of its own. It is uniform across the same span as the
// original's timed words (or the line when there are none).
func translationTimings(text string, words []protocol.Word, start, end int64) []lyrics.RuneTiming {
	ws, we := karaokeSpan(words, start, end)
	return lyrics.KaraokeTimings(text, nil, ws, we)
}

// karaokeTimingsFor returns cached per-rune timings for one timed line. The
// key covers everything that can change them: lyric generation, line index,
// translation mode and the karaoke switch.
func (a *app) karaokeTimingsFor(idx int, line lyrics.Line, mode string) (main, sub []lyrics.RuneTiming) {
	if !a.cfg.Karaoke {
		return nil, nil
	}
	if a.timingsValid && a.timingsGen == a.lyricsGen && a.timingsLine == idx && a.timingsMode == mode && a.timingsKaraoke == a.cfg.Karaoke {
		return a.timingsMain, a.timingsSub
	}
	// Bound only the uniform fallback for lines without usable word timings.
	// Valid word timings and translations over their span ignore this end.
	end := lyrics.PlainSweepEnd(line.Text, line.Start, line.End)
	switch mode {
	case "original":
		main = lyrics.KaraokeTimings(line.Text, line.Words, line.Start, end)
	case "translation":
		if line.Translation != "" {
			main = translationTimings(line.Translation, line.Words, line.Start, end)
		} else {
			main = lyrics.KaraokeTimings(line.Text, line.Words, line.Start, end)
		}
	default:
		main = lyrics.KaraokeTimings(line.Text, line.Words, line.Start, end)
		if strings.TrimSpace(line.Translation) != "" {
			sub = translationTimings(line.Translation, line.Words, line.Start, end)
		}
	}
	a.timingsValid = true
	a.timingsGen = a.lyricsGen
	a.timingsLine = idx
	a.timingsMode = mode
	a.timingsKaraoke = a.cfg.Karaoke
	a.timingsMain, a.timingsSub = main, sub
	return main, sub
}

func timingActiveAt(timings []lyrics.RuneTiming, pos int64) bool {
	for _, t := range timings {
		if t.End > t.Start && pos >= t.Start && pos < t.End {
			return true
		}
	}
	return false
}

func nextTimingStart(timings []lyrics.RuneTiming, pos int64) (int64, bool) {
	var next int64
	found := false
	for _, t := range timings {
		if t.End > t.Start && t.Start > pos && (!found || t.Start < next) {
			next, found = t.Start, true
		}
	}
	return next, found
}

func (a *app) karaokeAnimatingAt(pos int64) bool {
	return a.cfg.Karaoke && (timingActiveAt(a.mainTiming, pos) || timingActiveAt(a.subTiming, pos))
}

// nextLyricEvent is the next position at which the displayed text or its
// karaoke highlight can change: a later rune's start, or the next line's start.
func (a *app) nextLyricEvent(pos int64) (int64, bool) {
	lines := a.lyrics.Lines
	if len(lines) == 0 || a.lyrics.Untimed {
		return 0, false
	}
	idx := a.lyrics.Index(pos)
	if idx < 0 {
		return 0, false
	}
	if pos < lines[0].Start {
		return lines[0].Start, true
	}
	var next int64
	found := false
	consider := func(v int64, ok bool) {
		if ok && (!found || v < next) {
			next, found = v, true
		}
	}
	consider(nextTimingStart(a.mainTiming, pos))
	consider(nextTimingStart(a.subTiming, pos))
	if idx+1 < len(lines) {
		consider(lines[idx+1].Start, lines[idx+1].Start > pos)
	}
	return next, found
}

// scheduleLyricWake records when the next rune or lyric line starts while the
// current frame is static. Line changes are scheduled even with karaoke off,
// so untouched lyrics do not need a polling fallback. It never updates
// karaokeWasActive: that flag must reflect the last painted frame so the
// fully-sung final frame is not skipped.
func (a *app) scheduleLyricWake(now time.Time) {
	a.karaokeNextAt = time.Time{}
	if !a.anchor.Playing || !a.hasState || a.state.Track == nil || !a.lyr.visible {
		return
	}
	pos := a.anchor.PositionAt(now.UnixMilli())
	if a.karaokeAnimatingAt(pos) {
		return
	}
	target, ok := a.nextLyricEvent(pos)
	if !ok || target <= pos {
		return
	}
	a.karaokeNextAt = now.Add(time.Duration(target-pos) * time.Millisecond)
}

func (a *app) apply(m protocol.Message) {
	switch m.Kind {
	case "config":
		old := a.cfg
		a.cfg = m.Config
		a.refreshPalette()
		a.spectrumDrawn = false
		a.locked.Set(a.cfg.Locked)
		if !a.lyr.hasCustomHeight {
			a.lyr.height = heightFor(a.cfg)
		} else {
			a.lyr.height = clampLyricsHeight(a.lyr.height, a.cfg)
		}
		a.spec.height = clampSpectrumHeight(a.spec.height)
		for _, w := range []*overlayWindow{a.lyr, a.spec} {
			if a.cfg.Locked && w.resize != nil {
				w.resize = nil
				a.saveWindow(w)
			}
			if a.cfg.Locked {
				a.showBadge(w, false, "")
			}
			if old.Locked && !a.cfg.Locked {
				// Show each window's current width and height as its grips appear.
				a.showBadge(w, true, badgeBoth)
				a.hideBadgeSoon(w)
			}
			if w.win != nil {
				w.win.SetIgnoreMouseEvents(a.cfg.Locked)
				w.win.SetSize(w.width, w.height)
			}
		}
		if !a.cfg.Fade {
			a.finishFadesNow()
		}
		if !a.cfg.Spectrum {
			a.stopCapture()
		}
		a.layoutSig.Set(a.layoutSig.Get() + 1)
		a.render()
	case "state":
		a.hasState = true
		a.state = m.State
		at := m.State.At
		if at <= 0 {
			at = time.Now().UnixMilli()
		}
		a.anchor = timeline.Anchor{Position: m.State.Position, At: at, Playing: m.State.Playing, Duration: m.State.Duration}
		a.render()
	case "lyrics":
		a.lyricsGen++
		a.loading = m.Lyrics.Loading
		a.lyrics = lyrics.FromProtocol(m.Lyrics)
		a.render()
	case "quit":
		a.quit()
	}
	a.refreshTickGap()
}

func (a *app) quit() {
	if a.capture != nil {
		a.stopCapture()
	}
	a.saveWindow(a.lyr)
	a.saveWindow(a.spec)
	mygo.App.Quit()
}

func (a *app) keepTop() {
	for _, w := range []*overlayWindow{a.lyr, a.spec} {
		if !w.visible {
			w.hwnd = 0
			continue
		}
		if w.hwnd == 0 || !overlay.IsWindow(w.hwnd) {
			w.hwnd = overlay.FindOwnWindow(w.title, uint32(os.Getpid()))
		}
		if w.hwnd != 0 {
			overlay.RaiseTopmost(w.hwnd)
		}
	}
}

// frameSlots decides which windows may repaint on this tick. When both the
// karaoke sweep and the spectrum are animating, a four-tick cycle gives three
// ticks to the lyrics and one to the spectrum, never both in the same tick:
// repainting both windows in one frame is much more expensive than either
// alone. Otherwise both windows are allowed and keep their own change checks.
func frameSlots(phase uint8, both bool) (lyric, spectrumAllowed bool) {
	if !both {
		return true, true
	}
	p := phase & 3
	return p != 0, p == 0
}

func (a *app) tick() {
	if !a.lyr.visible {
		a.updateCapture()
		a.refreshTickGap()
		return
	}
	now := time.Now()
	if a.lastRaise.IsZero() || now.Sub(a.lastRaise) >= raiseEvery {
		a.keepTop()
		a.lastRaise = now
	}
	both := a.anchor.Playing && a.lyr.visible && a.karaokeAnimatingAt(a.anchor.PositionAt(now.UnixMilli())) &&
		a.cfg.Spectrum && a.spec.visible && a.capture != nil
	lyricSlot, spectrumSlot := frameSlots(a.framePhase, both)
	if both {
		a.framePhase = (a.framePhase + 1) & 3
	}
	if a.karaokeRenderDue(now) && lyricSlot {
		a.render()
	}
	if a.cfg.Spectrum && a.spec.visible && a.capture != nil && spectrumSlot {
		a.capture.BandsInto(a.bands)
		dt := time.Duration(0)
		if !a.lastSpecTick.IsZero() {
			dt = now.Sub(a.lastSpecTick)
			if dt < 0 {
				dt = 0
			}
			if dt > 100*time.Millisecond {
				dt = 100 * time.Millisecond
			}
		}
		a.lastSpecTick = now
		if a.highlighter != nil {
			a.highlights = a.highlighter.Update(dt, a.bands)
		}
		// Snap to visible device pixels and highlight steps before comparing.
		// Quiet decay and sub-pixel jitter then leave the painted frame intact.
		contentH := a.specMaxH
		if contentH <= 0 {
			contentH = float32(a.spec.height) - 2*spectrumPadY
		}
		scale := a.specScale
		if scale <= 0 {
			scale = 1
		}
		for i := range a.specBars {
			a.specBars[i] = spectrumBarValue(a.bands[i], contentH, scale)
			a.specHi[i] = spectrumHighlightValue(a.highlights[i])
		}
		if !a.spectrumDrawn || !bandsEqual(a.specBars[:], a.drawnBands[:]) || !bandsEqual(a.specHi[:], a.drawnHighlights[:]) {
			a.repaintWindow(a.spec)
			copy(a.drawnBands[:], a.specBars[:])
			copy(a.drawnHighlights[:], a.specHi[:])
			a.spectrumDrawn = true
		}
	}
	a.updateCapture()
	a.refreshTickGap()
}

// tickInterval chooses the next UI wake-up. Fast ticks are only needed while a
// rune is actively sweeping or live spectrum bars are visible. Static karaoke
// sleeps until the next rune/line start (or the maintenance tick), and karaoke
// without rune times does not wake to render at all.
func (a *app) tickInterval() time.Duration {
	return a.tickIntervalAt(time.Now())
}

// karaokeRenderDue reports whether tick should repaint the lyrics. Besides an
// active rune or a due scheduled event (including a plain line change), one
// extra frame is needed right after the last sweep ends so the fully-sung line
// is painted before going static. Static lyrics never use a polling fallback.
func (a *app) karaokeRenderDue(now time.Time) bool {
	if !a.anchor.Playing {
		return false
	}
	pos := a.anchor.PositionAt(now.UnixMilli())
	activeNow := a.karaokeAnimatingAt(pos)
	if activeNow || (a.karaokeWasActive && !activeNow) {
		return true
	}
	if !a.karaokeNextAt.IsZero() && !now.Before(a.karaokeNextAt) {
		return true
	}
	return false
}

func (a *app) tickIntervalAt(now time.Time) time.Duration {
	if a.anchor.Playing {
		pos := a.anchor.PositionAt(now.UnixMilli())
		if a.lyr.visible && a.karaokeAnimatingAt(pos) {
			if a.cfg.Spectrum && a.spec.visible && a.capture != nil {
				return dualTick
			}
			return fastTick
		}
		if a.cfg.Spectrum && a.spec.visible && a.capture != nil {
			return specTick
		}
		if a.lyr.visible {
			if !a.karaokeNextAt.IsZero() {
				d := a.karaokeNextAt.Sub(now)
				if d < minWakeGap {
					d = minWakeGap
				}
				if d < staticTick {
					return d
				}
			}
			return staticTick
		}
	}
	return slowTick
}

// refreshTickGap publishes the interval to the timer goroutine and wakes it
// only when the interval changes, so entering/leaving fast animation is
// immediate without busy-looping.
func (a *app) refreshTickGap() {
	now := time.Now()
	a.scheduleLyricWake(now)
	want := int64(a.tickIntervalAt(now))
	if a.tickGap.Swap(want) == want {
		return
	}
	select {
	case a.tickWake <- struct{}{}:
	default:
	}
}

func (a *app) tickLoop() {
	timer := time.NewTimer(time.Duration(a.tickGap.Load()))
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
		case <-a.tickWake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		a.lyr.win.Update(a.tick)
		timer.Reset(time.Duration(a.tickGap.Load()))
	}
}

func (a *app) clampToDisplays() {
	for _, w := range []*overlayWindow{a.lyr, a.spec} {
		if w.win == nil || w.win.IsMinimized() {
			continue
		}
		x, y := w.win.Position()
		if q, moved := position.Clamp(position.Point{X: x, Y: y}, w.width, w.height, displays(), 24); moved {
			w.win.SetPosition(q.X, q.Y)
			if err := w.store.SaveSized(q, w.width, w.height); err != nil {
				log.Printf("save %s position: %v", w.role, err)
			}
		}
	}
}

// maxMessageBytes bounds one stdin line. The plugin keeps its own payload well
// below this; this is a defense against malformed or foreign senders.
const maxMessageBytes = 16 << 20

// readMessages parses newline-delimited protocol messages from r and calls
// deliver for each valid one. deliver returns false to stop reading. A line
// longer than maxMessageBytes is logged and skipped instead of tearing down
// the whole helper; reading continues with the next line.
func readMessages(r io.Reader, deliver func(protocol.Message) bool) error {
	return readMessagesLimit(r, maxMessageBytes, deliver)
}

func readMessagesLimit(r io.Reader, limit int, deliver func(protocol.Message) bool) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var buf []byte
	oversized := false
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 && !oversized {
			if len(buf)+len(chunk) > limit {
				oversized = true
				buf = buf[:0]
			} else {
				buf = append(buf, chunk...)
			}
		}
		if isPrefix {
			if err != nil {
				return err
			}
			continue
		}
		if oversized {
			log.Printf("protocol: message longer than %d bytes skipped", limit)
		} else {
			line := bytes.TrimSpace(buf)
			if len(line) != 0 {
				m, perr := protocol.Parse(line)
				if perr != nil {
					if !errors.Is(perr, protocol.ErrUnknownType) {
						log.Printf("protocol: %v", perr)
					}
				} else if !deliver(m) {
					return nil
				}
			}
		}
		if cap(buf) > 1<<20 {
			buf = nil
		} else {
			buf = buf[:0]
		}
		oversized = false
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func (a *app) readStdin(r io.Reader) {
	quit := false
	err := readMessages(r, func(m protocol.Message) bool {
		if m.Kind == "quit" {
			a.lyr.win.Update(func() { a.quit() })
			quit = true
			return false
		}
		a.lyr.win.Update(func() { a.apply(m) })
		return true
	})
	if err != nil && !quit {
		log.Printf("stdin: %v", err)
	}
	if !quit {
		a.lyr.win.Update(func() { a.quit() })
	}
}

func main() {
	log.SetFlags(0)
	if err := requestEfficiencyMode(); err != nil {
		log.Printf("efficiency mode: %v", err)
	}
	dataDir := flag.String("data-dir", "", "directory where overlay.json and spectrum.json keep each window's position, width and height")
	flag.Parse()
	if *dataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			base = "."
		}
		*dataDir = base + string(os.PathSeparator) + "ypm-desktop-lyrics"
	}
	a := newApp(*dataDir)
	a.loadSaved()
	w0, h0 := a.lyr.width, a.lyr.height
	sw0, sh0 := a.spec.width, a.spec.height

	mygo.App.WhenReady(func() {
		p := a.initialPosition(w0, h0)
		a.lyr.win = mygo.NewWindow(mygo.WindowOptions{
			Title:             windowTitle,
			Width:             w0,
			Height:            h0,
			Position:          &mygo.Point{X: p.X, Y: p.Y},
			Hidden:            true,
			Frameless:         true,
			Transparent:       true,
			AlwaysOnTop:       true,
			SkipTaskbar:       true,
			DisableShadow:     true,
			DisableResize:     true,
			DisableMinimize:   true,
			DisableMaximize:   true,
			DisableFullScreen: true,
			Content:           ui.View(a.lyricsView),
		})
		sp := a.initialSpecPosition(sw0, sh0)
		a.spec.win = mygo.NewWindow(mygo.WindowOptions{
			Title:             spectrumTitle,
			Width:             sw0,
			Height:            sh0,
			Position:          &mygo.Point{X: sp.X, Y: sp.Y},
			Hidden:            true,
			Frameless:         true,
			Transparent:       true,
			AlwaysOnTop:       true,
			SkipTaskbar:       true,
			DisableShadow:     true,
			DisableResize:     true,
			DisableMinimize:   true,
			DisableMaximize:   true,
			DisableFullScreen: true,
			Content:           ui.View(a.spectrumView),
		})
		for _, w := range []*overlayWindow{a.lyr, a.spec} {
			w := w
			w.win.SetIgnoreMouseEvents(a.cfg.Locked)
			w.win.OnMove(func() {
				if w.saveTimer != nil {
					w.saveTimer.Stop()
				}
				w.saveTimer = time.AfterFunc(saveEvery, func() {
					if w.win != nil {
						w.win.Update(func() { a.saveWindow(w) })
					}
				})
			})
		}
		mygo.Screen.OnDisplaysChanged(a.clampToDisplays)

		go a.tickLoop()
		go a.readStdin(os.Stdin)
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
