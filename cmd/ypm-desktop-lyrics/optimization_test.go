package main

import (
	"math"
	"strings"
	"testing"
	"time"

	"ypm-plugin-desktop-lyrics/internal/lyrics"
	"ypm-plugin-desktop-lyrics/internal/protocol"
	"ypm-plugin-desktop-lyrics/internal/timeline"
	"ypm-plugin-desktop-lyrics/internal/wasapi"
)

func TestKaraokeTimingsCacheAndInvalidation(t *testing.T) {
	a := &app{
		cfg:       protocol.Config{Karaoke: true, Translation: "both", Lang: "zh-CN"}.Normalize(),
		lyricsGen: 1,
	}
	line := lyrics.Line{
		Start: 0, End: 2000, Text: "Hello world", Translation: "你好世界",
		Words: []protocol.Word{{Start: 0, End: 1000, Text: "Hello "}, {Start: 1000, End: 2000, Text: "world"}},
	}
	m1, s1 := a.karaokeTimingsFor(0, line, "both")
	if len(m1) == 0 || len(s1) == 0 {
		t.Fatalf("missing timings: main=%d sub=%d", len(m1), len(s1))
	}
	m2, s2 := a.karaokeTimingsFor(0, line, "both")
	if &m1[0] != &m2[0] || &s1[0] != &s2[0] {
		t.Fatal("same line/mode did not reuse cached timings")
	}
	a.lyricsGen++
	m3, _ := a.karaokeTimingsFor(0, line, "both")
	if &m3[0] == &m1[0] {
		t.Fatal("new lyrics generation did not invalidate timing cache")
	}
	m4, _ := a.karaokeTimingsFor(0, line, "original")
	if &m4[0] == &m3[0] {
		t.Fatal("translation mode change did not invalidate timing cache")
	}
	a.cfg.Karaoke = false
	m5, s5 := a.karaokeTimingsFor(0, line, "both")
	if m5 != nil || s5 != nil {
		t.Fatal("karaoke off should return nil timings")
	}
}

func TestPlainLineTimingCap(t *testing.T) {
	a := &app{
		cfg:       protocol.Config{Karaoke: true, Translation: "both", Lang: "zh-CN"}.Normalize(),
		lyricsGen: 1,
	}
	plain := lyrics.Line{
		Start: 0, End: 20000, Text: "第一行歌词",
		Translation: "This is a much longer translation of the line",
	}
	m, s := a.karaokeTimingsFor(0, plain, "both")
	if len(m) == 0 || len(s) == 0 {
		t.Fatalf("missing timings: main=%d sub=%d", len(m), len(s))
	}
	if m[0].Start != 0 || m[len(m)-1].End != 10000 {
		t.Fatalf("plain main end = %d, want 10000", m[len(m)-1].End)
	}
	if s[len(s)-1].End != 10000 {
		t.Fatalf("plain translation end = %d, want 10000 (same as original)", s[len(s)-1].End)
	}
	a.mainTiming, a.subTiming = m, s
	if !a.karaokeAnimatingAt(3000) || !a.karaokeAnimatingAt(9999) || a.karaokeAnimatingAt(10000) {
		t.Fatal("plain sweep should become static at the capped end")
	}

	// Ordinary lines (span <= 10s) keep their whole span; they must not finish
	// ahead of the singer. This is the regression that made karaoke feel early.
	a.lyricsGen++
	ordinary := lyrics.Line{Start: 0, End: 4000, Text: "第一行歌词", Translation: "ordinary line"}
	mOrd, sOrd := a.karaokeTimingsFor(1, ordinary, "both")
	if len(mOrd) == 0 || mOrd[len(mOrd)-1].End != 4000 {
		t.Fatalf("ordinary main ended early: %+v", mOrd)
	}
	if len(sOrd) == 0 || sOrd[len(sOrd)-1].End != 4000 {
		t.Fatalf("ordinary translation ended early: %+v", sOrd)
	}
	a.mainTiming, a.subTiming = mOrd, sOrd
	if !a.karaokeAnimatingAt(3000) || a.karaokeAnimatingAt(4000) {
		t.Fatal("ordinary 4s line should stay animated until its own end")
	}

	// Valid word timings are never shortened, and the translation keeps their span.
	a.lyricsGen++
	worded := lyrics.Line{
		Start: 0, End: 20000, Text: "ab", Translation: "甲乙丙丁",
		Words: []protocol.Word{{Start: 0, End: 2000, Text: "a"}, {Start: 8000, End: 10000, Text: "b"}},
	}
	m2, s2 := a.karaokeTimingsFor(0, worded, "both")
	if len(m2) != 2 || m2[len(m2)-1].End != 10000 {
		t.Fatalf("word timings were capped: %+v", m2)
	}
	if len(s2) != 4 || s2[len(s2)-1].End != 10000 {
		t.Fatalf("translation over words was capped: %+v", s2)
	}

	// Mismatched words fall back to the uniform estimate, which is capped too.
	a.lyricsGen++
	bad := lyrics.Line{
		Start: 0, End: 20000, Text: "第一行歌词",
		Words: []protocol.Word{{Start: 0, End: 5000, Text: "不匹配"}},
	}
	m3, _ := a.karaokeTimingsFor(0, bad, "original")
	if len(m3) == 0 || m3[len(m3)-1].End != 10000 {
		t.Fatalf("mismatched words fallback end = %+v, want 10000", m3)
	}

	// Short plain lines keep their original end.
	a.lyricsGen++
	short := lyrics.Line{Start: 1000, End: 1800, Text: "第一行歌词"}
	m4, _ := a.karaokeTimingsFor(0, short, "original")
	if len(m4) == 0 || m4[0].Start != 1000 || m4[len(m4)-1].End != 1800 {
		t.Fatalf("short plain line timings = %+v", m4)
	}
}

