package worker

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

// Supervisor keeps at most one engine loaded across serial recognition jobs.
type Supervisor struct {
	resolver ports.Resolver
	budgets  domain.WorkerBudgets
	idle     time.Duration
	mu       sync.Mutex
	current  *child
	loaded   domain.Run
	timer    *time.Timer
}

// New uses the trusted idle period and resolves assets before every launch.
func New(resolver ports.Resolver, idle time.Duration) *Supervisor {
	return &Supervisor{resolver: resolver, idle: idle, budgets: domain.DefaultWorkerBudgets()}
}

// Close releases any loaded process after the current job returns.
func (s *Supervisor) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unload()
	return nil
}

func (s *Supervisor) unload() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.current != nil {
		_ = s.current.stop(domain.Cancelled)
		s.current = nil
	}
}

func (s *Supervisor) retain() {
	if s.idle <= 0 {
		s.unload()
		return
	}
	// An expired callback may be waiting on the lock after a newer job begins.
	var timer *time.Timer
	timer = time.AfterFunc(s.idle, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.timer == timer {
			s.unload()
		}
	})
	s.timer = timer
}

func (s *Supervisor) acquire(ctx context.Context, run domain.Run) (*child, error) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	old := s.loaded
	if s.current != nil && s.current.failed() == nil && old.Key == run.Key && old.Engine == run.Engine &&
		old.Device == run.Device && old.MemoryMB == run.MemoryMB && (old.Class == domain.Batch) == (run.Class == domain.Batch) {
		return s.current, nil
	}
	s.unload()
	// The private verified executable exists only inside this callback.
	err := s.resolver.WithAssets(ctx, run.Key, func(assets domain.Assets) error {
		if ctx.Err() != nil {
			return domain.Fail(domain.Cancelled)
		}
		var launchErr error
		s.current, launchErr = launch(run, assets, s.budgets)
		if launchErr != nil {
			return launchErr
		}
		// Darwin can kill a freshly started executable if its staged file
		// disappears before the loader has finished mapping it.
		return s.current.handshake(ctx, run.Engine)
	})
	if err != nil {
		s.unload()
		return nil, err
	}
	s.loaded = run
	return s.current, nil
}

// Run lends a synchronous recognizer for the duration of use.
// Cancellation applies even while loading or blocked on the input pipe.
func (s *Supervisor) Run(ctx context.Context, run domain.Run, use func(int, domain.Recognize) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return domain.Fail(domain.Cancelled)
	}
	p, err := s.acquire(ctx, run)
	if err != nil {
		return err
	}
	cancel := context.AfterFunc(ctx, func() { _ = p.stop(domain.Cancelled) })
	err = p.serve(run, use)
	if !cancel() || ctx.Err() != nil {
		s.unload()
		return domain.Fail(domain.Cancelled)
	}
	if err == nil {
		err = p.failed()
	}
	if err != nil {
		s.unload()
		return err
	}
	s.retain()
	return nil
}

func (p *child) handshake(ctx context.Context, engine string) error {
	cancel := context.AfterFunc(ctx, func() { _ = p.stop(domain.Cancelled) })
	msg, err := p.read("", p.budgets.Load)
	if !cancel() || ctx.Err() != nil {
		return domain.Fail(domain.Cancelled)
	}
	if err != nil {
		return err
	}
	if !msg.validReady(engine) {
		return domain.Fail(domain.EngineFailed)
	}
	p.ready = msg
	return nil
}

func (p *child) serve(run domain.Run, use func(int, domain.Recognize) error) error {
	for key := range run.Settings {
		if !slices.Contains(p.ready.Settings, key) {
			return domain.Fail(domain.SettingInvalid)
		}
	}
	var failure error
	err := use(p.ready.MaxSeconds, func(piece domain.Piece) (domain.Recognition, error) {
		if failure != nil {
			return domain.Recognition{}, failure
		}
		result, err := p.recognize(piece, run)
		failure = err
		return result, err
	})
	if err != nil {
		return err
	}
	return failure
}
