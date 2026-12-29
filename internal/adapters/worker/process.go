package worker

import (
	"bufio"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/adapters/process"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type child struct {
	budgets  domain.WorkerBudgets
	cmd      *exec.Cmd
	group    group
	input    io.WriteCloser
	output   *bufio.Reader
	shutdown sync.Once
	stopped  chan struct{}
	cause    domain.Code
	ready    message
	sequence uint64
}

func arguments(run domain.Run, files map[string]string) []string {
	args := []string{"run", "--protocol", "1"}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		args = append(args, "--asset", name+"="+files[name])
	}
	if run.Class == domain.Batch {
		args = append(args, "--threads", strconv.Itoa(domain.WorkerBatchThreads))
	}
	if run.Device != "" {
		args = append(args, "--device", run.Device)
	}
	return append(args, "--memory-cap-mb", strconv.Itoa(run.MemoryMB))
}

func launch(run domain.Run, assets domain.Assets, budgets domain.WorkerBudgets) (*child, error) {
	if !filepath.IsAbs(assets.Executable) || run.MemoryMB <= 0 || run.MemoryMB > math.MaxInt64/domain.MiB {
		return nil, domain.Fail(domain.EngineFailed)
	}
	// Only the outside RSS reading includes the mapped assets. Keep the
	// worker's private limit and the kernel limit unchanged.
	resident := int64(run.MemoryMB) * domain.MiB
	for _, path := range assets.Files {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > math.MaxInt64-resident {
			return nil, domain.Fail(domain.PackCorrupt)
		}
		resident += info.Size()
	}
	cmd := exec.Command(assets.Executable, arguments(run, assets.Files)...)
	// Options and vocabulary travel only in the protocol, never in inherited environment variables.
	cmd.Env = []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, domain.Fail(domain.EngineFailed)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, domain.Fail(domain.EngineFailed)
	}
	diagnostics, err := cmd.StderrPipe()
	if err != nil {
		input.Close()
		output.Close()
		return nil, domain.Fail(domain.EngineFailed)
	}
	limit := int64(run.MemoryMB) * domain.MiB
	g := configure(cmd.SysProcAttr, limit)
	if err := cmd.Start(); err != nil {
		g.close()
		return nil, domain.Fail(domain.EngineFailed)
	}
	p := &child{budgets: budgets, cmd: cmd, group: g, input: input, output: bufio.NewReaderSize(output, domain.WorkerLineBytes), stopped: make(chan struct{})}
	if run.Class == domain.Batch {
		// Sandboxed macOS can deny even a priority decrease. The protocol
		// thread limit still restricts batch CPU usage in that case.
		if err := syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, domain.WorkerBatchNice); err != nil && err != syscall.EPERM && err != syscall.EACCES {
			return nil, p.stop(domain.EngineFailed)
		}
	}
	go p.guard(resident)
	go p.discard(diagnostics)
	return p, nil
}

func (p *child) discard(diagnostics io.Reader) {
	if _, err := io.CopyN(io.Discard, diagnostics, domain.WorkerStderrBytes+1); err == nil {
		_ = p.stop(domain.EngineFailed)
	}
}

func (p *child) guard(limit int64) {
	ticker := time.NewTicker(p.budgets.Sample)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopped:
			return
		case <-ticker.C:
			rss, err := process.ResidentBytes(p.cmd.Process.Pid)
			if err != nil {
				_ = p.stop(domain.EngineFailed)
				return
			}
			if rss > limit {
				_ = p.stop(domain.MemoryLimit)
				return
			}
		}
	}
}

// Signal before reaping so a recycled PID cannot target an unrelated group.
// Wait also closes the pipes, unblocking a stalled read or PCM write.
func (p *child) stop(code domain.Code) error {
	p.shutdown.Do(func() {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		_ = p.cmd.Wait()
		if p.cmd.ProcessState.ExitCode() == 99 || p.group.exceeded() {
			code = domain.MemoryLimit
		}
		p.group.close()
		p.cause = code
		close(p.stopped)
	})
	return domain.Fail(p.cause)
}

func (p *child) failed() error {
	select {
	case <-p.stopped:
		return domain.Fail(p.cause)
	default:
		return nil
	}
}
