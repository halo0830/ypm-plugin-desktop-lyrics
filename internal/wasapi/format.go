// Package wasapi captures the default Windows playback device with WASAPI
// loopback and turns it into mono float samples for the spectrum analyzer.
// It uses no cgo. On other systems it reports ErrUnsupported.
package wasapi

import (
	"encoding/binary"
	"errors"
	"math"
)

// ErrUnsupported is returned on systems without WASAPI.
var ErrUnsupported = errors.New("wasapi: unsupported platform")

const (
	waveFormatPCM        = 1
	waveFormatIEEEFloat  = 3
	waveFormatExtensible = 0xFFFE
	audioClientLoopback  = 0x00020000
	bufferSilent         = 0x2
)

// Format is the subset of WAVEFORMATEX the decoder needs.
type Format struct {
	SampleRate int
	Channels   int
	Bits       int
	BlockAlign int
	Float      bool
}

func readGUIDFormat(b []byte) uint32 {
	if len(b) < 16 {
		return 0
	}
	// KSDATAFORMAT_SUBTYPE_PCM / IEEE_FLOAT: Data1 is 1 / 3, the rest is fixed.
	if binary.LittleEndian.Uint32(b[0:4]) == 0 {
		return 0
	}
	return binary.LittleEndian.Uint32(b[0:4])
}

// ParseFormat parses a WAVEFORMATEX / WAVEFORMATEXTENSIBLE pointer's bytes.
func ParseFormat(raw []byte) (Format, error) {
	if len(raw) < 18 {
		return Format{}, errors.New("wasapi: format too short")
	}
	tag := binary.LittleEndian.Uint16(raw[0:2])
	ch := int(binary.LittleEndian.Uint16(raw[2:4]))
	sr := int(binary.LittleEndian.Uint32(raw[4:8]))
	block := int(binary.LittleEndian.Uint16(raw[12:14]))
	bits := int(binary.LittleEndian.Uint16(raw[14:16]))
	cb := int(binary.LittleEndian.Uint16(raw[16:18]))
	if ch <= 0 || ch > 8 || sr < 8000 || sr > 384000 || bits <= 0 || bits > 32 || block <= 0 || block%ch != 0 {
		return Format{}, errors.New("wasapi: invalid mix format")
	}
	if tag == waveFormatExtensible {
		if cb < 22 || len(raw) < 18+cb {
			return Format{}, errors.New("wasapi: bad extensible format")
		}
		sub := readGUIDFormat(raw[24:40])
		switch sub {
		case waveFormatPCM:
			tag = waveFormatPCM
		case waveFormatIEEEFloat:
			tag = waveFormatIEEEFloat
		default:
			return Format{}, errors.New("wasapi: unsupported extensible subformat")
		}
	}
	f := Format{SampleRate: sr, Channels: ch, Bits: bits, BlockAlign: block}
	switch tag {
	case waveFormatIEEEFloat:
		if bits != 32 {
			return Format{}, errors.New("wasapi: only 32-bit float is supported")
		}
		f.Float = true
	case waveFormatPCM:
		if bits != 16 && bits != 24 && bits != 32 {
			return Format{}, errors.New("wasapi: unsupported PCM width")
		}
	default:
		return Format{}, errors.New("wasapi: unsupported format tag")
	}
	if bits/8 > block/ch {
		return Format{}, errors.New("wasapi: invalid block alignment")
	}
	return f, nil
}

// DecodeToMono converts interleaved frames in the mix format to mono float32
// in [-1, 1] by averaging the channels.
func DecodeToMono(data []byte, f Format) []float32 {
	return DecodeToMonoInto(nil, data, f)
}

// DecodeToMonoInto is DecodeToMono into a caller-owned buffer. Passing
// scratch[:0] lets the capture loop reuse one allocation for every packet.
func DecodeToMonoInto(dst []float32, data []byte, f Format) []float32 {
	if f.Channels <= 0 || f.BlockAlign <= 0 {
		return nil
	}
	frames := len(data) / f.BlockAlign
	if cap(dst) < frames {
		dst = make([]float32, frames)
	} else {
		dst = dst[:frames]
	}
	step := f.BlockAlign / f.Channels
	for i := 0; i < frames; i++ {
		base := i * f.BlockAlign
		sum := 0.0
		for c := 0; c < f.Channels; c++ {
			p := base + c*step
			if p+step > len(data) {
				break
			}
			var v float64
			switch {
			case f.Float:
				v = float64(math.Float32frombits(binary.LittleEndian.Uint32(data[p : p+4])))
			case f.Bits == 16:
				v = float64(int16(binary.LittleEndian.Uint16(data[p:p+2]))) / 32768
			case f.Bits == 24:
				x := int32(data[p]) | int32(data[p+1])<<8 | int32(data[p+2])<<16
				if x&0x800000 != 0 {
					x |= ^0xFFFFFF
				}
				v = float64(x) / 8388608
			case f.Bits == 32:
				v = float64(int32(binary.LittleEndian.Uint32(data[p:p+4]))) / 2147483648
			}
			sum += v
		}
		dst[i] = float32(sum / float64(f.Channels))
	}
	return dst
}
