package decoder

import (
	"context"
	"math"
	"os"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Decoder converts an open regular file into mono protocol PCM.
type Decoder struct{}

// Decode applies the effective sample budget before measuring loudness.
func (Decoder) Decode(ctx context.Context, input *os.File, limit domain.DurationLimit) (domain.Recording, error) {
	if limit.Samples() <= 0 {
		return domain.Recording{}, domain.Fail(domain.RequestInvalid)
	}
	bounded, cancel := context.WithTimeout(ctx, domain.DecoderTimeout)
	defer cancel()
	rec, err := decode(bounded, input, limit.Samples())
	if err == nil {
		normalise(bounded, rec.PCM)
	}
	switch {
	case ctx.Err() != nil:
		return domain.Recording{}, domain.Fail(domain.Cancelled)
	case bounded.Err() != nil:
		return domain.Recording{}, domain.Fail(domain.AudioUnreadable)
	case err != nil:
		return domain.Recording{}, err
	}
	return rec, nil
}

func decode(ctx context.Context, input *os.File, samples int) (domain.Recording, error) {
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || ctx.Err() != nil {
		return domain.Recording{}, domain.Fail(domain.AudioUnreadable)
	}
	var header [12]byte
	n, err := input.ReadAt(header[:], 0)
	if err != nil && int64(n) != info.Size() {
		return domain.Recording{}, domain.Fail(domain.AudioUnreadable)
	}
	if string(header[:4]) == "RIFF" && string(header[8:]) == "WAVE" {
		wav, err := parseWAV(ctx, input, int64(le.Uint32(header[4:]))+8, info.Size())
		if err != nil {
			return domain.Recording{}, err
		}
		if wav.native() {
			return wav.convert(ctx, input, samples)
		}
	}
	// ISO media can store the packet index after the audio. The ffmpeg fd
	// protocol preserves seeking there. Pipes work on older releases elsewhere.
	return ffmpeg(ctx, input, samples, string(header[4:8]) == "ftyp")
}

// Two scans of the limited buffer keep gain fixed across pauses. Measuring the
// peak over the same samples prevents a quiet introduction clipping later words.
func normalise(ctx context.Context, pcm []int16) {
	var energy, peak float64
	for start := 0; start < len(pcm); start += domain.DecoderBlockSamples {
		if ctx.Err() != nil {
			return
		}
		for _, s := range pcm[start:min(start+domain.DecoderBlockSamples, len(pcm))] {
			v := float64(s)
			energy += v * v
			peak = max(peak, math.Abs(v))
		}
	}
	if peak == 0 {
		return
	}
	rms := math.Sqrt(energy / float64(len(pcm)))
	gain := min(domain.DecoderMaxGain, math.MaxInt16/peak, domain.DecoderTargetRMS*math.MaxInt16/rms)
	for start := 0; start < len(pcm); start += domain.DecoderBlockSamples {
		if ctx.Err() != nil {
			return
		}
		block := pcm[start:min(start+domain.DecoderBlockSamples, len(pcm))]
		for i, s := range block {
			block[i] = int16(math.Round(float64(s) * gain))
		}
	}
}
