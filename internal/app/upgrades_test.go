package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type upgradePacks struct {
	Packs
	calls  atomic.Int32
	failed time.Time
	start  chan struct{}
}

func (p *upgradePacks) UpgradeFailure(domain.Key) (time.Time, error) { return p.failed, nil }
func (p *upgradePacks) RecordUpgradeFailure(_ domain.Key, at time.Time) error {
	p.failed = at
	return nil
}
func (p *upgradePacks) Install(ctx context.Context, _ domain.Key) error {
	if p.calls.Add(1) == 1 {
		return domain.Fail(domain.DownloadFailed)
	}
	close(p.start)
	<-ctx.Done()
	return ctx.Err()
}

func TestUpgradeRetryAndClose(t *testing.T) {
	now := time.Unix(100, 0)
	p := &upgradePacks{start: make(chan struct{})}
	start := func() *Service {
		s := &Service{config: Config{Packs: p, Now: func() time.Time { return now }}}
		s.upgrades.init()
		return s
	}
	s := start()
	s.upgrade("model/best")
	s.upgrades.wg.Wait()
	if p.calls.Load() != 1 || !p.failed.Equal(now) {
		t.Fatal("missing failure marker")
	}
	s.Close()
	s = start()
	now = now.Add(time.Hour - time.Second)
	s.upgrade("model/best")
	s.upgrades.wg.Wait()
	if p.calls.Load() != 1 {
		t.Fatal("early retry")
	}
	now = now.Add(time.Second)
	s.upgrade("model/best")
	select {
	case <-p.start:
	case <-time.After(time.Second):
		t.Fatal("retry missing")
	}
	s.upgrade("other/best")
	if !s.Busy() || s.upgrades.status() != "model/best" {
		t.Fatal("overlapping or invisible installation")
	}
	s.StopUpgrades()
	s.upgrades.wg.Wait()
	// A job accepted just before drain may finish after cancellation.
	s.upgrade("other/best")
	s.Close()
	if s.Busy() || p.calls.Load() != 2 {
		t.Fatal("background installation survived shutdown")
	}
}
