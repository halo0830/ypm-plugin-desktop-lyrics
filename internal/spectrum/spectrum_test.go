package spectrum

import (
	"math"
	"testing"
	"time"
)

func TestFFTSine(t *testing.T) {
	n := 1024
	sr := 48000.0
	freq := 1000.0
	re := make([]float64, n)
	im := make([]float64, n)
	for i := range re {
		re[i] = math.Sin(2 * math.Pi * freq * float64(i) / sr)
	}
	FFT(re, im)
	best, peak := 0, 0.0
	for k := 0; k < n/2; k++ {
		m := math.Hypot(re[k], im[k])
		if m > peak {
			peak, best = m, k
		}
	}
	if want := int(math.Round(freq / sr * float64(n))); best != want {
		t.Fatalf("peak bin %d want %d", best, want)
	}
}

func tone(sr, freq float64, n int) []float32 {
	out := make([]float32, n)
	for i := range out {
		out[i] = float32(0.5 * math.Sin(2*math.Pi*freq*float64(i)/sr))
	}
	return out
}

func TestAnalyzerOnesAndSilence(t *testing.T) {
	a := NewAnalyzer(48000)
	a.Push(tone(48000, 1000, 1024))
	bands := a.Analyze()
	if len(bands) != Bands {
		t.Fatalf("len %d", len(bands))
	}
	// 1000 Hz lies in a low-middle log band; its neighbours far away stay quiet.
	peak, idx := float32(0), 0
	for i, v := range bands {
		if v > peak {
			peak, idx = v, i
		}
	}
	if peak < 0.4 {
		t.Fatalf("peak too low: %v (%+v)", peak, bands)
	}
	if bands[Bands-1] > 0.2 || bands[0] > peak*0.5 {
		t.Fatalf("energy spread wrong: peak band %d, bands %+v", idx, bands)
	}
	// Silence decays and eventually reaches zero.
	for i := 0; i < 120; i++ {
		a.Push(make([]float32, 1024))
		bands = a.Analyze()
	}
	for i, v := range bands {
		if v != 0 {
			t.Fatalf("band %d still %v", i, v)
		}
	}
}

func TestAnalyzerAttackFasterThanRelease(t *testing.T) {
	a := NewAnalyzer(48000)
	a.Push(tone(48000, 2000, 1024))
	rise := append([]float32(nil), a.Analyze()...)
	// Silence: one frame falls back only by the release factor.
	a.Push(make([]float32, 1024))
	// Push keeps the previous 1024 samples? The ring now has only zeros for
	// the latest 1024, so target is 0 and the release applies.
	fall := a.Analyze()
	peakRise, peakFall := float32(0), float32(0)
	for i := range rise {
		if rise[i] > peakRise {
			peakRise = rise[i]
		}
		if fall[i] > peakFall {
			peakFall = fall[i]
		}
	}
	if peakRise <= 0 || peakFall >= peakRise {
		t.Fatalf("rise %v fall %v", peakRise, peakFall)
	}
	// First frame of a target at 1 is Attack; a full target 1 stays 1.
	b := NewAnalyzer(48000)
	b.Push(tone(48000, 2000, 1024))
	one := b.Analyze()
	bi := 0
	for i := range one {
		if one[i] > one[bi] {
			bi = i
		}
	}
	if one[bi] > Attack+0.01 {
		t.Fatalf("first frame %v > attack %v", one[bi], Attack)
	}
}

func TestLatest(t *testing.T) {
	var l Latest
	if got := l.Load(); len(got) != Bands || got[0] != 0 {
		t.Fatalf("empty %+v", got)
	}
	l.Store([]float32{1, 2, 3})
	got := l.Load()
	if got[0] != 1 || got[2] != 3 || got[3] != 0 {
		t.Fatalf("got %+v", got)
	}
	got[0] = 9
	if l.Load()[0] != 1 {
		t.Fatal("Load must copy")
	}
	l.Clear()
	if l.Load()[1] != 0 {
		t.Fatal("Clear")
	}
}

func TestBandCountIs24(t *testing.T) {
	if Bands != 24 {
		t.Fatalf("Bands = %d, want 24", Bands)
	}
	a := NewAnalyzer(48000)
	if got := len(a.Analyze()); got != 24 {
		t.Fatalf("Analyzer bands = %d, want 24", got)
	}
	var l Latest
	l.Store(make([]float32, Bands))
	if got := len(l.Load()); got != 24 {
		t.Fatalf("Latest bands = %d, want 24", got)
	}
	h := NewHighlighter(1)
	if got := len(h.Update(20*time.Millisecond, make([]float32, Bands))); got != 24 {
		t.Fatalf("Highlighter levels = %d, want 24", got)
	}
}
