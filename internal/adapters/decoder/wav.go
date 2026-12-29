package decoder

import (
	"context"
	"encoding/binary"
	"math"
	"os"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

var le = binary.LittleEndian

type wave struct {
	tag, channels, rate, bits, align int
	start, size                      int64
}

// Check the physical extent of every chunk before trusting the PCM frame
// count. ReadAt skips artwork and leaves the descriptor ready for ffmpeg.
func parseWAV(ctx context.Context, file *os.File, end, size int64) (wave, error) {
	bad := domain.Fail(domain.AudioUnreadable)
	if end != size {
		return wave{}, bad
	}
	var w wave
	var chunk [8]byte
	for pos := int64(12); pos < end; {
		if _, err := file.ReadAt(chunk[:], pos); err != nil || ctx.Err() != nil {
			return wave{}, bad
		}
		pos += 8
		length := int64(le.Uint32(chunk[4:]))
		if pos+length > end {
			return wave{}, bad
		}
		switch string(chunk[:4]) {
		case "fmt ":
			if w.tag != 0 || !w.format(file, pos, length) {
				return wave{}, bad
			}
		case "data":
			if w.start != 0 {
				return wave{}, bad
			}
			w.start, w.size = pos, length
		}
		pos += length
		if pos < end {
			pos += length % 2
		}
	}
	if w.tag == 0 || w.start == 0 || w.size == 0 {
		return wave{}, bad
	}
	if w.native() && (w.align != w.channels*w.bits/8 || w.size%int64(w.align) != 0) {
		return wave{}, bad
	}
	return w, nil
}

func (w *wave) format(file *os.File, pos, length int64) bool {
	var b [40]byte
	if length < 16 {
		return false
	}
	if _, err := file.ReadAt(b[:min(int64(len(b)), length)], pos); err != nil {
		return false
	}
	w.tag = int(le.Uint16(b[:]))
	w.channels = int(le.Uint16(b[2:]))
	w.rate = int(le.Uint32(b[4:]))
	w.align = int(le.Uint16(b[12:]))
	w.bits = int(le.Uint16(b[14:]))
	if w.tag == 0xfffe {
		if length < 40 || le.Uint16(b[16:]) < 22 {
			return false
		}
		// WAVEFORMATEXTENSIBLE identifies PCM or IEEE float by a subtype GUID.
		if string(b[26:]) == "\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71" {
			w.tag = int(le.Uint16(b[24:]))
		}
	}
	return w.tag > 0 && w.channels > 0 && w.rate > 0 && w.align > 0
}

func (w wave) native() bool {
	if w.rate < domain.DecoderMinRate || w.rate > domain.DecoderMaxRate || w.channels > domain.DecoderMaxChannels {
		return false
	}
	return w.tag == 1 && (w.bits == 16 || w.bits == 24 || w.bits == 32) || w.tag == 3 && w.bits == 32
}

func (w wave) sample(b []byte) float64 {
	switch {
	case w.tag == 3:
		return float64(math.Float32frombits(le.Uint32(b))) * 32768
	case w.bits == 32:
		return float64(int32(le.Uint32(b))) / 65536
	case w.bits == 24:
		return float64(int32(b[2])<<24|int32(b[1])<<16|int32(b[0])<<8) / 65536
	default:
		return float64(int16(le.Uint16(b)))
	}
}

func (w wave) convert(ctx context.Context, file *os.File, limit int, dst *spool) (domain.Recording, error) {
	frames := int(w.size) / w.align
	seconds := float64(frames) / float64(w.rate)
	total := (frames*domain.SampleRate + w.rate - 1) / w.rate
	target := min(total, limit)
	rec := domain.Recording{DurationSeconds: &seconds, Truncated: total > limit}
	// Clip the source read too. Each output interval overlaps at most one
	// fractional source frame at its end.
	remaining := min(frames, (target*w.rate+domain.SampleRate-1)/domain.SampleRate)
	buf := make([]byte, min(remaining, domain.DecoderBlockSamples)*w.align)
	offset := w.start
	r := resampler{rate: w.rate}
	// The slowest native input can emit two output samples per frame.
	pcm := make([]int16, 0, domain.DecoderBlockSamples*domain.SampleRate/domain.DecoderMinRate)
	raw := make([]byte, 2*cap(pcm))
	for remaining > 0 {
		count := min(remaining, domain.DecoderBlockSamples)
		block := buf[:count*w.align]
		if _, err := file.ReadAt(block, offset); err != nil || ctx.Err() != nil {
			return domain.Recording{}, domain.Fail(domain.AudioUnreadable)
		}
		offset += int64(len(block))
		remaining -= count
		pcm = pcm[:0:min(cap(pcm), target-dst.samples)]
		for len(block) > 0 {
			v := w.sample(block)
			if w.channels == 2 {
				v = (v + w.sample(block[w.align/2:])) / 2
			}
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return domain.Recording{}, domain.Fail(domain.AudioUnreadable)
			}
			pcm = r.add(pcm, v)
			block = block[w.align:]
		}
		if remaining == 0 && dst.samples+len(pcm) < target {
			pcm = append(pcm, quantise(r.sum/float64(r.ticks)))
		}
		for i, v := range pcm {
			le.PutUint16(raw[2*i:], uint16(v))
		}
		if err := dst.append(raw[:2*len(pcm)]); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// Use integer time units at the product of the two rates. Integrating each
// output interval mixes all overlapping frames and avoids phase drift at
// fractional ratios (for example 44.1 kHz), including across block boundaries.
type resampler struct {
	rate, ticks int
	sum         float64
}

func (r *resampler) add(pcm []int16, v float64) []int16 {
	for left := domain.SampleRate; left > 0 && len(pcm) < cap(pcm); {
		width := min(left, r.rate-r.ticks)
		r.sum += v * float64(width)
		r.ticks += width
		left -= width
		if r.ticks == r.rate {
			pcm = append(pcm, quantise(r.sum/float64(r.rate)))
			r.sum, r.ticks = 0, 0
		}
	}
	return pcm
}

func quantise(v float64) int16 {
	return int16(math.Round(min(math.MaxInt16, max(math.MinInt16, v))))
}
