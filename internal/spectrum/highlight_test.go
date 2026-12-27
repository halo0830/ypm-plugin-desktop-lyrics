package spectrum

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const testFrame = 16 * time.Millisecond

func testBands(level float32) []float32 {
	b := make([]float32, Bands)
	for i := range b {
		b[i] = level
	}
	return b
}

// advance runs the highlighter until phase is reached (or the limit expires).
func advance(h *Highlighter, bands []float32, phase highlightPhase, limit int) bool {
	for i := 0; i < limit; i++ {
		if h.phase == phase {
			return true
		}
		h.Update(testFrame, bands)
	}
	return h.phase == phase
}

func TestHighlighterPicksTwoToFiveDistinctBars(t *testing.T) {
	h := NewHighlighter(12345)
	bands := testBands(0.45)
	// Vary the signal slightly so candidate heights differ.
	for i := range bands {
		bands[i] += float32(i%5) * 0.08
	}
	prev := h.phase
	cycles := 0
	counts := map[int]bool{}
	sets := map[string]bool{}
	for step := 0; step < int(60*time.Second/testFrame); step++ {
		levels := h.Update(testFrame, bands)
		if len(levels) != Bands {
			t.Fatalf("levels length = %d, want %d", len(levels), Bands)
		}
		lit := 0
		for _, v := range levels {
			if v < 0 || v > 1 {
				t.Fatalf("level %v outside [0,1]", v)
			}
			if v > 0.0001 {
				lit++
			}
		}
		if lit > HighlightMax {
			t.Fatalf("lit %d bars, max is %d", lit, HighlightMax)
		}
		if h.phase == highlightHold {
			if len(h.selected) < HighlightMin || len(h.selected) > HighlightMax {
				t.Fatalf("held set size = %d, want %d..%d", len(h.selected), HighlightMin, HighlightMax)
			}
			if lit != len(h.selected) {
				t.Fatalf("lit %d bars in hold, selected %d", lit, len(h.selected))
			}
			for _, idx := range h.selected {
				if h.levels[idx] < 0.999 {
					t.Fatalf("selected bar %d level = %v in hold", idx, h.levels[idx])
				}
			}
			counts[len(h.selected)] = true
		}
		if h.phase == highlightIn && prev == highlightGap {
			cycles++
			if len(h.selected) < HighlightMin || len(h.selected) > HighlightMax {
				t.Fatalf("new set size = %d, want %d..%d", len(h.selected), HighlightMin, HighlightMax)
			}
			seen := map[int]bool{}
			for _, idx := range h.selected {
				if idx < 0 || idx >= Bands {
					t.Fatalf("selected index %d out of range", idx)
				}
				if seen[idx] {
					t.Fatalf("duplicate selected index %d", idx)
				}
				seen[idx] = true
			}
			sets[fmt.Sprint(h.selected)] = true
		}
		prev = h.phase
	}
	if cycles < 10 {
		t.Fatalf("only %d highlight cycles in 60s", cycles)
	}
	if len(counts) < 3 {
		t.Errorf("only observed highlight counts %v; want varied 2..5", counts)
	}
	if len(sets) < 3 {
		t.Errorf("only %d distinct highlight sets in 60s", len(sets))
	}
}

func TestHighlighterEnvelopeOrder(t *testing.T) {
	h := NewHighlighter(3)
	bands := testBands(0.5)
	if !advance(h, bands, highlightIn, 500) {
		t.Fatal("never reached fade-in")
	}
	// Let fade-in advance a few frames: level should be in (0,1).
	for i := 0; i < 3; i++ {
		h.Update(testFrame, bands)
	}
	idx := h.selected[0]
	if h.phase == highlightIn {
		if lv := h.levels[idx]; lv <= 0 || lv >= 1 {
			t.Fatalf("fade-in level = %v, want inside (0,1)", lv)
		}
	}
	if !advance(h, bands, highlightHold, 500) {
		t.Fatal("never reached hold")
	}
	if h.levels[idx] < 0.999 {
		t.Fatalf("hold level = %v, want 1", h.levels[idx])
	}
	if !advance(h, bands, highlightOut, 500) {
		t.Fatal("never reached fade-out")
	}
	if !advance(h, bands, highlightGap, 500) {
		t.Fatal("never reached gap")
	}
	if h.selected != nil {
		t.Fatalf("selected = %v after fade-out, want nil", h.selected)
	}
	for i, lv := range h.levels {
		if lv != 0 {
			t.Fatalf("level[%d] = %v after fade-out, want 0", i, lv)
		}
	}
}

