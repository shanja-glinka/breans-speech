package decoder

import (
	"context"
	"github.com/shanja-glinka/breans-speech/internal/adapters/privatefile"
	"math"
	"os"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Decoder converts an open regular file into mono protocol PCM.
type Decoder struct{ Home, FFmpeg string }

type spool struct {
	file           *os.File
	samples, first int
	energy, peak   float64
}

func (s *spool) append(block []byte) error {
	for i := 0; i < len(block); i += 2 {
		v := float64(int16(le.Uint16(block[i:])))
		if v != 0 && s.peak == 0 {
			s.first = s.samples + i/2
		}
		s.energy += v * v
		s.peak = max(s.peak, math.Abs(v))
	}
	if _, err := s.file.Write(block); err != nil {
		return domain.Fail(domain.DiskFull)
	}
	s.samples += len(block) / 2
	return nil
}

// Decode applies the effective sample budget before measuring loudness.
func (d Decoder) Decode(ctx context.Context, input *os.File, limit domain.DurationLimit) (domain.Recording, error) {
	if limit.Samples() <= 0 {
		return domain.Recording{}, domain.Fail(domain.RequestInvalid)
	}
	bounded, cancel := context.WithTimeout(ctx, domain.DecoderTimeout)
	defer cancel()
	file, err := privatefile.Open(d.Home)
	if err != nil {
		return domain.Recording{}, err
	}
	dst := &spool{file: file}
	rec, err := d.decode(bounded, input, limit.Samples(), dst)
	if err == nil {
		err = dst.normalise(bounded)
	}
	if err != nil || bounded.Err() != nil {
		file.Close()
	}
	switch {
	case ctx.Err() != nil:
		return domain.Recording{}, domain.Fail(domain.Cancelled)
	case bounded.Err() != nil:
		return domain.Recording{}, domain.Fail(domain.AudioUnreadable)
	case err != nil:
		return domain.Recording{}, err
	}
	rec.PCM, rec.Samples, rec.Signal, rec.FirstSignal = file, dst.samples, dst.peak > 0, dst.first
	return rec, nil
}

func (d Decoder) decode(ctx context.Context, input *os.File, samples int, dst *spool) (domain.Recording, error) {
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
			return wav.convert(ctx, input, samples, dst)
		}
	}
	// ISO media can store the packet index after the audio. The ffmpeg fd
	// protocol preserves seeking there. Pipes work on older releases elsewhere.
	return ffmpeg(ctx, input, d.FFmpeg, dst, samples, string(header[4:8]) == "ftyp")
}

// One gain for the whole recording preserves pauses. The measured peak
// prevents louder words after a quiet introduction from clipping.
func (s *spool) normalise(ctx context.Context) error {
	if s.peak == 0 {
		return nil
	}
	rms := math.Sqrt(s.energy / float64(s.samples))
	gain := min(domain.DecoderMaxGain, math.MaxInt16/s.peak, domain.DecoderTargetRMS*math.MaxInt16/rms)
	buf := make([]byte, 2*domain.DecoderBlockSamples)
	for at := 0; at < 2*s.samples; at += len(buf) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		block := buf[:min(len(buf), 2*s.samples-at)]
		if _, err := s.file.ReadAt(block, int64(at)); err != nil {
			return domain.Fail(domain.AudioUnreadable)
		}
		for i := 0; i < len(block); i += 2 {
			v := int16(le.Uint16(block[i:]))
			le.PutUint16(block[i:], uint16(int16(math.Round(float64(v)*gain))))
		}
		if _, err := s.file.WriteAt(block, int64(at)); err != nil {
			return domain.Fail(domain.DiskFull)
		}
	}
	return nil
}
