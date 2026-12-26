package position

import (
	"encoding/json"
	"os"
	"testing"
)

var displays = []Rect{{0, 0, 1920, 1080}, {1920, 0, 2560, 1440}}

func TestClampAllowsTaskbarBand(t *testing.T) {
	p, moved := Clamp(Point{X: 300, Y: 1032}, 640, 48, displays, 24)
	if moved || p.X != 300 || p.Y != 1032 {
		t.Fatalf("moved=%v p=%+v", moved, p)
	}
}

func TestClampPullsBackFromOffscreen(t *testing.T) {
	p, moved := Clamp(Point{X: -5000, Y: -5000}, 640, 64, displays, 24)
	if !moved {
		t.Fatal("should move")
	}
	if p.X != -616 || p.Y != -40 {
		t.Fatalf("got %+v", p)
	}
}

func TestClampNegativeSecondaryDisplay(t *testing.T) {
	ds := []Rect{{0, 0, 1920, 1080}, {-2560, -200, 2560, 1440}}
	p, moved := Clamp(Point{X: -2500, Y: -150}, 640, 64, ds, 24)
	if moved || p.X != -2500 || p.Y != -150 {
		t.Fatalf("moved=%v p=%+v", moved, p)
	}
	p, moved = Clamp(Point{X: -9000, Y: 0}, 640, 64, ds, 24)
	if !moved || p.X != -2560+24-640 || p.Y != 0 {
		t.Fatalf("moved=%v p=%+v", moved, p)
	}
}

func TestClampNoDisplays(t *testing.T) {
	p, moved := Clamp(Point{X: 5, Y: 6}, 640, 64, nil, 24)
	if moved || p.X != 5 || p.Y != 6 {
		t.Fatalf("got %+v %v", p, moved)
	}
}

func TestClampWidth(t *testing.T) {
	cases := map[int]int{0: 640, -5: 240, 100: 240, 240: 240, 641: 641, 1600: 1600, 3000: 1600}
	for in, want := range cases {
		if got := ClampWidth(in); got != want {
			t.Errorf("ClampWidth(%d)=%d want %d", in, got, want)
		}
	}
}

func TestDefault(t *testing.T) {
	p := Default(640, 64, Rect{0, 0, 1920, 1032}, 96)
	if p.X != (1920-640)/2 || p.Y != 1032-64-96 {
		t.Fatalf("got %+v", p)
	}
}

func TestStoreV2(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if _, err := s.Load(); err == nil {
		t.Fatal("empty store should have no position")
	}
	if err := s.Save(Point{X: -123, Y: 456}, 900); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]int
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["version"] != 2 || raw["width"] != 900 {
		t.Fatalf("file %s", data)
	}
	got, err := s.Load()
	if err != nil || got.X != -123 || got.Y != 456 || got.Width != 900 {
		t.Fatalf("got %+v %v", got, err)
	}
	// width is clamped on both save and load
	if err := s.Save(Point{X: 1, Y: 2}, 9999); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load(); got.Width != 1600 {
		t.Fatalf("width not clamped on save: %+v", got)
	}
}

func TestSpectrumStoreIsIndependent(t *testing.T) {
	dir := t.TempDir()
	lyrics := NewStore(dir)
	spec := NewSpectrumStore(dir)
	if spec.Path == lyrics.Path || spec.Path[len(spec.Path)-len("spectrum.json"):] != "spectrum.json" {
		t.Fatalf("spectrum store path %q", spec.Path)
	}
	if _, err := spec.Load(); err == nil {
		t.Fatal("empty spectrum store should have no position")
	}
	if err := lyrics.Save(Point{X: 10, Y: 20}, 700); err != nil {
		t.Fatal(err)
	}
	if err := spec.Save(Point{X: 30, Y: 40}, 300); err != nil {
		t.Fatal(err)
	}
	got, err := spec.Load()
	if err != nil || got.X != 30 || got.Y != 40 || got.Width != 300 {
		t.Fatalf("spectrum load: %+v %v", got, err)
	}
	got, err = lyrics.Load()
	if err != nil || got.X != 10 || got.Y != 20 || got.Width != 700 {
		t.Fatalf("lyrics load after spectrum save: %+v %v", got, err)
	}
	if err := spec.Save(Point{X: 1, Y: 2}, 5000); err != nil {
		t.Fatal(err)
	}
	if got, _ := spec.Load(); got.Width != MaxSpectrumWidth {
		t.Fatalf("spectrum max: %+v", got)
	}
	if err := spec.Save(Point{X: 1, Y: 2}, 50); err != nil {
		t.Fatal(err)
	}
	if got, _ := spec.Load(); got.Width != MinSpectrumWidth {
		t.Fatalf("spectrum min: %+v", got)
	}
	if err := os.WriteFile(spec.Path, []byte(`{"version":1,"x":5,"y":6}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := spec.Load(); err != nil || got.X != 5 || got.Y != 6 || got.Width != DefaultSpectrumWidth {
		t.Fatalf("spectrum v1 migration: %+v %v", got, err)
	}
}

func TestClampSpectrumWidth(t *testing.T) {
	cases := map[int]int{0: 160, -1: 120, 60: 120, 120: 120, 161: 161, 800: 800, 1200: 800}
	for in, want := range cases {
		if got := ClampSpectrumWidth(in); got != want {
			t.Errorf("ClampSpectrumWidth(%d)=%d want %d", in, got, want)
		}
	}
}

func TestStoreHeightRoundTripAndOldFiles(t *testing.T) {
	dir := t.TempDir()
	lyrics := NewStore(dir)
	spec := NewSpectrumStore(dir)
	if err := lyrics.SaveSized(Point{X: 10, Y: 20}, 700, 88); err != nil {
		t.Fatal(err)
	}
	if err := spec.SaveSized(Point{X: 30, Y: 40}, 300, 120); err != nil {
		t.Fatal(err)
	}
	got, err := lyrics.Load()
	if err != nil || got.Height != 88 || got.Width != 700 || got.X != 10 || got.Y != 20 {
		t.Fatalf("lyrics height: %+v %v", got, err)
	}
	got, err = spec.Load()
	if err != nil || got.Height != 120 || got.Width != 300 || got.X != 30 || got.Y != 40 {
		t.Fatalf("spectrum height: %+v %v", got, err)
	}
	// A v2 file from 0.4/0.5 has no height; it loads as 0 (helper default).
	if err := os.WriteFile(lyrics.Path, []byte(`{"version":2,"x":1,"y":2,"width":700}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := lyrics.Load(); err != nil || got.Height != 0 || got.Width != 700 {
		t.Fatalf("old v2: %+v %v", got, err)
	}
	// Save (without height) keeps omitting height and does not invent one.
	if err := lyrics.Save(Point{X: 5, Y: 6}, 640); err != nil {
		t.Fatal(err)
	}
	if got, _ := lyrics.Load(); got.Height != 0 || got.Width != 640 {
		t.Fatalf("save without height: %+v", got)
	}
}

func TestStoreMigratesV1AndRejectsUnknown(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := os.WriteFile(s.Path, []byte(`{"version":1,"x":10,"y":20}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || got.X != 10 || got.Y != 20 || got.Width != 640 {
		t.Fatalf("v1 migration: got %+v %v", got, err)
	}
	if err := os.WriteFile(s.Path, []byte(`{"version":9,"x":1,"y":2,"width":500}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Fatal("unknown version should be rejected")
	}
	if err := os.WriteFile(s.Path, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Fatal("malformed store should have no position")
	}
}
