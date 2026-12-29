package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/adapters/instance"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Connect reuses a compatible service or starts one under the instance lock.
// A replacement drains existing work before the new executable takes over.
func Connect(ctx context.Context, o Options) (*Client, error) {
	if o.Version == "" {
		o.Version = Version
	}
	if o.IdleExit != nil && *o.IdleExit < 0 {
		return nil, fail(domain.SettingInvalid)
	}
	home, err := instance.Home(o.Home)
	if err != nil {
		return nil, fail(domain.CodeOf(err))
	}
	path, err := instance.Socket(home)
	if err != nil {
		return nil, fail(domain.CodeOf(err))
	}
	c := localClient(path)
	bounded, cancel := context.WithTimeout(ctx, domain.StartTimeout)
	defer cancel()
	err = c.connect(bounded, home, o)
	if err != nil {
		c.Close()
		if ctx.Err() != nil {
			return nil, fail(domain.Cancelled)
		}
		return nil, err
	}
	return c, nil
}

func localClient(path string) *Client {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
		if err != nil {
			return nil, err
		}
		if !instance.SameUser(conn.(*net.UnixConn)) {
			conn.Close()
			return nil, fail(domain.PolicyDenied)
		}
		return conn, nil
	}}
	return &Client{http: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *Client) connect(ctx context.Context, home string, o Options) error {
	ticker := time.NewTicker(domain.ServicePoll)
	defer ticker.Stop()
	var lock *os.File
	var exited <-chan error
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	for ctx.Err() == nil {
		if lock == nil {
			var err error
			lock, err = instance.Lock(home, "start.lock")
			if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
				return fail(domain.ServiceUnavailable)
			}
		}
		if lock != nil {
			s, h, err := c.status(ctx, nil)
			if err == nil {
				cmp, compatible := versions(s.Version, o.Version)
				if !compatible {
					return fail(domain.ServiceUnavailable)
				}
				if h.Get("Breans-Pending") == "1" || cmp >= 0 && h.Get("Breans-Draining") == "" {
					return nil
				}
				if exited != nil {
					return fail(domain.ServiceUnavailable)
				}
				if h.Get("Breans-Draining") == "" {
					_, headers, e := c.status(ctx, http.Header{"Breans-Drain": {"1"}})
					if e == nil && headers.Get("Breans-Pending") == "1" {
						return nil
					}
					if e == nil && headers.Get("Breans-Draining") == "" {
						return fail(domain.ServiceUnavailable)
					}
				}
			} else if exited == nil {
				// A server holding its lock may still be starting or shutting down.
				probe, e := instance.Lock(home, "service.lock")
				if e == nil {
					probe.Close()
					exited, e = start(home, o)
					if e != nil {
						return fail(domain.ServiceUnavailable)
					}
				} else if !errors.Is(e, syscall.EWOULDBLOCK) {
					return fail(domain.ServiceUnavailable)
				}
			}
		}
		select {
		case <-ctx.Done():
			return fail(domain.ServiceUnavailable)
		case cause := <-exited:
			// A competing explicit serve may have won the bind.
			if _, e := c.Status(ctx); e != nil {
				var exit *exec.ExitError
				if errors.As(cause, &exit) && exit.ExitCode() == 2 {
					return fail(domain.SettingInvalid)
				}
				return fail(domain.ServiceUnavailable)
			}
			exited = nil
		case <-ticker.C:
		}
	}
	return fail(domain.ServiceUnavailable)
}

func start(home string, o Options) (<-chan error, error) {
	exe := o.Executable
	if exe == "" {
		exe = "breans-speech"
	}
	args := []string{"serve"}
	if o.IdleExit != nil {
		args = append(args, "--idle-exit", o.IdleExit.String())
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(append(os.Environ(), o.Env...), "BREANS_SPEECH_HOME="+home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return exited, nil
}

// Release versions are numeric triples. Build metadata never affects ordering.
func versions(running, want string) (int, bool) {
	parse := func(v string) ([3]int, bool) {
		v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "+")
		parts := strings.Split(v, ".")
		var n [3]int
		if len(parts) != len(n) {
			return n, false
		}
		for i, s := range parts {
			x, err := strconv.Atoi(s)
			if err != nil || x < 0 {
				return n, false
			}
			n[i] = x
		}
		return n, true
	}
	a, ok := parse(running)
	b, valid := parse(want)
	if !ok || !valid || a[0] != b[0] {
		return 0, false
	}
	for i := range a {
		if a[i] < b[i] {
			return -1, true
		}
		if a[i] > b[i] {
			return 1, true
		}
	}
	return 0, true
}
