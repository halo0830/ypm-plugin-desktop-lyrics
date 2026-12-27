package main

import (
	"testing"

	"ypm-plugin-desktop-lyrics/internal/position"
	"ypm-plugin-desktop-lyrics/internal/protocol"
)

func TestHeightForHorizontalRow(t *testing.T) {
	cases := []struct {
		font     int
		mode     string
		spectrum bool
		wantH    int
	}{
		{18, "both", false, 39},
		{28, "both", false, 51},
		{36, "both", false, 61},
		{18, "original", false, 39},
		{28, "original", false, 51},
		{36, "original", false, 61},
		{36, "translation", false, 61},
		// The spectrum is its own window now: the lyrics height ignores it.
		{18, "both", true, 39},
		{28, "both", true, 51},
		{36, "both", true, 61},
		{18, "original", true, 39},
	}
	for _, tc := range cases {
		cfg := protocol.Config{FontSize: tc.font, Translation: tc.mode, Spectrum: tc.spectrum}.Normalize()
		if got := heightFor(cfg); got != tc.wantH {
			t.Errorf("heightFor(%d, %s, spectrum=%v)=%d want %d", tc.font, tc.mode, tc.spectrum, got, tc.wantH)
		}
	}
}

func TestResizedWidthClamps(t *testing.T) {
	cases := []struct {
		start int
		dx    float64
		want  int
	}{
		{640, 120, 760},
		{640, -1000, position.MinWidth},
		{640, 5000, position.MaxWidth},
		{640, -50.4, 590},
		{240, -10, 240},
	}
	for _, tc := range cases {
		if got := resizedWidth(tc.start, tc.dx); got != tc.want {
			t.Errorf("resizedWidth(%d, %v)=%d want %d", tc.start, tc.dx, got, tc.want)
		}
	}
}

func TestResizedLeftKeepsRightEdge(t *testing.T) {
	cases := []struct {
		start int
		dx    float64
		wantW int
		wantX int
	}{
		// left edge dragged -100 (left): width grows by 100, x moves left by 100; right edge fixed
		{640, -100, 740, 400 - 100},
		// left edge dragged +100 (right): width shrinks by 100, x moves right by 100
		{640, 100, 540, 400 + 100},
		// clamped at min width: x only moves by the width actually removed
		{240, 100, 240, 400},
		// clamped at max width: x only moves by the width actually added
		{1600, -100, 1600, 400},
		{640, -5000, position.MaxWidth, 400 - (position.MaxWidth - 640)},
	}
	for _, tc := range cases {
		w := resizedLeft(tc.start, tc.dx)
		x := 400 + (tc.start - w)
		if w != tc.wantW || x != tc.wantX {
			t.Errorf("resizedLeft(%d, %v): width=%d x=%d want %d/%d", tc.start, tc.dx, w, x, tc.wantW, tc.wantX)
		}
		if tc.wantW+tc.wantX != tc.start+400 {
			t.Errorf("right edge moved for (%d,%v): %d != %d", tc.start, tc.dx, tc.wantW+tc.wantX, tc.start+400)
		}
	}
}

func TestFitTextWidths(t *testing.T) {
	// Both fit: natural widths, no truncation.
	m, s, fits := fitTextWidths(600, 180, 200, 10)
	if !fits || m != 180 || s != 200 {
		t.Fatalf("fit: %v %v %v", m, s, fits)
	}
	// Tight fit exactly uses the gap.
	m, s, fits = fitTextWidths(390, 180, 200, 10)
	if !fits || m != 180 || s != 200 {
		t.Fatalf("exact fit: %v %v %v", m, s, fits)
	}
	// Overflow: width-gap split by natural ratio and both truncated.
	m, s, fits = fitTextWidths(300, 400, 400, 10)
	if fits || m != 145 || s != 145 {
		t.Fatalf("overflow: %v %v %v", m, s, fits)
	}
	// A very short side still gets 30 percent of the available width.
	m, s, fits = fitTextWidths(310, 40, 600, 10)
	if fits || m != 90 || s != 210 {
		t.Fatalf("min 30%%: %v %v %v", m, s, fits)
	}
	// A very long main side leaves 30 percent to the translation.
	m, s, fits = fitTextWidths(310, 600, 40, 10)
	if fits || m != 210 || s != 90 {
		t.Fatalf("max main: %v %v %v", m, s, fits)
	}
	// Width smaller than the gap does not produce negative shapes.
	m, s, fits = fitTextWidths(5, 100, 100, 10)
	if fits || m != 0 || s != 0 {
		t.Fatalf("tiny: %v %v %v", m, s, fits)
	}
}