func TestHighlighterSilenceFadesOutAndDoesNotRestart(t *testing.T) {
	h := NewHighlighter(7)
	bands := testBands(0.5)
	if !advance(h, bands, highlightHold, 1000) {
		t.Fatal("never reached hold")
	}
	zeros := make([]float32, Bands)
	// 640 ms of silence is more than enough for the 180 ms fade-out.
	for i := 0; i < 40; i++ {
		h.Update(testFrame, zeros)
	}
	if h.phase != highlightGap || h.selected != nil {
		t.Fatalf("after silence: phase=%v selected=%v, want gap/nil", h.phase, h.selected)
	}
	for i, lv := range h.levels {
		if lv != 0 {
			t.Fatalf("silence left level[%d] = %v", i, lv)
		}
	}
	// Staying silent must not start a new highlight or any timer leak.
	for i := 0; i < 125; i++ {
		levels := h.Update(testFrame, zeros)
		for j, lv := range levels {
			if lv != 0 {
				t.Fatalf("level[%d] = %v during continued silence", j, lv)
			}
		}
		if h.selected != nil || h.phase != highlightGap {
			t.Fatalf("highlight restarted during silence: phase=%v selected=%v", h.phase, h.selected)
		}
	}
	// Audio returns: a new set must appear after the gap.
	prev := h.phase
	restarted := 0
	for i := 0; i < 200; i++ {
		h.Update(testFrame, bands)
		if h.phase == highlightIn && prev == highlightGap {
			restarted++
		}
		prev = h.phase
	}
	if restarted == 0 {
		t.Fatal("no highlight after audio returned")
	}
}

func TestHighlighterWaitsForTwoCandidateBars(t *testing.T) {
	h := NewHighlighter(9)
	bands := make([]float32, Bands)
	bands[3] = 0.9 // only one bar carries signal
	for i := 0; i < 1000; i++ {
		levels := h.Update(testFrame, bands)
		if h.phase != highlightGap || h.selected != nil {
			t.Fatalf("started highlight with one candidate: phase=%v selected=%v", h.phase, h.selected)
		}
		for j, lv := range levels {
			if lv != 0 {
				t.Fatalf("level[%d] = %v with one candidate", j, lv)
			}
		}
	}
}

func TestHighlighterShortBandsAndReset(t *testing.T) {
	h := NewHighlighter(1)
	// Nil and short slices must be safe and count as silence.
	for i := 0; i < 20; i++ {
		if levels := h.Update(testFrame, nil); len(levels) != Bands {
			t.Fatalf("nil bands returned %d levels", len(levels))
		}
		h.Update(testFrame, []float32{1, 1, 1})
	}
	h.Update(-time.Second, testBands(0.5)) // negative dt is treated as 0
	h.Update(time.Hour, testBands(0.5))    // large dt is clamped
	bands := testBands(0.5)
	if !advance(h, bands, highlightHold, 1000) {
		t.Fatal("never reached hold")
	}
	h.Reset()
	if h.phase != highlightGap || h.selected != nil {
		t.Fatalf("after Reset: phase=%v selected=%v", h.phase, h.selected)
	}
	for i, lv := range h.levels {
		if lv != 0 {
			t.Fatalf("after Reset level[%d] = %v", i, lv)
		}
	}
}

func TestHighlighterSeedsReproducible(t *testing.T) {
	sig := func(seed int64) string {
		h := NewHighlighter(seed)
		bands := testBands(0.5)
		var sb strings.Builder
		prev := h.phase
		for i := 0; i < 3000; i++ {
			h.Update(testFrame, bands)
			if h.phase == highlightIn && prev == highlightGap {
				fmt.Fprintf(&sb, "%v;", h.selected)
			}
			prev = h.phase
		}
		return sb.String()
	}
	a := sig(1)
	if b := sig(1); a != b {
		t.Fatalf("same seed gave different sequences: %s vs %s", a, b)
	}
	if c := sig(2); a == c {
		t.Fatalf("different seeds gave the same sequence: %s", a)
	}
}
