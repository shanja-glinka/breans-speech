package httpapi

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/adapters/instance"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
	"golang.org/x/sys/unix"
)

type peers struct{ *net.UnixListener }

func (p peers) Accept() (net.Conn, error) {
	for {
		c, err := p.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if instance.SameUser(c) {
			return c, nil
		}
		c.Close()
	}
}

func listen(path string) (net.Listener, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, domain.Fail(domain.PolicyDenied)
		}
		if err = os.Remove(path); err != nil {
			return nil, domain.Fail(domain.ServiceUnavailable)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, domain.Fail(domain.ServiceUnavailable)
	}
	socket, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, domain.Fail(domain.ServiceUnavailable)
	}
	if os.Chmod(path, 0600) != nil {
		socket.Close()
		return nil, domain.Fail(domain.PolicyDenied)
	}
	return peers{socket}, nil
}

func tokenFile(path string) (string, error) {
	denied := domain.Fail(domain.PolicyDenied)
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", denied
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", denied
	}
	data, err := io.ReadAll(io.LimitReader(f, domain.TokenBytes+1))
	token := strings.TrimSpace(string(data))
	if err != nil || len(data) > domain.TokenBytes || token == "" || strings.ContainsAny(token, " \r\n\t") {
		return "", denied
	}
	return token, nil
}

func tcp(config ports.ServeConfig, h http.Handler) (net.Listener, http.Handler, error) {
	host, port, err := net.SplitHostPort(config.TCP)
	if err != nil || !net.ParseIP(host).IsLoopback() || port == "" {
		return nil, nil, domain.Fail(domain.PolicyDenied)
	}
	token, err := tokenFile(config.TokenFile)
	if err != nil {
		return nil, nil, err
	}
	l, err := net.Listen("tcp", config.TCP)
	if err != nil {
		return nil, nil, domain.Fail(domain.ServiceUnavailable)
	}
	return l, authorized(l.Addr().String(), token, h), nil
}

func authorized(address, token string, next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(address)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, origin := r.Header["Origin"]
		foreign := r.Host != address && r.Host != net.JoinHostPort("localhost", port)
		if foreign || origin || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			problem(w, domain.Fail(domain.PolicyDenied))
			return
		}
		next.ServeHTTP(w, r)
	})
}

type lifetime struct {
	connections atomic.Int64
	last        atomic.Int64
}

func (l *lifetime) state(_ net.Conn, state http.ConnState) {
	switch state {
	case http.StateNew:
		l.connections.Add(1)
	case http.StateClosed, http.StateHijacked:
		l.last.Store(time.Now().UnixNano())
		l.connections.Add(-1)
	}
}

func (l *lifetime) server(ctx context.Context, h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: domain.HeaderTimeout, ReadTimeout: domain.ReadTimeout,
		IdleTimeout: -1, MaxHeaderBytes: domain.HeaderBytes, ConnState: l.state,
		BaseContext: func(net.Listener) context.Context { return ctx },
		ErrorLog:    log.New(io.Discard, "", 0)}
}

func (l *lifetime) wait(ctx context.Context, a *api, idle time.Duration, stopped <-chan struct{}) error {
	l.last.Store(time.Now().UnixNano())
	ticker := time.NewTicker(domain.ServicePoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-stopped:
			return domain.Fail(domain.ServiceUnavailable)
		case now := <-ticker.C:
			draining := a.draining.Load()
			if !draining && (idle == 0 || l.connections.Load() > 0) {
				continue
			}
			if a.active.Load() != 0 || a.instance.Service.Busy() {
				l.last.Store(now.UnixNano())
				continue
			}
			if pending, err := a.instance.Pending(); err != nil || pending != 0 {
				l.last.Store(now.UnixNano())
				continue
			}
			if draining || now.Sub(time.Unix(0, l.last.Load())) >= idle {
				return nil
			}
		}
	}
}

// Serve acquires the home before sweeping results or reclaiming a stale socket.
// The lock survives until all listeners and worker owners have stopped.
func Serve(ctx context.Context, config ports.ServeConfig, open func() (ports.Instance, error)) error {
	if config.IdleExit < 0 || config.TCP == "" && config.TokenFile != "" {
		return domain.Fail(domain.SettingInvalid)
	}
	path, err := instance.Socket(config.Home)
	if err != nil {
		return err
	}
	lock, err := instance.Lock(config.Home, "service.lock")
	if err != nil {
		return domain.Fail(domain.ServiceUnavailable)
	}
	defer lock.Close()
	in, err := open()
	if err != nil {
		return err
	}
	defer in.Close()
	// Publish only the fingerprint of the files actually parsed, before accepting clients.
	if _, err := lock.WriteAt(in.ConfigDigest[:], 0); err != nil {
		return domain.Fail(domain.ServiceUnavailable)
	}
	local, err := listen(path)
	if err != nil {
		return err
	}
	defer local.Close()
	a := newAPI(config.Home, in)
	a.inferenceOnly = config.InferenceOnly
	var life lifetime
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	servers := map[*http.Server]net.Listener{life.server(child, a): local}
	if config.TCP != "" {
		remote, h, err := tcp(config, a)
		if err != nil {
			return err
		}
		defer remote.Close()
		servers[life.server(child, h)] = remote
	}
	stopped := make(chan struct{}, len(servers))
	for srv, l := range servers {
		go func() {
			// Any listener exit before shutdown makes the instance unavailable.
			_ = srv.Serve(l)
			stopped <- struct{}{}
		}()
	}
	err = life.wait(ctx, a, config.IdleExit, stopped)
	cancel()
	limit, stop := context.WithTimeout(context.Background(), domain.ShutdownTimeout)
	defer stop()
	for srv := range servers {
		if e := srv.Shutdown(limit); e != nil {
			_ = srv.Close()
		}
	}
	return err
}