func TestTextXPositions(t *testing.T) {
	// Both: original against the left edge, translation against the right edge.
	mx, sx := textXPositions(600, 150, 220)
	if mx != 0 || sx != 380 {
		t.Fatalf("both: %v %v", mx, sx)
	}
	// Truncated both: still hugging the two edges (no centring as a group).
	mx, sx = textXPositions(600, 290, 300)
	if mx != 0 || sx != 300 {
		t.Fatalf("both tight: %v %v", mx, sx)
	}
	// Only original, only translation, placeholder: centred.
	if mx, sx = textXPositions(600, 200, 0); mx != 200 || sx != 0 {
		t.Fatalf("main only: %v %v", mx, sx)
	}
	if mx, sx = textXPositions(600, 0, 100); mx != 0 || sx != 250 {
		t.Fatalf("sub only: %v %v", mx, sx)
	}
}

func TestResizedSpectrumWidthClamps(t *testing.T) {
	cases := []struct {
		start int
		dx    float64
		want  int
	}{
		{160, 100, 260},
		{160, -100, 120},
		{160, -20, 140},
		{160, 1000, 800},
		{160, -1000, 120},
		{120, -10, 120},
		{800, 10, 800},
		{160, 33.4, 193},
	}
	for _, tc := range cases {
		if got := resizedSpectrumWidth(tc.start, tc.dx); got != tc.want {
			t.Errorf("resizedSpectrumWidth(%d,%v)=%d want %d", tc.start, tc.dx, got, tc.want)
		}
	}
	if got := resizedSpectrumLeft(160, -100); got != 260 {
		t.Errorf("left grow: %d", got)
	}
	if got := resizedSpectrumLeft(160, 100); got != 120 {
		t.Errorf("left shrink to min: %d", got)
	}
}

func TestDefaultSpectrumPosition(t *testing.T) {
	ds := []position.Rect{{X: 0, Y: 0, W: 1920, H: 1080}}
	// Default: 16 DIP right of the lyrics window, vertically centred.
	p := defaultSpectrumPosition(position.Point{X: 400, Y: 300}, 700, 51, 160, 36, ds)
	if p.X != 1116 || p.Y != 307 {
		t.Fatalf("beside: %+v", p)
	}
	// Near the right edge: pulled inside the display with an 8 DIP margin.
	p = defaultSpectrumPosition(position.Point{X: 1700, Y: 1000}, 640, 51, 160, 36, ds)
	if p.X != 1920-8-160 || p.Y != 1007 {
		t.Fatalf("clamped: %+v", p)
	}
	// On a secondary display the spectrum stays on that display.
	multi := []position.Rect{{X: 0, Y: 0, W: 1920, H: 1080}, {X: 1920, Y: 0, W: 2560, H: 1440}}
	p = defaultSpectrumPosition(position.Point{X: 3000, Y: 500}, 640, 51, 160, 36, multi)
	if p.X != 3000+640+16 || p.Y != 500+(51-36)/2 {
		t.Fatalf("secondary: %+v", p)
	}
	// A very narrow display still keeps a usable left edge.
	narrow := []position.Rect{{X: 0, Y: 0, W: 200, H: 200}}
	p = defaultSpectrumPosition(position.Point{X: 10, Y: 10}, 150, 51, 160, 36, narrow)
	if p.X+160 != 200-8 || p.Y < 8 || p.Y+36 > 200-8 {
		t.Fatalf("narrow: %+v", p)
	}
}

