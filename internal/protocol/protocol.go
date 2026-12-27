// Package protocol is the newline-delimited JSON spoken between the plugin
// (index.js) and this helper over stdin.
package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// Version is the protocol version the helper speaks.
const Version = 1

// ErrUnknownType is returned for a well-formed message of a type this
// helper does not know; the caller ignores it.
var ErrUnknownType = errors.New("protocol: unknown message type")

// ErrVersion is returned for a message of another protocol version.
var ErrVersion = errors.New("protocol: unsupported version")

// Track is what the overlay knows of the song playing.
type Track struct {
	Key    string `json:"key,omitempty"`
	Title  string `json:"title,omitempty"`
	Artist string `json:"artist,omitempty"`
}

// State is what plays and where it is, at the Unix time At (milliseconds).
type State struct {
	At       int64  `json:"at"`
	Track    *Track `json:"track"`
	Playing  bool   `json:"playing"`
	Position int64  `json:"position"`
	Duration int64  `json:"duration,omitempty"`
}

// Line is one lyric line; End is zero when unknown. All times are
// milliseconds. A line without Text is a pause and is ignored.
type Line struct {
	Start       int64  `json:"start"`
	End         int64  `json:"end,omitempty"`
	Text        string `json:"text"`
	Translation string `json:"translation,omitempty"`
	Words       []Word `json:"words,omitempty"`
}

// Word is one timed word (or character) inside a lyric line. Text keeps its
// spaces, which are part of how words join back into the line.
type Word struct {
	Start int64  `json:"start"`
	End   int64  `json:"end,omitempty"`
	Text  string `json:"text"`
}

// Lyrics are the lyrics of the current track, either timed lines or the raw
// LRC to parse. Untimed says the source gave text without times.
type Lyrics struct {
	Lines       []Line `json:"lines,omitempty"`
	LRC         string `json:"lrc,omitempty"`
	Translation string `json:"translation,omitempty"`
	Untimed     bool   `json:"untimed,omitempty"`
	Loading     bool   `json:"loading,omitempty"`
}

// Config is the look the user chose in the plugin's settings.
type Config struct {
	// Locked means the window ignores the mouse (click-through).
	Locked bool `json:"locked"`
	// FontSize is the main lyric line's size in DIP, 18 to 36 in steps of 2.
	// Zero (absent) means the default, 28.
	FontSize int `json:"fontSize,omitempty"`
	// Color is the text color as #RRGGBB. Anything else means white.
	Color string `json:"color,omitempty"`
	// Karaoke enables per-word highlighting of the main lyric line.
	Karaoke bool `json:"karaoke,omitempty"`
	// Fade enables fade-in/out for windows and lyric line changes.
	Fade bool `json:"fade,omitempty"`
	// Spectrum shows the separate audio spectrum window.
	Spectrum bool `json:"spectrum,omitempty"`
	// SpectrumColor is the spectrum bars' own color, #RRGGBB.
	SpectrumColor string `json:"spectrumColor,omitempty"`
	// Translation is both (default), original or translation.
	Translation string `json:"translation,omitempty"`
	// Lang is the interface language for placeholders, e.g. zh-CN or en.
	Lang string `json:"lang,omitempty"`
}

// Message is one message of the protocol. Kind is which of its fields is
// set: config, state, lyrics or quit.
type Message struct {
	Kind   string
	Config Config
	State  State
	Lyrics Lyrics
}

