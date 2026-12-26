// Package spectrum turns mono PCM samples into smoothed bar heights for the
// overlay's audio visualizer. It is pure Go and has no platform dependency.
package spectrum

import (
	"math"
	"sync"
)

const (
	FFTSize = 1024
	Bands   = 32
	FMin    = 60.0
	FMax    = 14000.0
	floorDB = -70.0
	ceilDB  = -10.0
	Attack  = 0.55
	Release = 0.12
)

// FFT replaces re and im with their discrete Fourier transform in place.
// Their lengths must be equal and a power of two.
func FFT(re, im []float64) {
	n := len(re)
	if n == 0 || n != len(im) || n&(n-1) != 0 {
		return
	}
	// Bit-reversal permutation.
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for length := 2; length <= n; length <<= 1 {
		ang := -2 * math.Pi / float64(length)
		wr, wi := math.Cos(ang), math.Sin(ang)
		for i := 0; i < n; i += length {
			cr, ci := 1.0, 0.0
			for j := 0; j < length/2; j++ {
				u := i + j
				v := u + length/2
				r := re[v]*cr - im[v]*ci
				i2 := re[v]*ci + im[v]*cr
				re[v] = re[u] - r
				im[v] = im[u] - i2
				re[u] += r
				im[u] += i2
				cr, ci = cr*wr-ci*wi, cr*wi+ci*wr
			}
		}
	}
}

// Analyzer keeps the latest samples and the smoothed bars of the previous
// frame. It is not safe for concurrent use; the capture side owns it.
type Analyzer struct {
	sampleRate int
	ring       []float32
	pos        int
	filled     int
	window     []float64
	windowSum  float64
	prev       []float32
	hann       bool
}

// NewAnalyzer makes an analyzer for samples at sampleRate Hz.
func NewAnalyzer(sampleRate int) *Analyzer {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	a := &Analyzer{sampleRate: sampleRate, ring: make([]float32, FFTSize), prev: make([]float32, Bands), window: make([]float64, FFTSize)}
	for i := range a.window {
		a.window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(FFTSize-1))
		a.windowSum += a.window[i]
	}
	return a
}

// Push adds mono samples in [-1, 1] to the ring buffer.
func (a *Analyzer) Push(samples []float32) {
	for _, s := range samples {
		a.ring[a.pos] = s
		a.pos = (a.pos + 1) % FFTSize
		a.filled = min(a.filled+1, FFTSize)
	}
}

// Reset drops samples and bars to silence.
func (a *Analyzer) Reset() {
	clear(a.ring)
	a.pos, a.filled = 0, 0
	clear(a.prev)
	a.hann = false
}

// Analyze runs one FFT over the latest window and returns the 32 smoothed
// bar heights in [0, 1]. Call it once per display frame.
func (a *Analyzer) Analyze() []float32 {
	re := make([]float64, FFTSize)
	im := make([]float64, FFTSize)
	if a.filled > 0 {
		// Oldest first: ring holds the last FFTSize samples ending at pos-1.
		start := (a.pos - a.filled + FFTSize) % FFTSize
		for i := 0; i < a.filled; i++ {
			re[i] = float64(a.ring[(start+i)%FFTSize]) * a.window[i] * 2 / a.windowSum
		}
	}
	FFT(re, im)
	amin, amax := FMin, math.Min(FMax, float64(a.sampleRate)/2)
	for b := 0; b < Bands; b++ {
		f0 := amin * math.Pow(amax/amin, float64(b)/Bands)
		f1 := amin * math.Pow(amax/amin, float64(b+1)/Bands)
		k0 := int(math.Round(f0 * FFTSize / float64(a.sampleRate)))
		k1 := int(math.Round(f1 * FFTSize / float64(a.sampleRate)))
		k0 = max(k0, 1)
		k1 = min(max(k1, k0+1), FFTSize/2)
		peak := 0.0
		for k := k0; k < k1; k++ {
			mag := math.Hypot(re[k], im[k])
			if mag > peak {
				peak = mag
			}
		}
		db := 20 * math.Log10(peak+1e-9)
		target := float32((db - floorDB) / (ceilDB - floorDB))
		target = min(max(target, 0), 1)
		if target > a.prev[b] {
			a.prev[b] += (target - a.prev[b]) * Attack
		} else {
			a.prev[b] += (target - a.prev[b]) * Release
		}
		if a.prev[b] < 0.0005 {
			a.prev[b] = 0
		}
	}
	return append([]float32(nil), a.prev...)
}

// Latest is a mutex-protected snapshot of the analyzer's bars, written by the
// capture goroutine and read by the UI.
type Latest struct {
	mu    sync.RWMutex
	bands [Bands]float32
}

// Store replaces the snapshot.
func (l *Latest) Store(bands []float32) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := 0; i < Bands; i++ {
		if i < len(bands) {
			l.bands[i] = bands[i]
		} else {
			l.bands[i] = 0
		}
	}
}

// Load returns a fresh copy of the snapshot.
func (l *Latest) Load() []float32 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return append([]float32(nil), l.bands[:]...)
}

// Clear sets the snapshot to silence.
func (l *Latest) Clear() { l.Store(nil) }
