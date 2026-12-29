package decoder

import (
	"bytes"
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func recording(t *testing.T, b []byte) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "private *; recording")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if _, err = f.Write(b); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	return f
}

func budget(samples int) domain.DurationLimit {
	return domain.DurationLimit{Max: time.Duration(samples) * (time.Second / domain.SampleRate), Source: "request"}
}

func riff(rate, channels, bits, tag int, pcm []byte) []byte {
	b := make([]byte, 44+len(pcm))
	align := channels * bits / 8
	copy(b, "RIFF")
	le.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], uint16(tag))
	le.PutUint16(b[22:], uint16(channels))
	le.PutUint32(b[24:], uint32(rate))
	le.PutUint32(b[28:], uint32(rate*align))
	le.PutUint16(b[32:], uint16(align))
	le.PutUint16(b[34:], uint16(bits))
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(len(pcm)))
	copy(b[44:], pcm)
	return b
}

func TestNativeFormats(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		bits, tag int
		frame     []byte
	}{
		{16, 1, []byte{0, 128, 0, 64}},
		{24, 1, []byte{0, 0, 128, 0, 0, 64}},
		{32, 1, []byte{0, 0, 0, 128, 0, 0, 0, 64}},
		{32, 3, []byte{0, 0, 128, 191, 0, 0, 0, 63}},
	} {
		for _, rate := range []int{8000, 16000, 22050, 44100, 48000} {
			b := riff(rate, 2, tc.bits, tc.tag, bytes.Repeat(tc.frame, rate))
			rec, err := (Decoder{Home: t.TempDir()}).Decode(t.Context(), recording(t, b), budget(domain.SampleRate))
			if err != nil || rec.Truncated || rec.DurationSeconds == nil || *rec.DurationSeconds != 1 || rec.Samples != domain.SampleRate {
				t.Fatalf("rate %d bits %d tag %d: %d samples, %v", rate, tc.bits, tc.tag, rec.Samples, err)
			}
			for _, s := range samples(t, rec) {
				if s != -int16(math.Round(domain.DecoderTargetRMS*math.MaxInt16)) {
					t.Fatal("incorrect stereo mix or gain")
				}
			}
		}
	}
}

func TestWAVStopsBeforeInvalidFloat(t *testing.T) {
	data := make([]byte, 8)
	le.PutUint32(data[4:], math.Float32bits(float32(math.NaN())))
	f := recording(t, riff(domain.SampleRate, 1, 32, 3, data))
	rec, err := (Decoder{Home: t.TempDir()}).Decode(t.Context(), f, budget(1))
	if err != nil || !rec.Truncated || rec.DurationSeconds == nil || *rec.DurationSeconds != 2.0/domain.SampleRate || rec.Samples != 1 || samples(t, rec)[0] != 0 {
		t.Fatalf("wrong coverage at budget, %v", err)
	}
	_, err = (Decoder{Home: t.TempDir()}).Decode(t.Context(), f, budget(2))
	if domain.CodeOf(err) != domain.AudioUnreadable {
		t.Fatalf("invalid float: %v", err)
	}
}

func TestBadWAV(t *testing.T) {
	good := riff(domain.SampleRate, 1, 16, 1, make([]byte, 2))
	for _, mutate := range []func([]byte){
		func(b []byte) { b[32] = 0 },
		func(b []byte) { b[22] = 0 },
		func(b []byte) { b[40] = 1 },
		func(b []byte) { b[4] = 0 },
		func(b []byte) { le.PutUint32(b[40:], math.MaxUint32) },
		func(b []byte) { le.PutUint32(b[16:], math.MaxUint32) },
	} {
		b := bytes.Clone(good)
		mutate(b)
		_, err := (Decoder{Home: t.TempDir()}).Decode(t.Context(), recording(t, b), budget(10))
		if domain.CodeOf(err) != domain.AudioUnreadable {
			t.Fatalf("corrupt input: %v", err)
		}
	}
}

func TestFixedGain(t *testing.T) {
	pcm := make([]int16, domain.DecoderBlockSamples*2)
	pcm[0] = 100
	pcm[len(pcm)-1] = 2000
	pcm = normalised(t, pcm)
	if pcm[0] != 100*domain.DecoderMaxGain || pcm[len(pcm)-1] != 20*pcm[0] {
		t.Fatal("expected one capped gain across both blocks")
	}
	pcm[len(pcm)-1] = math.MinInt16
	pcm = normalised(t, pcm)
	if pcm[len(pcm)-1] != -math.MaxInt16 {
		t.Fatal("peak clipped")
	}
}

func TestCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := (Decoder{Home: t.TempDir()}).Decode(ctx, recording(t, []byte("input")), budget(1))
	if domain.CodeOf(err) != domain.Cancelled {
		t.Fatalf("cancelled decode: %v", err)
	}
}
