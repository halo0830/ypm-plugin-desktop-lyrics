// Package position keeps where the overlay window was left, and keeps it
// reachable when displays change. Positions are in the UI toolkit's
// device-independent pixels, whose origin is the primary display's top-left;
// a display's whole bounds (including the taskbar band) are valid places for
// the window.
package position

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Point is the top-left corner of the window.
type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// Rect is a rectangle of the virtual desktop, in DIP.
type Rect struct {
	X, Y, W, H int
}

// Right is the x just past the rectangle.
func (r Rect) Right() int { return r.X + r.W }

// Bottom is the y just past the rectangle.
func (r Rect) Bottom() int { return r.Y + r.H }

// Default is the first position: centered horizontally in the primary
// display's work area (which excludes the taskbar), gap above its bottom.
func Default(w, h int, work Rect, gap int) Point {
	p := Point{X: work.X + (work.W-w)/2, Y: work.Bottom() - h - gap}
	if p.X < work.X {
		p.X = work.X
	}
	if p.Y < work.Y {
		p.Y = work.Y
	}
	return p
}

// Visible tells how many DIP of the window (width, height) overlap the
// display on each axis.
func visible(p Point, w, h int, d Rect) (int, int) {
	longest := min(p.X+w, d.Right()) - max(p.X, d.X)
	tall := min(p.Y+h, d.Bottom()) - max(p.Y, d.Y)
	return max(longest, 0), max(tall, 0)
}

// Clamp returns a position at which at least minVisible DIP of the window
// (on both axes) lie on a display. A position already that visible anywhere
// is kept, so a window on the taskbar band is not pulled into the work area.
// Otherwise it is pulled onto the display nearest to it; moved reports
// whether it changed.
func Clamp(p Point, w, h int, displays []Rect, minVisible int) (out Point, moved bool) {
	if len(displays) == 0 {
		return p, false
	}
	m := minVisible
	if m > w {
		m = w
	}
	if m > h {
		m = h
	}
	if m < 1 {
		m = 1
	}
	for _, d := range displays {
		vw, vh := visible(p, w, h, d)
		if vw >= m && vh >= m {
			return p, false
		}
	}
	// Pick the display whose bounds are nearest to the window's center.
	cx, cy := p.X+w/2, p.Y+h/2
	best := 0
	bestDist := int64(1) << 62
	for i, d := range displays {
		nx := min(max(cx, d.X), d.Right())
		ny := min(max(cy, d.Y), d.Bottom())
		dx, dy := int64(cx-nx), int64(cy-ny)
		dist := dx*dx + dy*dy
		if dist < bestDist {
			bestDist = dist
			best = i
		}
	}
	d := displays[best]
	loX, hiX := d.X-w+m, d.Right()-m
	loY, hiY := d.Y-h+m, d.Bottom()-m
	x := min(max(p.X, loX), hiX)
	y := min(max(p.Y, loY), hiY)
	return Point{X: x, Y: y}, x != p.X || y != p.Y
}

// Store is one window's saved position and width in the plugin data directory:
// overlay.json for the lyrics window, spectrum.json for the spectrum window.
type Store struct {
	Path     string
	defWidth int
	minWidth int
	maxWidth int
}

// Width limits in DIP of the lyrics overlay window. The width is owned by the
// helper and changed by dragging either side edge; the plugin does not set it.
const (
	DefaultWidth = 640
	MinWidth     = 240
	MaxWidth     = 1600
)

// Width limits in DIP of the separate spectrum window.
const (
	DefaultSpectrumWidth = 160
	MinSpectrumWidth     = 120
	MaxSpectrumWidth     = 800
)

func clamp(w, def, lo, hi int) int {
	if w == 0 {
		return def
	}
	if w < lo {
		return lo
	}
	if w > hi {
		return hi
	}
	return w
}

// ClampWidth puts w within MinWidth..MaxWidth; zero (unset) means DefaultWidth.
func ClampWidth(w int) int { return clamp(w, DefaultWidth, MinWidth, MaxWidth) }

// ClampSpectrumWidth puts w within MinSpectrumWidth..MaxSpectrumWidth; zero
// (unset) means DefaultSpectrumWidth.
func ClampSpectrumWidth(w int) int {
	return clamp(w, DefaultSpectrumWidth, MinSpectrumWidth, MaxSpectrumWidth)
}

// ClampWidth applies this store's own width limits.
func (s *Store) ClampWidth(w int) int { return clamp(w, s.defWidth, s.minWidth, s.maxWidth) }

// NewStore uses dir/overlay.json.
func NewStore(dir string) *Store {
	return &Store{Path: filepath.Join(dir, "overlay.json"), defWidth: DefaultWidth, minWidth: MinWidth, maxWidth: MaxWidth}
}

// NewSpectrumStore uses dir/spectrum.json and the spectrum width limits.
func NewSpectrumStore(dir string) *Store {
	return &Store{Path: filepath.Join(dir, "spectrum.json"), defWidth: DefaultSpectrumWidth, minWidth: MinSpectrumWidth, maxWidth: MaxSpectrumWidth}
}

type saved struct {
	Version int `json:"version"`
	X       int `json:"x"`
	Y       int `json:"y"`
	Width   int `json:"width,omitempty"`
	Height  int `json:"height,omitempty"`
}

// Saved is what a store remembers: the top-left corner, width and height in
// DIP. Height 0 means the file did not have one (older versions), so the
// helper uses that window's default height.
type Saved struct {
	Point
	Width  int
	Height int
}

// ErrNoPosition is returned by Load when there is no usable saved position.
var ErrNoPosition = errors.New("position: none saved")

// Load reads the saved position and width; ErrNoPosition when the file is
// missing or malformed. A version 1 file (position only) loads with the default
// width.
func (s *Store) Load() (Saved, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return Saved{}, ErrNoPosition
	}
	var v saved
	if err := json.Unmarshal(data, &v); err != nil {
		return Saved{}, ErrNoPosition
	}
	switch v.Version {
	case 1, 2:
	default:
		return Saved{}, ErrNoPosition
	}
	return Saved{Point: Point{X: v.X, Y: v.Y}, Width: s.ClampWidth(v.Width), Height: v.Height}, nil
}

// Save writes the position and width atomically as version 2 (a temp file in
// the same directory, then a rename).
func (s *Store) Save(p Point, width int) error {
	return s.SaveSized(p, width, 0)
}

// SaveSized writes the position, width and height atomically as version 2
// (a temp file in the same directory, then a rename). Height 0 is omitted so
// callers that only track width keep writing the old shape.
func (s *Store) SaveSized(p Point, width, height int) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	width = s.ClampWidth(width)
	data, err := json.Marshal(saved{Version: 2, X: p.X, Y: p.Y, Width: width, Height: height})
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}
