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

func ffmpeg(ctx context.Context, input *os.File, executable string, dst *spool, limit int, seekable bool) (domain.Recording, error) {
	bad := domain.Fail(domain.AudioUnreadable)
	if executable == "" {
		executable = "ffmpeg"
	}
	path, err := exec.LookPath(executable)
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
	err = readPCM(out, limit, dst)
	hit := dst.samples == limit
	// A broken decoder must not keep writing or block after the sample budget.
	if hit || err != nil {
		cancel()
	}
	exit := cmd.Wait()
	cancel()
	if <-done {
		return domain.Recording{}, domain.Fail(domain.MemoryLimit)
	}
	if err != nil {
		return domain.Recording{}, err
	}
	if dst.samples == 0 || (!hit && exit != nil) {
		return domain.Recording{}, bad
	}
	// Without decoding an extra sample, exact EOF at the boundary cannot be
	// distinguished from a longer stream. Report the conservative coverage.
	rec := domain.Recording{Truncated: hit}
	if !hit {
		seconds := float64(dst.samples) / domain.SampleRate
		rec.DurationSeconds = &seconds
	}
	return rec, nil
}

// max_alloc only bounds a single allocation. Check the whole process too,
// failing closed if the OS persistently cannot supply a measurement.
func watchMemory(ctx context.Context, pid int, stop context.CancelFunc) bool {
	ticker := time.NewTicker(domain.DecoderSampleInterval)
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

func readPCM(out io.Reader, limit int, dst *spool) error {
	buf := make([]byte, 2*min(limit, domain.DecoderBlockSamples))
	for dst.samples < limit {
		n, err := io.ReadFull(out, buf[:min(len(buf), 2*(limit-dst.samples))])
		if n%2 != 0 || (err != nil && err != io.EOF && err != io.ErrUnexpectedEOF) {
			return domain.Fail(domain.AudioUnreadable)
		}
		if n > 0 {
			if e := dst.append(buf[:n]); e != nil {
				return e
			}
		}
		if err != nil {
			break
		}
	}
	return nil
}

// Check probes the trusted decoder executable without passing it a recording.
func (d Decoder) Check(ctx context.Context) error {
	path, err := exec.LookPath(d.FFmpeg)
	if err != nil || !filepath.IsAbs(path) {
		return domain.Fail(domain.DecoderMissing)
	}
	child, cancel := context.WithTimeout(ctx, domain.HeaderTimeout)
	defer cancel()
	cmd := exec.CommandContext(child, path, "-version")
	cmd.Env = []string{"LC_ALL=C"}
	if cmd.Run() != nil {
		return domain.Fail(domain.DecoderMissing)
	}
	return nil
}
