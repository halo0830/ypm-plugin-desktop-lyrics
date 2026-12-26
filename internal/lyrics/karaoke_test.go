package lyrics

import (
	"reflect"
	"testing"

	"ypm-plugin-desktop-lyrics/internal/protocol"
)

func TestLineAtAndWords(t *testing.T) {
	v := FromProtocol(protocol.Lyrics{Lines: []protocol.Line{
		{Start: 1000, End: 2000, Text: " A ", Words: []protocol.Word{{Start: 1000, End: 1500, Text: " A "}}},
		{Start: 2000, Text: "B"},
	}})
	l, ok := v.LineAt(1200)
	if !ok || l.Text != "A" || l.End != 2000 || len(l.Words) != 1 || l.Words[0].Text != " A " {
		t.Fatalf("got %+v %v", l, ok)
	}
	if _, ok := v.LineAt(0); !ok {
		t.Fatal("before first line should preview the first")
	}
	if _, ok := (View{}).LineAt(0); ok {
		t.Fatal("empty view has no line")
	}
}

func TestKaraokeTimingsWords(t *testing.T) {
	// Two Chinese words, second word divided over two runes.
	words := []protocol.Word{{Start: 1000, End: 1400, Text: "故事"}, {Start: 1400, End: 1800, Text: "小黄"}}
	got := KaraokeTimings("故事小黄", words, 1000, 2000)
	want := []RuneTiming{{1000, 1200}, {1200, 1400}, {1400, 1600}, {1600, 1800}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	// Outer whitespace differences and spaces inside words still align.
	words = []protocol.Word{{Start: 0, End: 100, Text: " Hello "}, {Start: 100, End: 200, Text: "world"}}
	got = KaraokeTimings("  Hello world ", words, 0, 500)
	if len(got) != len([]rune("  Hello world ")) {
		t.Fatalf("len %d", len(got))
	}
	// H is at index 2..; its word spans 0..1000 over 7 runes.
	if got[2].Start != 0 || got[2].End != 100*1/7 {
		t.Fatalf("Hello rune timing %+v", got[2])
	}
	if got[8].Start != 100 || got[8].End != 120 {
		t.Fatalf("world rune timing %+v", got[8])
	}
}

func TestKaraokeTimingsFallbacks(t *testing.T) {
	// No words: even split across the line interval.
	got := KaraokeTimings("abcd", nil, 100, 500)
	want := []RuneTiming{{100, 200}, {200, 300}, {300, 400}, {400, 500}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	// Mismatched words fall back to the even split.
	words := []protocol.Word{{Start: 0, End: 100, Text: "xx"}}
	got = KaraokeTimings("abcd", words, 0, 400)
	if !reflect.DeepEqual(got, []RuneTiming{{0, 100}, {100, 200}, {200, 300}, {300, 400}}) {
		t.Fatalf("fallback %+v", got)
	}
	// No interval and no matching words: nil.
	if got := KaraokeTimings("abcd", nil, 10, 10); got != nil {
		t.Fatalf("got %+v want nil", got)
	}
	if got := KaraokeTimings("", nil, 0, 100); got != nil {
		t.Fatalf("empty text %+v", got)
	}
	// Single-word timing with equal start/end gives zero-length intervals.
	got = KaraokeTimings("ab", []protocol.Word{{Start: 50, End: 50, Text: "ab"}}, 0, 100)
	if !reflect.DeepEqual(got, []RuneTiming{{50, 50}, {50, 50}}) {
		t.Fatalf("zero span %+v", got)
	}
}
