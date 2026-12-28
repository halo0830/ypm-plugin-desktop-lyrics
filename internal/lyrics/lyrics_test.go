package lyrics

import (
	"testing"

	"ypm-plugin-desktop-lyrics/internal/protocol"
)

func TestParseLRCMultiTagsAndTranslation(t *testing.T) {
	lrc := "\uFEFF[ar:Someone]\n[00:01.00][00:03.50]Hello\n[00:02.25]World\n[00:04.000]\n[00:05.5]Again\n"
	tr := "[00:01.00]你好\n[00:03.50]哈喽\n[00:02.25]世界\n[00:05.500]再见"
	lines := ParseLRC(lrc, tr)
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %+v", lines)
	}
	wantStart := []int64{1000, 2250, 3500, 5500}
	for i, w := range wantStart {
		if lines[i].Start != w {
			t.Fatalf("line %d start %d want %d", i, lines[i].Start, w)
		}
	}
	if lines[0].Text != "Hello" || lines[0].Translation != "你好" {
		t.Fatalf("line0 %+v", lines[0])
	}
	if lines[1].Text != "World" || lines[1].Translation != "世界" {
		t.Fatalf("line1 %+v", lines[1])
	}
	if lines[2].Text != "Hello" || lines[2].Translation != "哈喽" {
		t.Fatalf("line2 %+v", lines[2])
	}
	// The empty line at 4000 ends the line before it; the last line has no next.
	if lines[1].End != 3500 {
		t.Fatalf("line1 end %d", lines[1].End)
	} // next sung line
	if lines[3].End != 0 {
		t.Fatalf("last end %d", lines[3].End)
	}
	if lines[3].Text != "Again" || lines[3].Translation != "再见" {
		t.Fatalf("line3 %+v", lines[3])
	}
}

func TestUntimedAndEmpty(t *testing.T) {
	if v := FromProtocol(protocol.Lyrics{LRC: "just some words\nno timestamps"}); len(v.Lines) != 0 || v.Untimed {
		t.Fatalf("untimed text without a flag: %+v", v)
	}
	if v := FromProtocol(protocol.Lyrics{Untimed: true, Lines: []protocol.Line{{Text: "a"}}}); !v.Untimed {
		t.Fatal("flag not kept")
	}
	if _, _, ok := (View{}).Display(0, "both"); ok {
		t.Fatal("empty view should not display")
	}
}

func TestDisplayModes(t *testing.T) {
	v := View{Lines: []Line{{Start: 1000, Text: "a", Translation: "甲"}, {Start: 2000, Text: "b"}, {Start: 3000, Text: "c", Translation: "丙"}}}
	main, sub, ok := v.Display(500, "both")
	if !ok || main != "a" || sub != "甲" {
		t.Fatalf("before first: %q %q %v", main, sub, ok)
	}
	main, sub, ok = v.Display(2500, "both")
	if !ok || main != "b" || sub != "" {
		t.Fatalf("during gap: %q %q %v", main, sub, ok)
	}
	main, sub, _ = v.Display(2500, "original")
	if main != "b" || sub != "" {
		t.Fatalf("original: %q %q", main, sub)
	}
	main, sub, _ = v.Display(2500, "translation")
	if main != "b" || sub != "" {
		t.Fatalf("fallback: %q %q", main, sub)
	}
	main, sub, _ = v.Display(3200, "translation")
	if main != "丙" || sub != "" {
		t.Fatalf("translation: %q %q", main, sub)
	}
	if v.Index(100000) != 2 {
		t.Fatalf("past last: %d", v.Index(100000))
	}
}

func TestProtocolLinesWinOverLRC(t *testing.T) {
	v := FromProtocol(protocol.Lyrics{LRC: "[00:09.00]ignored", Lines: []protocol.Line{{Start: 1000, Text: "kept"}}})
	if len(v.Lines) != 1 || v.Lines[0].Text != "kept" {
		t.Fatalf("got %+v", v)
	}
}

func TestPlainSweepEnd(t *testing.T) {
	for _, tc := range []struct {
		name       string
		text       string
		start, end int64
		want       int64
	}{
		{"five runes capped", "第一行歌词", 0, 20000, 1500},
		{"start offset", "第一行歌词", 1000, 20000, 2500},
		{"one rune minimum", "哦", 0, 20000, 1000},
		{"long line maximum", "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十", 0, 30000, 6000},
		{"short span unchanged", "第一行歌词", 1000, 1800, 1800},
		{"exact cap unchanged", "第一行歌词", 1000, 2500, 2500},
		{"no interval", "第一行歌词", 5000, 5000, 5000},
		{"reversed interval", "第一行歌词", 5000, 4000, 4000},
		{"empty text", "", 0, 20000, 20000},
	} {
		if got := PlainSweepEnd(tc.text, tc.start, tc.end); got != tc.want {
			t.Fatalf("%s: PlainSweepEnd(%q, %d, %d) = %d, want %d", tc.name, tc.text, tc.start, tc.end, got, tc.want)
		}
	}
	// The capped end feeds the existing uniform timing generator unchanged.
	timings := KaraokeTimings("第一行歌词", nil, 0, PlainSweepEnd("第一行歌词", 0, 20000))
	if len(timings) != 5 || timings[0].Start != 0 || timings[len(timings)-1].End != 1500 {
		t.Fatalf("capped timings = %+v", timings)
	}
}
