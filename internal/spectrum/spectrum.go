// Package spectrum turns mono PCM samples into smoothed bar heights for the
// overlay's audio visualizer. It is pure Go and has no platform dependency.
package spectrum

import (
	"math"
	"sync"
	"time"
)

const (
	FFTSize = 1024
	Bands   = 24
	FMin    = 60.0
	FMax    = 14000.0
	floorDB = -70.0
	ceilDB  = -10.0
	Attack  = 0.55
	Release = 0.12
)

const defaultFrame = 10 * time.Millisecond

// attackTau and releaseTau are the continuous-time constants matching one
// defaultFrame step of Attack/Release. They let AnalyzeAfter keep the same
// visual response when capture analyzes at 30 ms instead of 10 ms.
var (
	attackTau  = -defaultFrame.Seconds() / math.Log(1-Attack)
	releaseTau = -defaultFrame.Seconds() / math.Log(1-Release)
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
// Analyze/AnalyzeAfter return a read-only slice owned by the analyzer; copy it
// before calling either method again.
type Analyzer struct {
	sampleRate int
	ring       []float32
	pos        int
	filled     int
	window     []float64
	windowSum  float64
	prev       []float32
	re, im     []float64
	bandLo     [Bands]int
	bandHi     [Bands]int
}

// NewAnalyzer makes an analyzer for samples at sampleRate Hz.
func NewAnalyzer(sampleRate int) *Analyzer {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	a := &Analyzer{
		sampleRate: sampleRate,
		ring:       make([]float32, FFTSize),
		prev:       make([]float32, Bands),
		window:     make([]float64, FFTSize),
		re:         make([]float64, FFTSize),
		im:         make([]float64, FFTSize),
	}
	for i := range a.window {
		a.window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(FFTSize-1))
		a.windowSum += a.window[i]
	}
	// Band edges depend only on the sample rate and band count, so compute
	// them once instead of calling math.Pow 64 times per frame.
	amin, amax := FMin, math.Min(FMax, float64(sampleRate)/2)
	ratio := amax / amin
	for b := 0; b < Bands; b++ {
		f0 := amin * math.Pow(ratio, float64(b)/Bands)
		f1 := amin * math.Pow(ratio, float64(b+1)/Bands)
		k0 := int(math.Round(f0 * FFTSize / float64(sampleRate)))
		k1 := int(math.Round(f1 * FFTSize / float64(sampleRate)))
		k0 = max(k0, 1)
		k1 = min(max(k1, k0+1), FFTSize/2)
		a.bandLo[b], a.bandHi[b] = k0, k1
	}
	return a
}

// Push adds mono samples in [-1, 1] to the ring buffer.
func (a *Analyzer) Push(samples []float32) {
	n := len(samples)
	if n == 0 {
		return
	}
	if n >= FFTSize {
		copy(a.ring, samples[n-FFTSize:])
		a.pos = 0
		a.filled = FFTSize
		return
	}
	first := min(n, FFTSize-a.pos)
	copy(a.ring[a.pos:], samples[:first])
	if n > first {
		copy(a.ring, samples[first:n])
	}
	a.pos = (a.pos + n) % FFTSize
	a.filled = min(a.filled+n, FFTSize)
}

// PushSilence adds frames of silence without allocating a temporary slice.
func (a *Analyzer) PushSilence(frames int) {
	if frames <= 0 {
		return
	}
	if frames >= FFTSize {
		clear(a.ring)
		a.pos = 0
		a.filled = FFTSize
		return
	}
	first := min(frames, FFTSize-a.pos)
	clear(a.ring[a.pos : a.pos+first])
	if frames > first {
		clear(a.ring[:frames-first])
	}
	a.pos = (a.pos + frames) % FFTSize
	a.filled = min(a.filled+frames, FFTSize)
}

// Reset drops samples and bars to silence.
func (a *Analyzer) Reset() {
	clear(a.ring)
	a.pos, a.filled = 0, 0
	clear(a.prev)
}

// HasSignal reports whether the smoothed bars are currently non-zero. The
// capture loop uses it to skip repeated analysis while fully silent.
func (a *Analyzer) HasSignal() bool {
	for _, v := range a.prev {
		if v != 0 {
			return true
		}
	}
	return false
}

// Analyze advances one default 10 ms frame. Prefer AnalyzeAfter in the capture
// loop so the smoothing tracks real elapsed time.
func (a *Analyzer) Analyze() []float32 {
	return a.analyze(Attack, Release)
}

// AnalyzeAfter advances the smoothing by dt of real time. The returned slice
// is reused by the next call; copy it if it must outlive that call.
func (a *Analyzer) AnalyzeAfter(dt time.Duration) []float32 {
	if dt <= 0 {
		return a.Analyze()
	}
	return a.analyze(
		1-math.Exp(-dt.Seconds()/attackTau),
		1-math.Exp(-dt.Seconds()/releaseTau),
	)
}

func (a *Analyzer) analyze(attack, release float64) []float32 {
	clear(a.re)
	clear(a.im)
	if a.filled > 0 {
		// Oldest first: ring holds the last filled samples ending at pos-1.
		start := (a.pos - a.filled + FFTSize) % FFTSize
		for i := 0; i < a.filled; i++ {
			a.re[i] = float64(a.ring[(start+i)%FFTSize]) * a.window[i] * 2 / a.windowSum
		}
	}
	FFT(a.re, a.im)
	for b := 0; b < Bands; b++ {
		peak := 0.0
		for k := a.bandLo[b]; k < a.bandHi[b]; k++ {
			mag := math.Hypot(a.re[k], a.im[k])
			if mag > peak {
				peak = mag
			}
		}
		db := 20 * math.Log10(peak+1e-9)
		target := float32((db - floorDB) / (ceilDB - floorDB))
		target = min(max(target, 0), 1)
		if target > a.prev[b] {
			a.prev[b] += (target - a.prev[b]) * float32(attack)
		} else {
			a.prev[b] += (target - a.prev[b]) * float32(release)
		}
		if a.prev[b] < 0.0005 {
			a.prev[b] = 0
		}
	}
	return a.prev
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

// LoadInto copies the snapshot into dst without allocating. Missing bands are
// written as zero; bands beyond Bands are also zeroed.
func (l *Latest) LoadInto(dst []float32) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	for i := range dst {
		if i < Bands {
			dst[i] = l.bands[i]
		} else {
			dst[i] = 0
		}
	}
}

// Load returns a fresh copy of the snapshot.
func (l *Latest) Load() []float32 {
	out := make([]float32, Bands)
	l.LoadInto(out)
	return out
}

// Clear sets the snapshot to silence.
func (l *Latest) Clear() { l.Store(nil) }
