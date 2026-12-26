package wasapi

import (
	"encoding/binary"
	"math"
	"testing"
)

func baseFmt(tag uint16, ch int, sr, avg, block, bits int, cb uint16) []byte {
	b := make([]byte, 18+int(cb))
	binary.LittleEndian.PutUint16(b[0:2], tag)
	binary.LittleEndian.PutUint16(b[2:4], uint16(ch))
	binary.LittleEndian.PutUint32(b[4:8], uint32(sr))
	binary.LittleEndian.PutUint32(b[8:12], uint32(avg))
	binary.LittleEndian.PutUint16(b[12:14], uint16(block))
	binary.LittleEndian.PutUint16(b[14:16], uint16(bits))
	binary.LittleEndian.PutUint16(b[16:18], cb)
	return b
}

func TestParseFormat(t *testing.T) {
	f, err := ParseFormat(baseFmt(3, 2, 48000, 384000, 8, 32, 0))
	if err != nil || !f.Float || f.Channels != 2 || f.Bits != 32 || f.BlockAlign != 8 {
		t.Fatalf("%+v %v", f, err)
	}
	// Extensible PCM 24-bit.
	b := baseFmt(0xFFFE, 2, 44100, 264600, 6, 24, 22)
	binary.LittleEndian.PutUint32(b[24:28], 1)
	f, err = ParseFormat(b)
	if err != nil || f.Float || f.Bits != 24 || f.SampleRate != 44100 {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := ParseFormat(baseFmt(2, 2, 48000, 0, 4, 16, 0)); err == nil {
		t.Fatal("unsupported tag should fail")
	}
	if _, err := ParseFormat([]byte{1, 2, 3}); err == nil {
		t.Fatal("short format should fail")
	}
}

func TestDecodeToMono(t *testing.T) {
	// Float stereo: L=1, R=0.5 -> 0.75; L=-1, R=-0.5 -> -0.75.
	b := make([]byte, 2*8)
	binary.LittleEndian.PutUint32(b[0:4], math.Float32bits(1))
	binary.LittleEndian.PutUint32(b[4:8], math.Float32bits(0.5))
	binary.LittleEndian.PutUint32(b[8:12], math.Float32bits(-1))
	binary.LittleEndian.PutUint32(b[12:16], math.Float32bits(-0.5))
	got := DecodeToMono(b, Format{SampleRate: 48000, Channels: 2, Bits: 32, BlockAlign: 8, Float: true})
	if len(got) != 2 || math.Abs(float64(got[0])-0.75) > 1e-6 || math.Abs(float64(got[1])+0.75) > 1e-6 {
		t.Fatalf("float %v", got)
	}
	// 16-bit mono: 0x4000 = 0.5; 0xC000 = -0.5.
	b = make([]byte, 4)
	binary.LittleEndian.PutUint16(b[0:2], 0x4000)
	binary.LittleEndian.PutUint16(b[2:4], 0xC000)
	got = DecodeToMono(b, Format{Channels: 1, Bits: 16, BlockAlign: 2})
	if len(got) != 2 || math.Abs(float64(got[0])-0.5) > 1e-6 || math.Abs(float64(got[1])+0.5) > 1e-6 {
		t.Fatalf("pcm16 %v", got)
	}
	// 24-bit mono: 0x400000 = 0.5; 0xC00000 = -0.5.
	b = []byte{0x00, 0x00, 0x40, 0x00, 0x00, 0xC0}
	got = DecodeToMono(b, Format{Channels: 1, Bits: 24, BlockAlign: 3})
	if len(got) != 2 || math.Abs(float64(got[0])-0.5) > 1e-6 || math.Abs(float64(got[1])+0.5) > 1e-6 {
		t.Fatalf("pcm24 %v", got)
	}
	if got := DecodeToMono(b[:1], Format{Channels: 1, Bits: 16, BlockAlign: 2}); len(got) != 0 {
		t.Fatal("partial frame should be ignored")
	}
}