func TestLongPlainLineCapsAndGoesStaticUntilNextLine(t *testing.T) {
	now := time.UnixMilli(3_000_000)
	a := schedulingApp(now)
	a.cfg = protocol.Config{Karaoke: true, Translation: "both", Lang: "zh-CN"}.Normalize()
	a.lyrics = lyrics.View{Lines: []lyrics.Line{
		{Start: 0, End: 20000, Text: "第一行歌词", Translation: "first line"},
		{Start: 20000, End: 22000, Text: "第二行歌词"},
	}}
	a.mainTiming, a.subTiming = a.karaokeTimingsFor(0, a.lyrics.Lines[0], "both")
	a.anchor.Position = 12000
	a.anchor.At = now.UnixMilli()
	if a.karaokeAnimatingAt(12000) {
		t.Fatal("long plain sweep should have finished before the remaining gap")
	}
	a.scheduleLyricWake(now)
	if want := now.Add(8 * time.Second); !a.karaokeNextAt.Equal(want) {
		t.Fatalf("next line wake = %v, want %v", a.karaokeNextAt, want)
	}
	if got := a.tickIntervalAt(now); got != staticTick {
		t.Fatalf("capped gap interval = %v, want %v", got, staticTick)
	}
	if a.karaokeRenderDue(now) {
		t.Fatal("capped plain line should not render during the gap")
	}
	if !a.karaokeRenderDue(now.Add(8 * time.Second)) {
		t.Fatal("next line start should still wake and render")
	}
}

func schedulingApp(now time.Time) *app {
	return &app{
		cfg:      protocol.Config{Karaoke: true}.Normalize(),
		anchor:   timeline.Anchor{Playing: true, Position: 0, At: now.UnixMilli()},
		lyr:      &overlayWindow{visible: true},
		spec:     &overlayWindow{visible: true},
		hasState: true,
		state:    protocol.State{Track: &protocol.Track{}},
	}
}