// Parse reads one line of JSON.
func Parse(data []byte) (Message, error) {
	var head struct {
		V    int    `json:"v"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return Message{}, err
	}
	if head.V != Version {
		return Message{}, ErrVersion
	}
	switch head.Type {
	case "config":
		var c Config
		if err := json.Unmarshal(data, &c); err != nil {
			return Message{}, err
		}
		return Message{Kind: "config", Config: c.Normalize()}, nil
	case "state":
		var s State
		if err := json.Unmarshal(data, &s); err != nil {
			return Message{}, err
		}
		s.Position = max(s.Position, 0)
		if s.Duration < 0 {
			s.Duration = 0
		}
		if s.Track != nil {
			s.Track.Title = clean(s.Track.Title, 300)
			s.Track.Artist = clean(s.Track.Artist, 300)
			s.Track.Key = clean(s.Track.Key, 200)
		}
		return Message{Kind: "state", State: s}, nil
	case "lyrics":
		var l Lyrics
		if err := json.Unmarshal(data, &l); err != nil {
			return Message{}, err
		}
		return Message{Kind: "lyrics", Lyrics: l.Normalize()}, nil
	case "quit":
		return Message{Kind: "quit"}, nil
	default:
		return Message{}, ErrUnknownType
	}
}

// Font size limits in DIP. The step is 2, anchored at MinFontSize.
const (
	MinFontSize          = 18
	MaxFontSize          = 36
	DefaultFontSize      = 28
	DefaultColor         = "#FFFFFF"
	DefaultSpectrumColor = "#8FD3FF"
	MaxWordsPerLine      = 1024
)

// Normalize clamps the font size to 18..36 on the even step grid, replaces an
// invalid color with white, and defaults the translation mode and language.
func (c Config) Normalize() Config {
	if c.FontSize == 0 {
		c.FontSize = DefaultFontSize
	} else {
		v := c.FontSize
		if v < MinFontSize {
			v = MinFontSize
		}
		if v > MaxFontSize {
			v = MaxFontSize
		}
		// Nearest even step, ties up.
		v = ((v-MinFontSize+1)/2)*2 + MinFontSize
		if v > MaxFontSize {
			v = MaxFontSize
		}
		c.FontSize = v
	}
	c.Color = NormalizeColor(c.Color)
	c.SpectrumColor = normalizeHex(c.SpectrumColor, DefaultSpectrumColor)
	switch c.Translation {
	case "original", "translation", "both", "":
	default:
		c.Translation = "both"
	}
	if c.Translation == "" {
		c.Translation = "both"
	}
	if strings.TrimSpace(c.Lang) == "" {
		c.Lang = "zh-CN"
	}
	return c
}

// NormalizeColor returns s in upper-case #RRGGBB form, or white when s is not
// a valid six-digit hex color.
func NormalizeColor(s string) string {
	return normalizeHex(s, DefaultColor)
}

func normalizeHex(s, fallback string) string {
	s = strings.TrimSpace(s)
	if len(s) != 7 || s[0] != '#' {
		return fallback
	}
	for i := 1; i < len(s); i++ {
		ch := s[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') && (ch < 'A' || ch > 'F') {
			return fallback
		}
	}
	return strings.ToUpper(s)
}

// MainSize is the main lyric line's font size in DIP.
func (c Config) MainSize() float32 { return float32(c.FontSize) }

// TranslationSize is the translation line's font size in DIP. The original
// and the translation are shown at the same size.
func (c Config) TranslationSize() float32 { return c.MainSize() }

// Normalize trims and bounds the fields of lyrics a message may carry.
func (l Lyrics) Normalize() Lyrics {
	if len(l.Lines) > 2000 {
		l.Lines = l.Lines[:2000]
	}
	for i, line := range l.Lines {
		line.Text = clean(line.Text, 500)
		line.Translation = clean(line.Translation, 500)
		if len(line.Words) > MaxWordsPerLine {
			line.Words = line.Words[:MaxWordsPerLine]
		}
		for wi, w := range line.Words {
			w.Text = cleanWord(w.Text, 200)
			if w.Start < 0 {
				w.Start = 0
			}
			if w.End < w.Start {
				w.End = w.Start
			}
			line.Words[wi] = w
		}
		if line.Start < 0 {
			line.Start = 0
		}
		if line.End < line.Start {
			line.End = 0
		}
		l.Lines[i] = line
	}
	l.LRC = truncateUTF8Bytes(l.LRC, 512*1024)
	l.Translation = truncateUTF8Bytes(l.Translation, 512*1024)
	return l
}

// truncateUTF8Bytes bounds s to max bytes without cutting a UTF-8 sequence in
// the middle (which would otherwise turn the last character into U+FFFD).
func truncateUTF8Bytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// cleanWord removes control characters and bounds the length in runes, but
// keeps spaces: word texts must still join back into the lyric line.
func cleanWord(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	r := []rune(s)
	if len(r) > limit {
		r = r[:limit]
	}
	return string(r)
}

// clean takes control characters out and bounds the length in runes.
func clean(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	for len([]rune(s)) > limit {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:limit]))
	}
	return s
}
