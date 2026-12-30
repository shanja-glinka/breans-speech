package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/adapters/instance"
	"github.com/shanja-glinka/breans-speech/internal/adapters/settings"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Connect reuses a compatible service or starts one under the instance lock.
// A replacement drains existing work before the new executable takes over.
func Connect(ctx context.Context, o Options) (*Client, error) {
	if o.Version == "" {
		o.Version = Version
	}
	if parseVersion(o.Version) == nil || o.IdleExit != nil && *o.IdleExit < 0 {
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

// Serialize discovery and startup, but never hold this lock while stop waits
// for another client to fetch and confirm an outstanding result.
func starter(ctx context.Context, home string) (*os.File, error) {
	ticker := time.NewTicker(domain.ServicePoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		lock, err := instance.Lock(home, "start.lock")
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fail(domain.ServiceUnavailable)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil, fail(domain.Cancelled)
}

func stopped(home string) (bool, error) {
	probe, err := instance.Lock(home, "service.lock")
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, fail(domain.ServiceUnavailable)
	}
	probe.Close()
	return true, nil
}

func (c *Client) connect(ctx context.Context, home string, o Options) error {
	lock, err := starter(ctx, home)
	if err != nil {
		return err
	}
	defer lock.Close()
	ticker := time.NewTicker(domain.ServicePoll)
	defer ticker.Stop()
	var exited <-chan error
	for ctx.Err() == nil {
		status, err := c.Status(ctx)
		if err == nil {
			ready, e := c.reuse(ctx, home, o.Version, status, exited != nil)
			if e != nil || ready {
				return e
			}
		} else if exited == nil {
			free, e := stopped(home)
			if e != nil {
				return e
			}
			if free {
				exited, e = start(home, o)
				if e != nil {
					return e
				}
			}
		}
		select {
		case <-ctx.Done():
		case cause := <-exited:
			// An explicit serve may have won the race to bind.
			if _, e := c.Status(ctx); e != nil {
				if cause != nil {
					return cause
				}
				return fail(domain.ServiceUnavailable)
			}
			exited = nil
		case <-ticker.C:
		}
	}
	return fail(domain.ServiceUnavailable)
}

func (c *Client) reuse(ctx context.Context, home, want string, s Status, started bool) (bool, error) {
	cmp, compatible := versions(s.Version, want)
	if !compatible || started && cmp < 0 {
		return false, fail(domain.VersionConflict)
	}
	if !s.Draining {
		digest, readErr := settings.Fingerprint(home)
		same, err := instance.MatchesConfig(home, digest)
		if err != nil {
			return false, fail(domain.CodeOf(err))
		}
		if cmp >= 0 && same && readErr == nil {
			return true, nil
		}
		s, err = c.Drain(ctx)
		if err != nil {
			return false, err
		}
		if !s.Draining {
			return false, fail(domain.VersionConflict)
		}
	}
	// Recovery must remain possible. A draining service rejects all new work.
	return s.PendingResults > 0, nil
}

// Stop drains the local instance and waits for its lock to be released.
// It never starts a service or requires a compatible build or valid settings.
func Stop(ctx context.Context, home string) error {
	home, err := instance.Home(home)
	if err != nil {
		return fail(domain.CodeOf(err))
	}
	if _, err := os.Lstat(home); os.IsNotExist(err) {
		return nil
	}
	path, err := instance.Socket(home)
	if err != nil {
		return fail(domain.CodeOf(err))
	}
	bounded, cancel := context.WithTimeout(ctx, domain.StartTimeout)
	draining, err := beginStop(bounded, home, path)
	cancel()
	if err != nil || draining == nil {
		if ctx.Err() != nil {
			return fail(domain.Cancelled)
		}
		return err
	}
	ticker := time.NewTicker(domain.ServicePoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		free, err := stopped(home)
		if err != nil || free {
			return err
		}
		// Another client can start a replacement between probes.
		if info, e := os.Stat(path); e == nil && !os.SameFile(info, draining) {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return fail(domain.Cancelled)
}

func beginStop(ctx context.Context, home, path string) (os.FileInfo, error) {
	lock, err := starter(ctx, home)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	c := localClient(path)
	defer c.Close()
	ticker := time.NewTicker(domain.ServicePoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		free, err := stopped(home)
		if err != nil || free {
			return nil, err
		}
		// An explicit serve holds its lock while still preparing the socket.
		if info, err := os.Stat(path); err == nil {
			status, err := c.Drain(ctx)
			if err == nil {
				if !status.Draining {
					return nil, fail(domain.VersionConflict)
				}
				return info, nil
			}
			var problem *Error
			if !errors.As(err, &problem) || problem.Code != string(domain.ServiceUnavailable) {
				return nil, err
			}
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil, fail(domain.ServiceUnavailable)
}

// Attach connects to a managed Unix socket owned by this user. It never
// starts, drains or replaces a service. A tunnel must authenticate its peer.
func Attach(ctx context.Context, path, version string) (*Client, error) {
	if !filepath.IsAbs(path) || parseVersion(version) == nil {
		return nil, fail(domain.SettingInvalid)
	}
	c := localClient(path)
	c.managed = true
	wait, cancel := context.WithTimeout(ctx, domain.StartTimeout)
	defer cancel()
	status, err := c.Status(wait)
	if err == nil && status.Version != version {
		err = fail(domain.VersionConflict)
	}
	if err == nil && (status.Draining || !status.Ready) {
		err = fail(domain.ServiceUnavailable)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}