func TestTickIntervalSelection(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	a := schedulingApp(now)
	a.cfg.Spectrum = true
	if got := a.tickIntervalAt(now); got != staticTick {
		t.Fatalf("karaoke static interval = %v, want %v", got, staticTick)
	}
	a.mainTiming = []lyrics.RuneTiming{{Start: 0, End: 1000}}
	a.anchor.Position = 100
	a.anchor.At = now.UnixMilli()
	if got := a.tickIntervalAt(now); got != fastTick {
		t.Fatalf("karaoke sweep interval = %v, want %v", got, fastTick)
	}
	a.anchor.Playing = false
	if got := a.tickIntervalAt(now); got != slowTick {
		t.Fatalf("paused interval = %v, want %v", got, slowTick)
	}
	a.anchor.Playing = true
	a.cfg.Karaoke = false
	if got := a.tickIntervalAt(now); got != staticTick {
		t.Fatalf("karaoke off static interval = %v, want %v", got, staticTick)
	}
	a.capture = &wasapi.Capture{}
	if got := a.tickIntervalAt(now); got != specTick {
		t.Fatalf("live spectrum interval = %v, want %v", got, specTick)
	}
	a.spec.visible = false
	if got := a.tickIntervalAt(now); got != staticTick {
		t.Fatalf("hidden spectrum static interval = %v, want %v", got, staticTick)
	}
	a.cfg.Karaoke = true
	a.mainTiming = nil
	a.karaokeNextAt = now.Add(300 * time.Millisecond)
	if got := a.tickIntervalAt(now); got != 300*time.Millisecond {
		t.Fatalf("next rune interval = %v, want 300ms", got)
	}
	a.karaokeNextAt = now.Add(2 * time.Second)
	if got := a.tickIntervalAt(now); got != staticTick {
		t.Fatalf("far next rune interval = %v, want %v", got, staticTick)
	}
	a.karaokeNextAt = now.Add(-time.Second)
	if got := a.tickIntervalAt(now); got != minWakeGap {
		t.Fatalf("overdue rune interval = %v, want %v", got, minWakeGap)
	}
}

func TestFrameSlotsStaggerLyricsAndSpectrum(t *testing.T) {
	lyricCount, specCount := 0, 0
	for phase := uint8(0); phase < 4; phase++ {
		lyric, spec := frameSlots(phase, true)
		if lyric && spec {
			t.Fatalf("phase %d allows both windows in one tick", phase)
		}
		if lyric != (phase != 0) || spec != (phase == 0) {
			t.Fatalf("phase %d slots = lyric:%v spectrum:%v", phase, lyric, spec)
		}
		if lyric {
			lyricCount++
		}
		if spec {
			specCount++
		}
	}
	if lyricCount != 3 || specCount != 1 {
		t.Fatalf("four-tick cycle = %d lyric, %d spectrum; want 3, 1", lyricCount, specCount)
	}
	for phase := uint8(0); phase < 4; phase++ {
		if lyric, spec := frameSlots(phase, false); !lyric || !spec {
			t.Fatalf("single-window phase %d slots = lyric:%v spectrum:%v, want both allowed", phase, lyric, spec)
		}
	}
}

func TestDualWindowTickIntervalAndFinalFrame(t *testing.T) {
	now := time.UnixMilli(2_000_000)
	a := schedulingApp(now)
	a.cfg.Spectrum = true
	a.mainTiming = []lyrics.RuneTiming{{Start: 0, End: 1000}}
	a.anchor.Position = 100
	a.anchor.At = now.UnixMilli()
	a.capture = &wasapi.Capture{}
	if got := a.tickIntervalAt(now); got != dualTick {
		t.Fatalf("dual animation interval = %v, want %v", got, dualTick)
	}
	a.spec.visible = false
	if got := a.tickIntervalAt(now); got != fastTick {
		t.Fatalf("lyrics-only interval = %v, want %v", got, fastTick)
	}
	a.spec.visible = true
	a.cfg.Spectrum = false
	if got := a.tickIntervalAt(now); got != fastTick {
		t.Fatalf("spectrum-off interval = %v, want %v", got, fastTick)
	}

	// The last painted frame was still animating; the sweep now ends. A final
	// frame is due and must stay due even when a scheduling slot withholds it.
	a.cfg.Spectrum = true
	a.mainTiming = []lyrics.RuneTiming{{Start: 0, End: 100}}
	a.anchor.Position = 100
	a.karaokeWasActive = true
	if !a.karaokeRenderDue(now) {
		t.Fatal("final frame after a sweep should be due")
	}
	if lyric, _ := frameSlots(0, true); lyric {
		t.Fatal("phase 0 should withhold the lyrics repaint")
	}
	if !a.karaokeRenderDue(now.Add(dualTick)) || !a.karaokeWasActive {
		t.Fatal("withholding a frame must not lose the pending final repaint")
	}
}

