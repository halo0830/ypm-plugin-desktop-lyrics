package main

import (
	"strings"
	"testing"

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

func TestTickIntervalSelection(t *testing.T) {
	a := &app{
		cfg:    protocol.Config{Karaoke: true, Spectrum: true}.Normalize(),
		anchor: timeline.Anchor{Playing: true},
		lyr:    &overlayWindow{visible: true},
		spec:   &overlayWindow{visible: true},
	}
	if got := a.tickInterval(); got != fastTick {
		t.Fatalf("karaoke playing interval = %v, want %v", got, fastTick)
	}
	a.anchor.Playing = false
	if got := a.tickInterval(); got != slowTick {
		t.Fatalf("paused interval = %v, want %v", got, slowTick)
	}
	a.anchor.Playing = true
	a.cfg.Karaoke = false
	if got := a.tickInterval(); got != slowTick {
		t.Fatalf("karaoke off without capture = %v, want %v", got, slowTick)
	}
	a.capture = &wasapi.Capture{}
	if got := a.tickInterval(); got != fastTick {
		t.Fatalf("live spectrum interval = %v, want %v", got, fastTick)
	}
	a.spec.visible = false
	if got := a.tickInterval(); got != slowTick {
		t.Fatalf("hidden spectrum interval = %v, want %v", got, slowTick)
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
