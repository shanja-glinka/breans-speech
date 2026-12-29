package decoder

import (
	"encoding/binary"
	"io"
	"os"
	"runtime"
	"testing"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func samples(t *testing.T, rec domain.Recording) []int16 {
	t.Helper()
	defer rec.PCM.Close()
	pcm := make([]int16, rec.Samples)
	if err := binary.Read(io.NewSectionReader(rec.PCM, 0, int64(rec.Samples*2)), le, pcm); err != nil {
		t.Fatal(err)
	}
	return pcm
}

func normalised(t *testing.T, pcm []int16) []int16 {
	t.Helper()
	raw := make([]byte, len(pcm)*2)
	for i, v := range pcm {
		le.PutUint16(raw[i*2:], uint16(v))
	}
	rec, err := (Decoder{Home: t.TempDir()}).Decode(t.Context(), recording(t, riff(domain.SampleRate, 1, 16, 1, raw)), budget(len(pcm)))
	if err != nil {
		t.Fatal(err)
	}
	return samples(t, rec)
}

func TestFourHours(t *testing.T) {
	home := t.TempDir()
	limit := domain.DurationLimit{Max: domain.Longest}
	size := limit.Samples() * 2
	header := riff(domain.SampleRate, 1, 16, 1, nil)
	le.PutUint32(header[4:], uint32(size+36))
	le.PutUint32(header[40:], uint32(size))
	f := recording(t, header)
	block := make([]byte, domain.HashBlock)
	for i := 0; i < len(block); i += 2 {
		le.PutUint16(block[i:], 100)
	}
	for at := 0; at < size; at += len(block) {
		if _, err := f.WriteAt(block[:min(len(block), size-at)], int64(at+len(header))); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rec, err := (Decoder{Home: home}).Decode(t.Context(), f, limit)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.PCM.Close()
	n, err := io.Copy(io.Discard, io.NewSectionReader(rec.PCM, 0, int64(size)))
	runtime.ReadMemStats(&after)
	if err != nil || n != int64(size) || rec.Truncated || rec.Samples != limit.Samples() || !rec.Signal {
		t.Fatal("incorrect coverage", err)
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatal("PCM has a directory entry", err)
	}
	// Total allocation plus the live baseline bounds even peaks between GC samples.
	bound := before.HeapAlloc + (after.TotalAlloc - before.TotalAlloc)
	t.Logf("peak heap upper bound %d bytes", bound)
	if bound >= 64*domain.MiB {
		t.Fatal("recording exceeded heap budget")
	}
}
