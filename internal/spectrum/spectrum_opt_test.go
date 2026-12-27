package spectrum

import (
	"math"
	"testing"
	"time"
)

func TestAnalyzeAfterMatchesDefaultAtTenMilliseconds(t *testing.T) {
	a := NewAnalyzer(48000)
	b := NewAnalyzer(48000)
	samples := tone(48000, 1000, 1024)
	a.Push(samples)
	b.Push(samples)
	gotA := append([]float32(nil), a.Analyze()...)
	gotB := append([]float32(nil), b.AnalyzeAfter(10*time.Millisecond)...)
	for i := range gotA {
		if d := math.Abs(float64(gotA[i] - gotB[i])); d > 1e-6 {
			t.Fatalf("band %d: Analyze=%v AnalyzeAfter(10ms)=%v diff=%g", i, gotA[i], gotB[i], d)
		}
	}
}

func TestAnalyzeAfterUsesRealTimeConstants(t *testing.T) {
	a := NewAnalyzer(48000)
	for i := range a.prev {
		a.prev[i] = 1
	}
	a.PushSilence(FFTSize)
	got := append([]float32(nil), a.AnalyzeAfter(30*time.Millisecond)...)
	want := float32(math.Exp(-0.03 / releaseTau))
	for i, v := range got {
		if math.Abs(float64(v-want)) > 1e-5 {
			t.Fatalf("band %d after 30ms release = %v, want %v", i, v, want)
		}
	}
}

func TestPushWrapAndPushSilence(t *testing.T) {
	samples := make([]float32, 1500)
	for i := range samples {
		samples[i] = float32(i + 1)
	}
	a := NewAnalyzer(48000)
	a.Push(samples)
	if a.pos != 0 || a.filled != FFTSize {
		t.Fatalf("after large push: pos=%d filled=%d, want 0/%d", a.pos, a.filled, FFTSize)
	}
	start := (a.pos - a.filled + FFTSize) % FFTSize
	for i := 0; i < FFTSize; i++ {
		want := float32(1500 - FFTSize + i + 1)
		if got := a.ring[(start+i)%FFTSize]; got != want {
			t.Fatalf("ring[%d] = %v, want %v", i, got, want)
		}
	}
	// A partial push starts at index 0 and keeps the oldest sample first.
	b := NewAnalyzer(48000)
	b.Push(samples[:100])
	if b.pos != 100 || b.filled != 100 {
		t.Fatalf("partial push: pos=%d filled=%d", b.pos, b.filled)
	}
	if b.ring[0] != 1 || b.ring[99] != 100 {
		t.Fatalf("partial ring endpoints = %v/%v", b.ring[0], b.ring[99])
	}
	// Large pushes keep only the newest FFTSize samples.
	c := NewAnalyzer(48000)
	c.Push(samples)
	if c.ring[0] != float32(1500-FFTSize+1) || c.ring[FFTSize-1] != 1500 {
		t.Fatalf("large push ring = %v/%v", c.ring[0], c.ring[FFTSize-1])
	}
	a.PushSilence(FFTSize)
	if a.filled != FFTSize {
		t.Fatalf("filled after silence = %d", a.filled)
	}
	for i, v := range a.ring {
		if v != 0 {
			t.Fatalf("ring[%d] = %v after PushSilence(FFTSize)", i, v)
		}
	}
	a.PushSilence(17)
	if a.pos != 17 || a.filled != FFTSize {
		t.Fatalf("after partial silence: pos=%d filled=%d", a.pos, a.filled)
	}
}

func TestAnalyzerAnalyzeAllocations(t *testing.T) {
	a := NewAnalyzer(48000)
	a.Push(tone(48000, 1000, 1024))
	a.AnalyzeAfter(time.Second) // warm up the FFT paths
	if allocs := testing.AllocsPerRun(50, func() { a.AnalyzeAfter(30 * time.Millisecond) }); allocs != 0 {
		t.Fatalf("AnalyzeAfter allocs = %v, want 0", allocs)
	}
}

func BenchmarkAnalyzeAfter(b *testing.B) {
	a := NewAnalyzer(48000)
	a.Push(tone(48000, 1000, 1024))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.AnalyzeAfter(30 * time.Millisecond)
	}
}

func BenchmarkPush(b *testing.B) {
	a := NewAnalyzer(48000)
	samples := tone(48000, 1000, 480)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.Push(samples)
	}
}