func TestSpectrumWindowHeightConstant(t *testing.T) {
	if spectrumWindowHeight() != spectrumWindowH || spectrumWindowH != 36 || spectrumBarH+2*spectrumPadY != spectrumWindowH {
		t.Fatalf("spectrum geometry: window=%d bar=%d pad=%d", spectrumWindowHeight(), spectrumBarH, spectrumPadY)
	}
}

func TestTranslationTimings(t *testing.T) {
	// "The little" is 10 runes. The words time the original from 12000 to
	// 22500; the translation sweeps the same span uniformly, so both lines
	// finish together even though the line itself ends at 26000.
	words := []protocol.Word{{Start: 12000, End: 15000, Text: "故"}, {Start: 15000, End: 22500, Text: "事"}}
	ts := translationTimings("The little", words, 12000, 26000)
	if len(ts) != 10 {
		t.Fatalf("len=%d %+v", len(ts), ts)
	}
	if ts[0].Start != 12000 || ts[0].End != 13050 || ts[9].Start != 21450 || ts[9].End != 22500 {
		t.Fatalf("word span sweep: first=%+v last=%+v", ts[0], ts[9])
	}
	for i := 1; i < len(ts); i++ {
		if ts[i].Start != ts[i-1].End {
			t.Fatalf("non-contiguous at %d: %+v", i, ts)
		}
	}
	// Without words, the line's own start/end are the sweep span.
	ts = translationTimings("The little", nil, 12000, 26000)
	if len(ts) != 10 || ts[0].Start != 12000 || ts[0].End != 13400 || ts[9].End != 26000 {
		t.Fatalf("line span sweep: first=%+v last=%+v", ts[0], ts[9])
	}
	// A degenerate word span falls back to the line times.
	ts = translationTimings("Hi", []protocol.Word{{Start: 100, End: 100}}, 1000, 3000)
	if len(ts) != 2 || ts[0].Start != 1000 || ts[0].End != 2000 || ts[1].End != 3000 {
		t.Fatalf("fallback span: %+v", ts)
	}
	// No times at all: no partial colour, the line is drawn plainly.
	if got := translationTimings("Hi", nil, 0, 0); len(got) != 0 {
		t.Fatalf("untimed translation got %+v", got)
	}
	// A timed word span overrides absent line times too.
	ts = translationTimings("Hi", []protocol.Word{{Start: 500, End: 1500, Text: "H"}}, 0, 0)
	if len(ts) != 2 || ts[0].Start != 500 || ts[0].End != 1000 || ts[1].End != 1500 {
		t.Fatalf("words only span: %+v", ts)
	}
}

func TestHeightResizeClamps(t *testing.T) {
	cfg := protocol.Config{FontSize: 28, Translation: "both"}.Normalize()
	minH := int(mainLineHeight(cfg))
	if got := clampLyricsHeight(1, cfg); got != minH {
		t.Errorf("lyrics min height=%d want %d", got, minH)
	}
	if got := clampLyricsHeight(10000, cfg); got != maxLyricsH {
		t.Errorf("lyrics max height=%d want %d", got, maxLyricsH)
	}
	if got := clampLyricsHeight(300, cfg); got != 300 {
		t.Errorf("lyrics height within range=%d want 300", got)
	}
	// A larger font raises the minimum, so an old stored height never clips.
	big := protocol.Config{FontSize: 36, Translation: "both"}.Normalize()
	if got := clampLyricsHeight(35, big); got != int(mainLineHeight(big)) {
		t.Errorf("lyrics min at 36pt=%d want %d", got, int(mainLineHeight(big)))
	}
	cases := []struct{ in, want int }{
		{0, spectrumWindowH},
		{-10, spectrumWindowH},
		{1, minSpectrumH},
		{28, 28},
		{120, 120},
		{600, 600},
		{1000, maxSpectrumH},
	}
	for _, tc := range cases {
		if got := clampSpectrumHeight(tc.in); got != tc.want {
			t.Errorf("clampSpectrumHeight(%d)=%d want %d", tc.in, got, tc.want)
		}
	}
}

