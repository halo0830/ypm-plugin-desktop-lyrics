package protocol

import (
	"errors"
	"testing"
)

func TestConfigDefaultsAndNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   Config
		want Config
	}{
		{"missing fields", Config{}, Config{FontSize: 28, Color: "#FFFFFF", Translation: "both", Lang: "zh-CN"}},
		{"odd rounds up", Config{FontSize: 19, Color: "#ffd666", Translation: "original", Lang: "en"}, Config{FontSize: 20, Color: "#FFD666", Translation: "original", Lang: "en"}},
		{"below min", Config{FontSize: 11}, Config{FontSize: 18, Color: "#FFFFFF", Translation: "both", Lang: "zh-CN"}},
		{"above max", Config{FontSize: 99}, Config{FontSize: 36, Color: "#FFFFFF", Translation: "both", Lang: "zh-CN"}},
		{"negative", Config{FontSize: -4}, Config{FontSize: 18, Color: "#FFFFFF", Translation: "both", Lang: "zh-CN"}},
		{"bad color", Config{FontSize: 30, Color: "red"}, Config{FontSize: 30, Color: "#FFFFFF", Translation: "both", Lang: "zh-CN"}},
		{"bad color long", Config{Color: "#ffffffff"}, Config{FontSize: 28, Color: "#FFFFFF", Translation: "both", Lang: "zh-CN"}},
		{"bad translation", Config{FontSize: 36, Color: "#8fd3ff", Translation: "nope"}, Config{FontSize: 36, Color: "#8FD3FF", Translation: "both", Lang: "zh-CN"}},
		{"all steps", Config{FontSize: 18, Color: "#8FE3C0", Translation: "translation", Lang: "en"}, Config{FontSize: 18, Color: "#8FE3C0", Translation: "translation", Lang: "en"}},
	}
	for _, tc := range cases {
		want := tc.want
		if want.SpectrumColor == "" {
			want.SpectrumColor = DefaultSpectrumColor
		}
		if got := tc.in.Normalize(); got != want {
			t.Errorf("%s: got %+v want %+v", tc.name, got, want)
		}
	}
}

func TestConfigSpectrumAndWords(t *testing.T) {
	c := Config{Spectrum: true, SpectrumColor: "#ff8fab", Karaoke: true}.Normalize()
	if !c.Spectrum || !c.Karaoke || c.SpectrumColor != "#FF8FAB" {
		t.Fatalf("got %+v", c)
	}
	c = Config{SpectrumColor: "bad"}.Normalize()
	if c.SpectrumColor != DefaultSpectrumColor || c.Spectrum {
		t.Fatalf("got %+v", c)
	}
	// Spectrum width is no longer part of the protocol; the helper owns it.
	m, err := Parse([]byte(`{"v":1,"type":"config","spectrum":true,"spectrumWidth":240}`))
	if err != nil || !m.Config.Spectrum {
		t.Fatalf("spectrum width should be ignored: %+v %v", m, err)
	}
	m, err = Parse([]byte(`{"v":1,"type":"lyrics","lines":[{"start":0,"end":1000,"text":"Hello world","words":[{"start":-5,"end":4,"text":" Hello "},{"start":500,"end":100,"text":"world"},{"start":100,"end":200,"text":""}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	w := m.Lyrics.Lines[0].Words
	if len(w) != 3 || w[0].Start != 0 || w[0].Text != " Hello " || w[1].End != w[1].Start || w[2].Text != "" {
		t.Fatalf("words: %+v", w)
	}
}

func TestParseConfig(t *testing.T) {
	m, err := Parse([]byte(`{"v":1,"type":"config","locked":false,"fontSize":34,"color":"#ff8fab","translation":"translation","lang":"en"}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != "config" || m.Config.Locked || m.Config.FontSize != 34 || m.Config.Color != "#FF8FAB" || m.Config.Translation != "translation" || m.Config.Lang != "en" {
		t.Fatalf("got %+v", m)
	}
	// legacy size/width fields are ignored
	m, err = Parse([]byte(`{"v":1,"type":"config","size":"large","width":"wide"}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Config.FontSize != 28 || m.Config.Color != "#FFFFFF" {
		t.Fatalf("got %+v", m.Config)
	}
}

func TestParseConfigFade(t *testing.T) {
	m, err := Parse([]byte(`{"v":1,"type":"config","fade":true}`))
	if err != nil || !m.Config.Fade {
		t.Fatalf("fade true: %+v %v", m, err)
	}
	if !m.Config.Normalize().Fade {
		t.Fatalf("Normalize must keep fade on")
	}
	m, err = Parse([]byte(`{"v":1,"type":"config","fade":false}`))
	if err != nil || m.Config.Fade {
		t.Fatalf("fade false: %+v %v", m, err)
	}
	// Older callers omit fade: it stays off, the zero value.
	m, err = Parse([]byte(`{"v":1,"type":"config"}`))
	if err != nil || m.Config.Fade {
		t.Fatalf("fade missing: %+v %v", m, err)
	}
}

func TestFontSizes(t *testing.T) {
	for size := 18; size <= 36; size += 2 {
		c := Config{FontSize: size}.Normalize()
		if c.FontSize != size || c.MainSize() != float32(size) {
			t.Fatalf("size %d -> %+v", size, c)
		}
		wantSub := float32(size)
		if got := c.TranslationSize(); got < wantSub-0.001 || got > wantSub+0.001 {
			t.Fatalf("translation size for %d: got %v want %v", size, got, wantSub)
		}
	}
	if got := (Config{FontSize: 18}).TranslationSize(); got != 18 {
		t.Fatalf("translation size should equal main size: %v", got)
	}
}

func TestParseStateClamps(t *testing.T) {
	m, err := Parse([]byte(`{"v":1,"type":"state","at":1000,"track":{"key":"local:1","title":"  A\u0007B  ","artist":"X"},"playing":true,"position":-5,"duration":-1}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != "state" || m.State.Position != 0 || m.State.Duration != 0 {
		t.Fatalf("got %+v", m.State)
	}
	if m.State.Track == nil || m.State.Track.Title != "AB" {
		t.Fatalf("got track %+v", m.State.Track)
	}
}

func TestParseLyricsNormalizes(t *testing.T) {
	m, err := Parse([]byte(`{"v":1,"type":"lyrics","lines":[{"start":-1,"end":5,"text":" a ","translation":"b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Lyrics.Lines[0].Start != 0 || m.Lyrics.Lines[0].End != 5 || m.Lyrics.Lines[0].Text != "a" {
		t.Fatalf("got %+v", m.Lyrics)
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse([]byte(`{"v":2,"type":"quit"}`)); !errors.Is(err, ErrVersion) {
		t.Fatal(err)
	}
	if _, err := Parse([]byte(`{"v":1,"type":"weird"}`)); !errors.Is(err, ErrUnknownType) {
		t.Fatal(err)
	}
	if _, err := Parse([]byte(`not json`)); err == nil {
		t.Fatal("want error")
	}
	if m, err := Parse([]byte(`{"v":1,"type":"quit"}`)); err != nil || m.Kind != "quit" {
		t.Fatalf("%+v %v", m, err)
	}
}