func TestKaraokeAnimatingAt(t *testing.T) {
	a := &app{cfg: protocol.Config{Karaoke: true}}
	a.mainTiming = []lyrics.RuneTiming{{Start: 10, End: 20}, {Start: 30, End: 40}}
	for _, tc := range []struct {
		pos  int64
		want bool
	}{{9, false}, {10, true}, {19, true}, {20, false}, {25, false}, {30, true}, {40, false}} {
		if got := a.karaokeAnimatingAt(tc.pos); got != tc.want {
			t.Fatalf("karaokeAnimatingAt(%d) = %v, want %v", tc.pos, got, tc.want)
		}
	}
	a.subTiming = []lyrics.RuneTiming{{Start: 100, End: 200}}
	if !a.karaokeAnimatingAt(150) {
		t.Fatal("translation sweep should count as animating")
	}
	a.cfg.Karaoke = false
	if a.karaokeAnimatingAt(15) {
		t.Fatal("karaoke off should not animate even with timings present")
	}
}

func TestNextLyricEvent(t *testing.T) {
	a := &app{lyrics: lyrics.View{Lines: []lyrics.Line{
		{Start: 1000, End: 3000, Text: "ab"},
		{Start: 5000, End: 6000, Text: "cd"},
	}}}
	a.mainTiming = []lyrics.RuneTiming{{Start: 1000, End: 1500}, {Start: 2000, End: 3000}}
	for _, tc := range []struct {
		pos  int64
		want int64
		ok   bool
	}{
		{500, 1000, true},  // preview before the first line
		{1200, 2000, true}, // next rune
		{1800, 2000, true}, // gap between runes
		{3000, 5000, true}, // after the sweep, next line
		{4500, 5000, true},
		{6000, 0, false}, // last line finished
	} {
		got, ok := a.nextLyricEvent(tc.pos)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("nextLyricEvent(%d) = %d,%v want %d,%v", tc.pos, got, ok, tc.want, tc.ok)
		}
	}
	a.lyrics.Lines = a.lyrics.Lines[:1]
	if _, ok := a.nextLyricEvent(3500); ok {
		t.Fatal("finished single line should have no next event")
	}
	a.lyrics.Untimed = true
	if _, ok := a.nextLyricEvent(1200); ok {
		t.Fatal("untimed lyrics should have no rune events")
	}
}

