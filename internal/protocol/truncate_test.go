package protocol

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLyricsTruncatesLRCAndTranslationOnRuneBoundary(t *testing.T) {
	// 512 KiB minus one byte of ASCII, then a three-byte Chinese character:
	// a byte slice would leave one or two invalid continuation bytes behind.
	lrc := strings.Repeat("a", 512*1024-1) + "中" + "tail"
	translation := strings.Repeat("b", 512*1024-1) + "文" + "tail"
	l := Lyrics{LRC: lrc, Translation: translation}.Normalize()
	for name, s := range map[string]string{"lrc": l.LRC, "translation": l.Translation} {
		if len(s) > 512*1024 {
			t.Fatalf("%s length = %d, over limit", name, len(s))
		}
		if !utf8.ValidString(s) {
			t.Fatalf("%s is not valid UTF-8 after truncation", name)
		}
		if strings.ContainsRune(s, utf8.RuneError) {
			t.Fatalf("%s contains U+FFFD after truncation", name)
		}
	}
	if l.LRC != strings.Repeat("a", 512*1024-1) {
		t.Fatalf("LRC was not cut just before the multi-byte rune")
	}
	if l.Translation != strings.Repeat("b", 512*1024-1) {
		t.Fatalf("translation was not cut just before the multi-byte rune")
	}
}

func TestTruncateUTF8BytesKeepsShortStrings(t *testing.T) {
	if got := truncateUTF8Bytes("你好", 6); got != "你好" {
		t.Fatalf("short string changed: %q", got)
	}
	if got := truncateUTF8Bytes("你好", 4); got != "你" || !utf8.ValidString(got) {
		t.Fatalf("cut string = %q (valid=%v)", got, utf8.ValidString(got))
	}
}
