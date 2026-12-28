// Package lyrics selects the line to show for a position, from the lines a
// music source gave or from raw LRC text.
package lyrics

import (
	"sort"
	"strconv"
	"strings"
	"unicode"

	"ypm-plugin-desktop-lyrics/internal/protocol"
)

// Line is one sung line. Times are milliseconds; End zero means unknown.
type Line struct {
	Start, End  int64
	Text        string
	Translation string
	Words       []protocol.Word
}

// View is what can be shown of a song's lyrics.
type View struct {
	Untimed bool
	Lines   []Line
}

// FromProtocol builds a view from the lyrics message. Timed lines win; raw
// LRC is parsed only when there are none.
func FromProtocol(l protocol.Lyrics) View {
	var lines []Line
	if len(l.Lines) > 0 {
		raw := make([]Line, 0, len(l.Lines))
		for _, p := range l.Lines {
			words := append([]protocol.Word(nil), p.Words...)
			raw = append(raw, Line{Start: p.Start, End: p.End, Text: strings.TrimSpace(p.Text), Translation: strings.TrimSpace(p.Translation), Words: words})
		}
		lines = compact(raw)
	} else if strings.TrimSpace(l.LRC) != "" {
		lines = ParseLRC(l.LRC, l.Translation)
	}
	if len(lines) == 0 {
		if l.Untimed {
			return View{Untimed: true}
		}
		return View{}
	}
	// Lines that all start at zero without end are what a source gives for
	// unsynchronised lyrics; the flag, when present, says so explicitly.
	if l.Untimed {
		return View{Untimed: true}
	}
	return View{Lines: lines}
}

// LineAt returns the lyric line shown at pos and whether there is one.
func (v View) LineAt(pos int64) (Line, bool) {
	i := v.Index(pos)
	if i < 0 {
		return Line{}, false
	}
	return v.Lines[i], true
}

// RuneTiming is the interval of one rune of a lyric line. A zero interval
// means the rune has no timing and is drawn as already sung.
type RuneTiming struct {
	Start, End int64
}

// KaraokeTimings maps every rune of text to when it is sung. When words join
// back into text exactly (ignoring outer whitespace), each word's start/end is
// divided evenly over its runes. Otherwise, if start < end, the whole line is
// divided evenly (an estimate for plain LRC). It returns nil when the line has
// no usable interval at all.
func KaraokeTimings(text string, words []protocol.Word, start, end int64) []RuneTiming {
	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return nil
	}
	if len(words) > 0 {
		// Build the rune -> word index map beside the joined word text.
		var joined []rune
		wordAt := make([]int, 0, n)
		for wi, w := range words {
			for _, r := range []rune(w.Text) {
				joined = append(joined, r)
				wordAt = append(wordAt, wi)
			}
		}
		trimStart, trimEnd := trimRuneRange(runes)
		jStart, jEnd := trimRuneRange(joined)
		if trimEnd-trimStart > 0 && string(runes[trimStart:trimEnd]) == string(joined[jStart:jEnd]) {
			// Rune counts within each word, for interpolation.
			counts := make([]int, len(words))
			for wi, w := range words {
				counts[wi] = len([]rune(w.Text))
			}
			seen := make([]int, len(words))
			out := make([]RuneTiming, n)
			for i := trimStart; i < trimEnd; i++ {
				wi := wordAt[jStart+(i-trimStart)]
				k := seen[wi]
				seen[wi]++
				w := words[wi]
				ws, we := w.Start, w.End
				if we < ws {
					we = ws
				}
				cnt := counts[wi]
				if cnt > 0 {
					out[i] = RuneTiming{
						Start: ws + (we-ws)*int64(k)/int64(cnt),
						End:   ws + (we-ws)*int64(k+1)/int64(cnt),
					}
				}
			}
			return out
		}
	}
	if end > start {
		out := make([]RuneTiming, n)
		span := end - start
		for i := 0; i < n; i++ {
			out[i] = RuneTiming{Start: start + span*int64(i)/int64(n), End: start + span*int64(i+1)/int64(n)}
		}
		return out
	}
	return nil
}

const (
	plainSweepPerRuneMS int64 = 300
	plainSweepMinMS     int64 = 1000
	plainSweepMaxMS     int64 = 6000
)

// PlainSweepEnd bounds the uniform sweep of a line that has no usable word
// timings. Long instrumental gaps after a plain LRC line would otherwise keep
// the line sweeping (and the UI animating) for the whole gap. The estimate is
// 300 ms per rune, clamped to 1–6 seconds; shorts spans are never lengthened.
func PlainSweepEnd(text string, start, end int64) int64 {
	if end <= start || text == "" {
		return end
	}
	estimated := int64(len([]rune(text))) * plainSweepPerRuneMS
	if estimated < plainSweepMinMS {
		estimated = plainSweepMinMS
	}
	if estimated > plainSweepMaxMS {
		estimated = plainSweepMaxMS
	}
	if end-start > estimated {
		return start + estimated
	}
	return end
}

func trimRuneRange(r []rune) (int, int) {
	a, b := 0, len(r)
	for a < b && unicode.IsSpace(r[a]) {
		a++
	}
	for b > a && unicode.IsSpace(r[b-1]) {
		b--
	}
	return a, b
}