func TestScheduleLyricWakeAndRenderDue(t *testing.T) {
	now := time.UnixMilli(2_000_000)
	a := schedulingApp(now)
	a.lyrics = lyrics.View{Lines: []lyrics.Line{
		{Start: 1000, End: 3000, Text: "ab"},
		{Start: 5000, End: 6000, Text: "cd"},
	}}
	a.mainTiming = []lyrics.RuneTiming{{Start: 1000, End: 1500}, {Start: 2000, End: 3000}}
	a.anchor.Position = 1200
	a.anchor.At = now.UnixMilli()
	a.karaokeWasActive = true
	a.scheduleLyricWake(now)
	if !a.karaokeNextAt.IsZero() {
		t.Fatalf("active sweep scheduled a sleep until %v", a.karaokeNextAt)
	}
	if !a.karaokeRenderDue(now) {
		t.Fatal("active rune should render")
	}
	gap := now.Add(300 * time.Millisecond) // position 1500: first rune ended
	a.scheduleLyricWake(gap)
	if want := gap.Add(500 * time.Millisecond); !a.karaokeNextAt.Equal(want) {
		t.Fatalf("next rune wake = %v, want %v", a.karaokeNextAt, want)
	}
	if !a.karaokeRenderDue(gap) {
		t.Fatal("the fully-sung final frame must still be rendered")
	}
	a.karaokeWasActive = false // what render records after that final frame
	if a.karaokeRenderDue(gap) {
		t.Fatal("static lyric gap should not render until the next event")
	}
	if got := a.tickIntervalAt(gap); got != 500*time.Millisecond {
		t.Fatalf("gap interval = %v, want 500ms", got)
	}
	due := gap.Add(500 * time.Millisecond)
	if !a.karaokeRenderDue(due) {
		t.Fatal("next rune start should render")
	}
	after := now.Add(2300 * time.Millisecond) // position 3500: line sweep done
	a.karaokeWasActive = false
	a.scheduleLyricWake(after)
	if want := after.Add(1500 * time.Millisecond); !a.karaokeNextAt.Equal(want) {
		t.Fatalf("next line wake = %v, want %v", a.karaokeNextAt, want)
	}
	if a.karaokeRenderDue(after) {
		t.Fatal("finished line before the next line should be static")
	}
	if got := a.tickIntervalAt(after); got != staticTick {
		t.Fatalf("long instrumental interval = %v, want %v", got, staticTick)
	}
	nextLine := after.Add(1500 * time.Millisecond)
	if !a.karaokeRenderDue(nextLine) {
		t.Fatal("next line start should render")
	}
	// Once the last line has been rendered there is no further event: karaoke
	// must stay on the static maintenance tick without periodic renders.
	a.mainTiming = nil
	a.scheduleLyricWake(nextLine)
	if !a.karaokeNextAt.IsZero() {
		t.Fatalf("last line still scheduled a wake at %v", a.karaokeNextAt)
	}
	if a.karaokeRenderDue(nextLine) {
		t.Fatal("last line should not keep rendering after its sweep")
	}
	if got := a.tickIntervalAt(nextLine); got != staticTick {
		t.Fatalf("last line interval = %v, want %v", got, staticTick)
	}
	a.lyrics = lyrics.View{}
	a.scheduleLyricWake(nextLine)
	if a.karaokeRenderDue(nextLine) {
		t.Fatal("pure music/placeholder should not re-render every tick")
	}
	a.cfg.Karaoke = false
	a.lastRender = nextLine.Add(-2 * time.Second)
	if a.karaokeRenderDue(nextLine) {
		t.Fatal("karaoke off pure music must not poll based on lastRender")
	}
}

