package decoder

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func fakeFFmpeg(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestFFmpegInput(t *testing.T) {
	t.Setenv("FFREPORT", "unexpected")
	fakeFFmpeg(t, `
test -z "${FFREPORT:-}"
read -r line
test "$line" = 'input'
case "$*" in
    *private*) exit 1 ;;
    *"-nostdin "*"-max_alloc "*"-protocol_whitelist pipe -i pipe:0 "*",atrim=end_sample=3 "*"-f s16le pipe:1") ;;
    *) exit 2 ;;
esac
printf '\001\000\000\000'
`)
	rec, err := (Decoder{Home: t.TempDir()}).Decode(t.Context(), recording(t, []byte("input\n")), budget(3))
	if err == nil {
		defer rec.PCM.Close()
	}
	if err != nil || rec.Truncated || rec.Samples != 2 || rec.DurationSeconds == nil || *rec.DurationSeconds != 2.0/domain.SampleRate {
		t.Fatalf("short stream: %d samples, %v", rec.Samples, err)
	}
	args := strings.Join(ffmpegArgs(3, true), " ")
	if !strings.Contains(args, "-protocol_whitelist fd -i fd: ") {
		t.Fatal("missing seekable descriptor")
	}
}

func TestFFmpegStopsAtBudget(t *testing.T) {
	fakeFFmpeg(t, `while :; do printf '\001\000\002\000'; done`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	rec, err := (Decoder{Home: t.TempDir()}).Decode(ctx, recording(t, []byte("input")), budget(3))
	if err == nil {
		defer rec.PCM.Close()
	}
	if err != nil || !rec.Truncated || rec.Samples != 3 || rec.DurationSeconds != nil {
		t.Fatalf("long stream: %d samples, %v", rec.Samples, err)
	}
}

func TestFFmpegErrors(t *testing.T) {
	f := recording(t, []byte("input"))
	t.Setenv("PATH", t.TempDir())
	if _, err := (Decoder{Home: t.TempDir()}).Decode(t.Context(), f, budget(10)); domain.CodeOf(err) != domain.DecoderMissing {
		t.Fatalf("missing ffmpeg: %v", err)
	}
	fakeFFmpeg(t, `printf 'private' >&2; printf '\000\000'; exit 1`)
	if _, err := (Decoder{Home: t.TempDir()}).Decode(t.Context(), f, budget(10)); domain.CodeOf(err) != domain.AudioUnreadable || strings.Contains(err.Error(), "private") {
		t.Fatalf("failed ffmpeg: %v", err)
	}
	fakeFFmpeg(t, `exec /bin/sleep 30`)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := (Decoder{Home: t.TempDir()}).Decode(ctx, f, budget(10)); domain.CodeOf(err) != domain.Cancelled {
		t.Fatalf("timeout: %v", err)
	}
}

func TestPCMReadBoundary(t *testing.T) {
	limit := domain.DecoderBlockSamples + 1
	r := bytes.NewReader(make([]byte, limit*2+1))
	dst := &spool{file: recording(t, nil)}
	err := readPCM(r, limit, dst)
	if err != nil || dst.samples != limit || r.Len() != 1 {
		t.Fatal("read past budget")
	}
	if err = readPCM(r, limit, &spool{file: dst.file}); domain.CodeOf(err) != domain.AudioUnreadable {
		t.Fatal("accepted incomplete sample")
	}
}