// compact drops empty lines and lines without text, sorts by start and fills
// an unknown End from the next line's start (or a pause between them).
func compact(raw []Line) []Line {
	if len(raw) == 0 {
		return nil
	}
	sort.SliceStable(raw, func(i, j int) bool { return raw[i].Start < raw[j].Start })
	// Pauses are lines without text: their start ends the line before.
	out := make([]Line, 0, len(raw))
	for i, l := range raw {
		if l.Text == "" {
			if len(out) > 0 && out[len(out)-1].End == 0 {
				out[len(out)-1].End = l.Start
			}
			continue
		}
		if l.End == 0 && i+1 < len(raw) {
			l.End = raw[i+1].Start
			if l.End <= l.Start {
				l.End = 0
			}
		}
		out = append(out, l)
	}
	return out
}

// Index is the line to show at pos: the last line reached. During an
// instrumental break it stays on the line just sung instead of flashing
// empty, and before the first line it previews the first. -1 means there is
// no timed line to show.
func (v View) Index(pos int64) int {
	if v.Untimed || len(v.Lines) == 0 {
		return -1
	}
	// The first line whose start is after pos, minus one.
	i := sort.Search(len(v.Lines), func(i int) bool { return v.Lines[i].Start > pos }) - 1
	if i < 0 {
		return 0
	}
	return i
}

// Display is the main and secondary text at pos. Mode is the plugin's
// translation choice: both, original or translation. A line without a
// translation keeps its original in translation-only mode. ok is false when
// there is no timed line.
func (v View) Display(pos int64, mode string) (main, sub string, ok bool) {
	i := v.Index(pos)
	if i < 0 {
		return "", "", false
	}
	l := v.Lines[i]
	switch mode {
	case "original":
		return l.Text, "", true
	case "translation":
		if l.Translation != "" {
			return l.Translation, "", true
		}
		return l.Text, "", true
	default:
		return l.Text, l.Translation, true
	}
}

// ParseLRC reads timed LRC text and, when given, the translation LRC whose
// lines have the same timestamps. Empty lines are pauses. A file without any
// timestamp returns no lines.
func ParseLRC(text, translation string) []Line {
	orig, offset := parseLRC(text)
	if len(orig) == 0 {
		return nil
	}
	tr, _ := parseLRC(translation)
	byStart := map[int64]string{}
	for _, t := range tr {
		if t.Text != "" {
			if _, seen := byStart[t.Start]; !seen {
				byStart[t.Start] = t.Text
			}
		}
	}
	raw := make([]Line, 0, len(orig))
	for _, l := range orig {
		raw = append(raw, Line{Start: l.Start + offset, Text: l.Text, Translation: byStart[l.Start]})
	}
	return compact(raw)
}

type entry struct {
	Start int64
	Text  string
}

// parseLRC returns every timed entry in file order (sorted by start by the
// caller) and the file's [offset:] value.
func parseLRC(text string) ([]entry, int64) {
	var out []entry
	var offset int64
	// Strip a UTF-8 BOM and normalise line endings.
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var starts []int64
		rest := line
		for {
			rest = strings.TrimLeft(rest, " \t")
			if !strings.HasPrefix(rest, "[") {
				break
			}
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				break
			}
			inside := rest[1:end]
			if ms, ok := parseTag(inside); ok {
				starts = append(starts, ms)
				rest = rest[end+1:]
				continue
			}
			// Metadata tag; stop reading tags on this line.
			if strings.HasPrefix(strings.ToLower(inside), "offset:") {
				if v, err := strconv.ParseInt(strings.TrimSpace(inside[7:]), 10, 64); err == nil {
					offset = v
				}
			}
			rest = rest[end+1:]
		}
		if len(starts) == 0 {
			continue
		}
		body := strings.TrimSpace(rest)
		for _, s := range starts {
			out = append(out, entry{Start: s, Text: body})
		}
	}
	return out, offset
}

// parseTag reads mm:ss, mm:ss.x, mm:ss.xx, mm:ss.xxx (and mm:ss:xx) into
// milliseconds.
func parseTag(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	colon := strings.IndexByte(s, ':')
	if colon <= 0 {
		return 0, false
	}
	min, err := strconv.Atoi(s[:colon])
	if err != nil || min < 0 {
		return 0, false
	}
	r := s[colon+1:]
	// Seconds may use '.' or ':' before the fraction; both appear in the wild.
	sep := strings.IndexAny(r, ".:")
	secPart, fracPart := r, ""
	if sep >= 0 {
		secPart, fracPart = r[:sep], r[sep+1:]
	}
	sec, err := strconv.Atoi(secPart)
	if err != nil || sec < 0 || sec >= 100 {
		return 0, false
	}
	if strings.ContainsAny(fracPart, ".:+- ") {
		return 0, false
	}
	var ms int64
	switch len(fracPart) {
	case 0:
	case 1:
		v, err := strconv.Atoi(fracPart)
		if err != nil {
			return 0, false
		}
		ms = int64(v) * 100
	case 2:
		v, err := strconv.Atoi(fracPart)
		if err != nil {
			return 0, false
		}
		ms = int64(v) * 10
	case 3:
		v, err := strconv.Atoi(fracPart)
		if err != nil {
			return 0, false
		}
		ms = int64(v)
	default:
		return 0, false
	}
	return int64(min)*60000 + int64(sec)*1000 + ms, true
}