func TestKaraokeOffSchedulesLineChanges(t *testing.T) {
	now := time.UnixMilli(4_000_000)
	a := schedulingApp(now)
	a.cfg.Karaoke = false
	a.lyrics = lyrics.View{Lines: []lyrics.Line{
		{Start: 0, End: 5000, Text: "第一行"},
		{Start: 5000, End: 10000, Text: "第二行"},
		{Start: 10000, End: 12000, Text: "第三行"},
	}}
	a.anchor.Position = 1000
	a.anchor.At = now.UnixMilli()
	a.scheduleLyricWake(now)
	if want := now.Add(4 * time.Second); !a.karaokeNextAt.Equal(want) {
		t.Fatalf("karaoke off next line wake = %v, want %v", a.karaokeNextAt, want)
	}
	if got := a.tickIntervalAt(now); got != staticTick {
		t.Fatalf("karaoke off line gap interval = %v, want %v", got, staticTick)
	}
	if a.karaokeRenderDue(now) {
		t.Fatal("karaoke off static line should not render")
	}
	a.lastRender = now.Add(-2 * time.Second)
	if a.karaokeRenderDue(now) {
		t.Fatal("karaoke off must not poll based on lastRender")
	}
	lineChange := now.Add(4 * time.Second)
	if !a.karaokeRenderDue(lineChange) {
		t.Fatal("karaoke off next line start should still render")
	}
	// After that line has rendered, the following line is scheduled the same way.
	a.anchor.Position = 5000
	a.anchor.At = lineChange.UnixMilli()
	a.scheduleLyricWake(lineChange)
	if want := lineChange.Add(5 * time.Second); !a.karaokeNextAt.Equal(want) {
		t.Fatalf("karaoke off following line wake = %v, want %v", a.karaokeNextAt, want)
	}
	if a.karaokeRenderDue(lineChange) {
		t.Fatal("after a line change, the gap should be static again")
	}
	if !a.karaokeRenderDue(lineChange.Add(5 * time.Second)) {
		t.Fatal("karaoke off third line start should render")
	}
	// The last line has no further event; untimed and placeholder lyrics have none.
	afterAll := lineChange.Add(7 * time.Second)
	a.anchor.Position = 12000
	a.anchor.At = afterAll.UnixMilli()
	a.scheduleLyricWake(afterAll)
	if !a.karaokeNextAt.IsZero() || a.karaokeRenderDue(afterAll) {
		t.Fatal("karaoke off last line should stay static")
	}
	a.lyrics = lyrics.View{}
	a.scheduleLyricWake(afterAll)
	if !a.karaokeNextAt.IsZero() || a.karaokeRenderDue(afterAll) {
		t.Fatal("karaoke off placeholder should not schedule or render")
	}
	a.lyrics = lyrics.View{Untimed: true, Lines: []lyrics.Line{{Start: 0, Text: "unsynced"}}}
	a.scheduleLyricWake(afterAll)
	if !a.karaokeNextAt.IsZero() || a.karaokeRenderDue(afterAll) {
		t.Fatal("karaoke off untimed lyrics should not schedule or render")
	}
}

func TestSpectrumQuantization(t *testing.T) {
	const contentH, scale = float32(100), float32(1.25)
	px := func(v float32) int {
		return int(math.Round(float64((2 + v*(contentH-2)) * scale)))
	}
	if got := px(spectrumBarValue(0, contentH, scale)); got != 3 {
		t.Fatalf("zero bar pixels = %d, want 3", got)
	}
	if got := px(spectrumBarValue(1, contentH, scale)); got != 125 {
		t.Fatalf("full bar pixels = %d, want 125", got)
	}
	// Two heights inside the same device pixel snap to the same visual value.
	low := spectrumBarValue(0.500, contentH, scale)
	alsoLow := spectrumBarValue(0.505, contentH, scale)
	if low != alsoLow {
		t.Fatalf("sub-pixel heights differ after snapping: %v vs %v", low, alsoLow)
	}
	if high := spectrumBarValue(0.53, contentH, scale); high == low {
		t.Fatal("a full-pixel height change was snapped away")
	}
	if got := px(spectrumBarValue(-1, contentH, scale)); got != 3 {
		t.Fatalf("negative bar pixels = %d, want 3", got)
	}
	if got := px(spectrumBarValue(2, contentH, scale)); got != 125 {
		t.Fatalf("oversized bar pixels = %d, want 125", got)
	}
	if got := spectrumBarValue(0.4, 2, 1); got != 0.4 {
		t.Fatalf("fallback bar value = %v, want 0.4", got)
	}
	// Highlights snap to 1/32 steps and clamp to [0, 1].
	if got := spectrumHighlightValue(0.007); got != 0 {
		t.Fatalf("tiny highlight = %v, want 0", got)
	}
	if got := spectrumHighlightValue(0.505); got != 0.5 {
		t.Fatalf("highlight 0.505 = %v, want 0.5", got)
	}
	if got := spectrumHighlightValue(0.509); got != 0.5 {
		t.Fatalf("highlight 0.509 = %v, want 0.5", got)
	}
	if got := spectrumHighlightValue(0.52); got != 0.53125 {
		t.Fatalf("highlight 0.52 = %v, want 0.53125", got)
	}
	if got := spectrumHighlightValue(1.5); got != 1 {
		t.Fatalf("highlight clamp = %v, want 1", got)
	}
	// Raw values that snap to the same values compare equal and skip a repaint.
	if !bandsEqual([]float32{low, 0.5}, []float32{alsoLow, 0.5}) {
		t.Fatal("same snapped frame reported different")
	}
	if bandsEqual([]float32{low}, []float32{spectrumBarValue(0.53, contentH, scale)}) {
		t.Fatal("different snapped frame reported equal")
	}
}

