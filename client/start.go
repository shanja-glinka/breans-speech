package client

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"syscall"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Keep only the tail, including a boundary byte to reject a truncated final line.
type diagnostic []byte

func (d *diagnostic) Write(p []byte) (int, error) {
	const capacity = domain.StartupLineBytes + 1
	n := len(p)
	if n >= capacity {
		*d = append((*d)[:0], p[n-capacity:]...)
	} else {
		if excess := len(*d) + n - capacity; excess > 0 {
			*d = (*d)[:copy(*d, (*d)[excess:])]
		}
		*d = append(*d, p...)
	}
	return n, nil
}

func (d diagnostic) failure() error {
	line := bytes.TrimSuffix(d, []byte{'\n'})
	pos := bytes.LastIndexByte(line, '\n')
	var e struct{ Code domain.Code }
	if pos < 0 && len(d) > domain.StartupLineBytes || json.Unmarshal(line[pos+1:], &e) != nil || domain.Fail(e.Code).Code != e.Code {
		return fail(domain.ServiceUnavailable)
	}
	// Child diagnostics may include private data. Only a known code crosses the boundary.
	return fail(e.Code)
}

func start(home string, o Options) (<-chan error, error) {
	exe := o.Executable
	if exe == "" {
		exe = "breans-speech"
	}
	args := []string{"serve", "--json"}
	if o.IdleExit != nil {
		args = append(args, "--idle-exit", o.IdleExit.String())
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(append(os.Environ(), o.Env...), "BREANS_SPEECH_HOME="+home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var tail diagnostic
	cmd.Stderr = &tail
	cmd.WaitDelay = domain.ShutdownTimeout
	if err := cmd.Start(); err != nil {
		return nil, fail(domain.ServiceUnavailable)
	}
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		if err != nil {
			err = tail.failure()
		}
		exited <- err
	}()
	return exited, nil
}
