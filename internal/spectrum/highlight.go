package spectrum

import (
	"math/rand"
	"sort"
	"time"
)

const (
	// HighlightMin and HighlightMax bound how many bars are lit at once.
	HighlightMin = 2
	HighlightMax = 5

	highlightAudibleMin   = 0.06
	highlightCandidateMin = 0.04
	highlightFadeIn       = 130 * time.Millisecond
	highlightFadeOut      = 180 * time.Millisecond
	highlightHoldMin      = 400 * time.Millisecond
	highlightHoldMax      = 800 * time.Millisecond
	highlightGapMin       = 180 * time.Millisecond
	highlightGapMax       = 400 * time.Millisecond
)

type highlightPhase uint8

const (
	highlightGap highlightPhase = iota
	highlightIn
	highlightHold
	highlightOut
)

// Highlighter chooses which spectrum bars get a random highlight. Every so
// often it selects 2-5 distinct bars that currently carry signal, fades them
// in, holds them for a while, fades them out and then leaves a short gap
// before choosing the next set. Only one set is active at a time, so at most
// five bars are highlighted. Silence stops the effect until audio returns.
//
// Highlighter is not safe for concurrent use; the UI thread owns it.
type Highlighter struct {
	rng      *rand.Rand
	phase    highlightPhase
	timer    time.Duration
	selected []int
	levels   []float32
}

// NewHighlighter returns a highlighter. A fixed seed makes the sequence
// reproducible for tests; the app seeds it from the clock.
func NewHighlighter(seed int64) *Highlighter {
	h := &Highlighter{
		rng:    rand.New(rand.NewSource(seed)),
		levels: make([]float32, Bands),
	}
	h.Reset()
	return h
}

// Reset clears any highlight and returns to the idle gap.
func (h *Highlighter) Reset() {
	clear(h.levels)
	h.selected = nil
	h.phase = highlightGap
	h.timer = highlightGapMin
}

// Update advances the animation by dt and returns the highlight strength for
// each of the Bands bars, from 0 (normal bar) to 1 (fully lit). A nil or short
// bands slice is treated as missing signal.
func (h *Highlighter) Update(dt time.Duration, bands []float32) []float32 {
	if dt < 0 {
		dt = 0
	}
	if dt > 100*time.Millisecond {
		dt = 100 * time.Millisecond
	}
	audible := maxBand(bands) >= highlightAudibleMin
	if !audible {
		// Sound stopped during fade-in or hold: fade the current set out now.
		if h.phase == highlightIn || h.phase == highlightHold {
			h.phase = highlightOut
			h.timer = highlightFadeOut
		}
	}

	remaining := dt
	for remaining > 0 {
		// During silence the gap timer does not run, so no new set can start.
		if !audible && h.phase == highlightGap {
			break
		}
		step := remaining
		if h.timer < step {
			step = h.timer
		}
		if step < 0 {
			step = 0
		}
		switch h.phase {
		case highlightIn:
			inc := float32(step) / float32(highlightFadeIn)
			for _, i := range h.selected {
				if i >= 0 && i < len(h.levels) {
					h.levels[i] = min(1, h.levels[i]+inc)
				}
			}
		case highlightHold:
			for _, i := range h.selected {
				if i >= 0 && i < len(h.levels) {
					h.levels[i] = 1
				}
			}
		case highlightOut:
			dec := float32(step) / float32(highlightFadeOut)
			for i := range h.levels {
				h.levels[i] = max(0, h.levels[i]-dec)
			}
		}
		h.timer -= step
		remaining -= step
		if h.timer > 0 {
			continue
		}
		switch h.phase {
		case highlightIn:
			h.phase = highlightHold
			h.timer = h.randomDuration(highlightHoldMin, highlightHoldMax)
		case highlightHold:
			h.phase = highlightOut
			h.timer = highlightFadeOut
		case highlightOut:
			clear(h.levels)
			h.selected = nil
			h.phase = highlightGap
			h.timer = h.randomDuration(highlightGapMin, highlightGapMax)
		case highlightGap:
			if audible {
				if sel := h.pick(bands); len(sel) >= HighlightMin {
					h.selected = sel
					h.phase = highlightIn
					h.timer = highlightFadeIn
				} else {
					// Fewer than two bars carry signal; try again shortly.
					h.timer = highlightGapMin
				}
			} else {
				h.timer = highlightGapMin
			}
		}
	}
	return h.levels
}

func (h *Highlighter) randomDuration(lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return lo + time.Duration(h.rng.Int63n(int64(hi-lo)+1))
}

// pick chooses 2-5 distinct bars among those that currently have signal.
func (h *Highlighter) pick(bands []float32) []int {
	candidates := make([]int, 0, Bands)
	for i := 0; i < Bands && i < len(bands); i++ {
		if bands[i] >= highlightCandidateMin {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) < HighlightMin {
		return nil
	}
	want := HighlightMin + h.rng.Intn(HighlightMax-HighlightMin+1)
	if want > len(candidates) {
		want = len(candidates)
	}
	perm := h.rng.Perm(len(candidates))[:want]
	selected := make([]int, want)
	for j, p := range perm {
		selected[j] = candidates[p]
	}
	sort.Ints(selected)
	return selected
}

func maxBand(bands []float32) float32 {
	var m float32
	for i := 0; i < Bands && i < len(bands); i++ {
		if bands[i] > m {
			m = bands[i]
		}
	}
	return m
}
