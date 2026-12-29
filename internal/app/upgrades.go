package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type upgrades struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	active string
	retry  map[string]time.Time
}

func (u *upgrades) init() {
	u.ctx, u.cancel = context.WithCancel(context.Background())
	u.retry = make(map[string]time.Time)
}

func (u *upgrades) status() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.active
}

func (u *upgrades) close() {
	u.cancel()
	u.wg.Wait()
}

// StopUpgrades cancels optional transfers during drain. Accepted jobs still own
// their installation contexts and may need the pack lock to finish.
func (s *Service) StopUpgrades() {
	s.upgrades.cancel()
}

// Start after recognition so the pack-store lock cannot delay the first launch.
func (s *Service) upgrade(name string) {
	u := &s.upgrades
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx.Err() != nil || u.active != "" || s.config.Now().Before(u.retry[name]) {
		return
	}
	u.active = name
	u.wg.Go(func() {
		model, variant, _ := strings.Cut(name, "/")
		key := domain.Key{Model: model, Variant: variant}
		err := s.installUpgrade(u.ctx, key)
		u.mu.Lock()
		defer u.mu.Unlock()
		u.active = ""
		if err != nil {
			u.retry[name] = s.config.Now().Add(domain.UpgradeRetry)
		}
	})
}

// Busy includes publication and background downloads in the idle decision.
func (s *Service) Busy() bool {
	q := &s.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.active != nil || len(q.pending) > 0 || s.upgrades.status() != ""
}

func (s *Service) installUpgrade(ctx context.Context, key domain.Key) error {
	packs := s.config.Packs
	last, err := packs.UpgradeFailure(key)
	if err != nil {
		return err
	}
	if !last.IsZero() && s.config.Now().Before(last.Add(domain.UpgradeRetry)) {
		return nil
	}
	err = packs.Install(ctx, key)
	if err != nil && ctx.Err() == nil {
		if e := packs.RecordUpgradeFailure(key, s.config.Now()); e != nil {
			return e
		}
	}
	return err
}