func TestSpectrumBandsEqual(t *testing.T) {
	a := []float32{0, 0.5, 1}
	if !bandsEqual(a, []float32{0, 0.5, 1}) {
		t.Fatal("identical bands reported different")
	}
	if bandsEqual(a, []float32{0, 0.5, 1, 0}) || bandsEqual(a, []float32{0, 0.51, 1}) {
		t.Fatal("different bands reported equal")
	}
}

func TestPaletteCache(t *testing.T) {
	a := newApp(t.TempDir())
	if a.textR != 0xFF || a.textG != 0xFF || a.textB != 0xFF {
		t.Fatalf("default text color = %04X%02X%02X", a.textR, a.textG, a.textB)
	}
	a.cfg = protocol.Config{Color: "#FFD666", SpectrumColor: "#8FD3FF"}.Normalize()
	a.refreshPalette()
	if a.textR != 0xFF || a.textG != 0xD6 || a.textB != 0x66 {
		t.Fatalf("text color = %02X%02X%02X, want FFD666", a.textR, a.textG, a.textB)
	}
	wantR, wantG, wantB := spectrumHighlightRGB("#8FD3FF")
	if a.specR != 0x8F || a.specG != 0xD3 || a.specB != 0xFF || a.specHiR != wantR || a.specHiG != wantG || a.specHiB != wantB {
		t.Fatalf("spectrum palette = %02X%02X%02X / %02X%02X%02X", a.specR, a.specG, a.specB, a.specHiR, a.specHiG, a.specHiB)
	}
	a.cfg = protocol.Config{Color: "bad", SpectrumColor: "bad"}.Normalize()
	a.refreshPalette()
	if a.textR != 0xFF || a.textG != 0xFF || a.textB != 0xFF || a.specR != 0x8F || a.specG != 0xD3 || a.specB != 0xFF {
		t.Fatal("invalid colors did not fall back to defaults")
	}
}

func TestReadMessagesSkipsOversizedLineAndContinues(t *testing.T) {
	input := "\r\n" +
		strings.Repeat("x", 80) + "\r\n" +
		"{\"v\":1,\"type\":\"unknown\"}\n" +
		"{\"v\":1,\"type\":\"state\",\"at\":1,\"playing\":true}\r\n" +
		"{\"v\":1,\"type\":\"quit\"}\n" +
		"{\"v\":1,\"type\":\"state\",\"at\":2,\"playing\":true}\n"
	var got []protocol.Message
	// A 64-byte limit makes the second line oversized while normal messages fit.
	err := readMessagesLimit(strings.NewReader(input), 64, func(m protocol.Message) bool {
		got = append(got, m)
		return m.Kind != "quit"
	})
	if err != nil {
		t.Fatalf("readMessagesLimit: %v", err)
	}
	if len(got) != 2 || got[0].Kind != "state" || got[1].Kind != "quit" {
		t.Fatalf("delivered kinds = %v, want [state quit]", kinds(got))
	}
	if got[0].State.At != 1 {
		t.Fatalf("state at = %d, want 1", got[0].State.At)
	}
}

func kinds(ms []protocol.Message) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Kind
	}
	return out
}

func TestReadMessagesEOFWithoutNewline(t *testing.T) {
	var got []protocol.Message
	err := readMessages(strings.NewReader("{\"v\":1,\"type\":\"state\",\"at\":3,\"playing\":true}"), func(m protocol.Message) bool {
		got = append(got, m)
		return true
	})
	if err != nil {
		t.Fatalf("readMessages: %v", err)
	}
	if len(got) != 1 || got[0].Kind != "state" || got[0].State.At != 3 {
		t.Fatalf("got %v", kinds(got))
	}
}
