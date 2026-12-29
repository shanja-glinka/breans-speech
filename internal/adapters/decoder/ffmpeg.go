package decoder

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/adapters/process"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func ffmpegArgs(limit int, seekable bool) []string {
	protocol, url := "pipe", "pipe:0"
	if seekable {
		protocol, url = "fd", "fd:"
	}
	// Place atrim after resampling. Timestamp limits alone can cut a stream
	// short on discontinuities or emit extra samples on a malformed timeline.
	rate := strconv.Itoa(domain.SampleRate)
	return []string{
		"-nostdin", "-hide_banner", "-loglevel", "quiet", "-xerror",
		"-max_alloc", strconv.Itoa(domain.DecoderAllocationBytes),
		"-filter_threads", "1", "-threads", "1",
		"-probesize", strconv.Itoa(domain.DecoderProbeBytes),
		"-analyzeduration", strconv.FormatInt(domain.DecoderProbeTime.Microseconds(), 10),
		"-protocol_whitelist", protocol, "-i", url,
		"-map", "0:a:0", "-vn", "-sn", "-dn", "-map_metadata", "-1",
		"-af", "aresample=" + rate + ",atrim=end_sample=" + strconv.Itoa(limit),
		"-ac", "1", "-ar", rate, "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1",
	}
}

func ffmpeg(ctx context.Context, input *os.File, limit int, seekable bool) (domain.Recording, error) {
	bad := domain.Fail(domain.AudioUnreadable)
	path, err := exec.LookPath("ffmpeg")
	if err != nil || !filepath.IsAbs(path) {
		return domain.Recording{}, domain.Fail(domain.DecoderMissing)
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, path, ffmpegArgs(limit, seekable)...)
	// In particular, never inherit FFREPORT or a user-controlled log path.
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Stdin = input
	out, err := cmd.StdoutPipe()
	if err != nil {
		return domain.Recording{}, bad
	}
	defer out.Close()
	// Unblock a pending read even if another process inherited the write end.
	cmd.Cancel = func() error {
		out.Close()
		return cmd.Process.Kill()
	}
	if cmd.Start() != nil {
		return domain.Recording{}, bad
	}
	done := make(chan bool, 1)
	go func() { done <- watchMemory(child, cmd.Process.Pid, cancel) }()
	pcm, err := readPCM(out, limit)
	hit := len(pcm) == limit
	// A broken decoder must not keep writing or block after the sample budget.
	if hit || err != nil {
		cancel()
	}
	exit := cmd.Wait()
	cancel()
	if <-done {
		return domain.Recording{}, domain.Fail(domain.MemoryLimit)
	}
	if err != nil || len(pcm) == 0 || (!hit && exit != nil) {
		return domain.Recording{}, bad
	}
	// Without decoding an extra sample, exact EOF at the boundary cannot be
	// distinguished from a longer stream. Report the conservative coverage.
	rec := domain.Recording{PCM: pcm, Truncated: hit}
	if !hit {
		seconds := float64(len(pcm)) / domain.SampleRate
		rec.DurationSeconds = &seconds
	}
	return rec, nil
}

// max_alloc only bounds a single allocation. Check the whole process too,
// failing closed if the OS persistently cannot supply a measurement.
func watchMemory(ctx context.Context, pid int, stop context.CancelFunc) bool {
	ticker := time.NewTicker(domain.WorkerSampleInterval)
	defer ticker.Stop()
	missed := false
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			n, err := process.ResidentBytes(pid)
			if n > domain.DecoderMemoryBytes || (err != nil && missed) {
				stop()
				return true
			}
			missed = err != nil
		}
	}
}

func readPCM(out io.Reader, limit int) ([]int16, error) {
	buf := make([]byte, 2*min(limit, domain.DecoderBlockSamples))
	pcm := make([]int16, 0, len(buf)/2)
	for len(pcm) < limit {
		n, err := io.ReadFull(out, buf[:min(len(buf), 2*(limit-len(pcm)))])
		if n%2 != 0 || (err != nil && err != io.EOF && err != io.ErrUnexpectedEOF) {
			return nil, domain.Fail(domain.AudioUnreadable)
		}
		if len(pcm)+n/2 > cap(pcm) {
			next := make([]int16, len(pcm), min(2*cap(pcm), limit))
			copy(next, pcm)
			pcm = next
		}
		for i := 0; i < n; i += 2 {
			pcm = append(pcm, int16(le.Uint16(buf[i:])))
		}
		if err != nil {
			break
		}
	}
	return pcm, nil
}