func TestResizedHeightKeepsOppositeEdge(t *testing.T) {
	clamp := func(n int) int { return clampLyricsHeight(n, protocol.Config{FontSize: 28}.Normalize()) }
	// Bottom dragged down 80: top stays at 300, height grows from 51 to 131.
	if h := resizedBottomHeight(51, 80, clamp); h != 131 {
		t.Errorf("bottom drag height=%d want 131", h)
	}
	// Top dragged up 60 (dy=-60): bottom stays at 300+51, top moves to 300-60.
	h := resizedTopHeight(51, -60, clamp)
	if h != 111 || 300+(51-h) != 240 {
		t.Errorf("top drag height=%d top=%d want 111/240", h, 300+(51-h))
	}
	// Dragged down past the minimum: height stops at 35 and the top edge only
	// moves by the height actually removed (bottom stays fixed).
	if h := resizedTopHeight(51, 500, clamp); h != 35 || 300+(51-h) != 316 {
		t.Errorf("top min clamp height=%d top=%d want 35/316", h, 300+(51-h))
	}
	// Dragged up past the maximum: height stops at maxLyricsH.
	if h := resizedTopHeight(51, -5000, clamp); h != maxLyricsH {
		t.Errorf("top max clamp height=%d want %d", h, maxLyricsH)
	}
	// Rounding uses whole DIPs.
	if h := resizedBottomHeight(100, 10.6, func(n int) int { return n }); h != 111 {
		t.Errorf("rounded bottom drag=%d want 111", h)
	}
}

func TestFadeEaseEndpointsAndMonotonicity(t *testing.T) {
	for _, pair := range [][2]float64{{0, 1}, {1, 0}, {0.2, 0.9}, {0.8, 0.1}} {
		from, to := pair[0], pair[1]
		if got := fadeEase(from, to, 0); got != from {
			t.Errorf("fadeEase(%v,%v,0)=%v want %v", from, to, got, from)
		}
		if got := fadeEase(from, to, 1); got != to {
			t.Errorf("fadeEase(%v,%v,1)=%v want %v", from, to, got, to)
		}
		prev := from
		up := to >= from
		for i := 1; i <= 20; i++ {
			got := fadeEase(from, to, float64(i)/20)
			if up && got < prev {
				t.Fatalf("fadeEase(%v,%v) not monotonic at %d: %v < %v", from, to, i, got, prev)
			}
			if !up && got > prev {
				t.Fatalf("fadeEase(%v,%v) not monotonic at %d: %v > %v", from, to, i, got, prev)
			}
			prev = got
		}
	}
}

func TestSpectrumHighlightColor(t *testing.T) {
	cases := []struct {
		hex     string
		r, g, b uint8
	}{
		{"#8FD3FF", 224, 243, 255}, // default sky blue: 72% toward white
		{"#ff8fab", 255, 224, 231}, // lower-case pink
		{"#FF0000", 255, 184, 184}, // pure red keeps red and lifts G/B
		{"bad", 224, 243, 255},     // invalid hex falls back to sky blue
		{"", 224, 243, 255},
	}
	for _, tc := range cases {
		r, g, b := spectrumHighlightRGB(tc.hex)
		if r != tc.r || g != tc.g || b != tc.b {
			t.Errorf("spectrumHighlightRGB(%q)=(%d,%d,%d) want (%d,%d,%d)", tc.hex, r, g, b, tc.r, tc.g, tc.b)
		}
	}
}

func TestBandValueClamps(t *testing.T) {
	if got := bandValue(nil, 0); got != 0 {
		t.Errorf("bandValue(nil)=%v want 0", got)
	}
	if got := bandValue([]float32{-1, 0.5, 2}, 0); got != 0 {
		t.Errorf("negative band=%v want 0", got)
	}
	if got := bandValue([]float32{-1, 0.5, 2}, 1); got != 0.5 {
		t.Errorf("mid band=%v want 0.5", got)
	}
	if got := bandValue([]float32{-1, 0.5, 2}, 2); got != 1 {
		t.Errorf("over band=%v want 1", got)
	}
	if got := bandValue([]float32{0.5}, 5); got != 0 {
		t.Errorf("missing band=%v want 0", got)
	}
}
