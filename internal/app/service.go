package app

import (
	"context"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"os"
	"time"
)

// Decoder returns bounded, normalised samples without taking file ownership.
type Decoder interface {
	Check(context.Context) error
	Decode(context.Context, *os.File, domain.DurationLimit) (domain.Recording, error)
}

// Packs manages operations on exact, pinned catalogue keys.
type Packs interface {
	Check(context.Context) error
	Installed(context.Context) (map[domain.Key]bool, error)
	Install(context.Context, domain.Key) error
	UpgradeFailure(domain.Key) (time.Time, error)
	RecordUpgradeFailure(domain.Key, time.Time) error
	Remove(context.Context, domain.Key) error
}

// Worker leases a loaded model for one or more bounded pieces.
type Worker interface {
	Run(context.Context, domain.Run, func(int, domain.Recognize) error) error
}

// Results keeps completed jobs available across restarts.
type Results interface {
	Save(domain.Job) error
	Fetch(string) (domain.Job, error)
	Delete(string) error
	Sweep(time.Time) (time.Time, error)
}

// Config supplies the instance limits, ports and time source.
type Config struct {
	Catalogue   domain.Catalogue
	Policy      domain.Policy
	Machine     domain.Machine
	QueueLimit  domain.Limit
	MaxDuration time.Duration
	Version     string
	Decoder     Decoder
	Packs       Packs
	Workers     []Worker
	Results     Results
	Now         func() time.Time
}

// Service schedules recognition and shares the same policy with pack operations.
type Service struct {
	config   Config
	queue    queue
	upgrades upgrades
}

// New removes stale private results before accepting work.
func New(c Config) (*Service, error) {
	if c.Now == nil {
		c.Now = time.Now
	}
	if len(c.Workers) < 1 || len(c.Workers) > domain.MaxWorkers || c.QueueLimit.Max < 1 || c.QueueLimit.Max > domain.MaxQueue {
		return nil, domain.Fail(domain.SettingInvalid)
	}
	next, err := c.Results.Sweep(c.Now())
	if err != nil {
		return nil, err
	}
	s := &Service{config: c}
	s.queue.init(c.Workers)
	s.upgrades.init()
	s.queue.mu.Lock()
	s.armLocked(next)
	s.queue.mu.Unlock()
	return s, nil
}

// InstallPack chooses the requested pack using the same language and policy rules.
func (s *Service) InstallPack(ctx context.Context, o domain.Options) (domain.Key, error) {
	if o.Model == "" {
		return domain.Key{}, domain.Fail(domain.RequestInvalid)
	}
	policy := s.config.Policy
	if !policy.Downloads {
		return domain.Key{}, domain.Fail(domain.PolicyDenied)
	}
	selection, err := domain.Plan(o, s.config.Catalogue, nil, s.config.Machine, policy)
	if err != nil {
		return domain.Key{}, err
	}
	return selection.Key, s.config.Packs.Install(ctx, selection.Key)
}

// RemovePack removes the exact variant or all installed variants of a named model.
func (s *Service) RemovePack(ctx context.Context, key domain.Key) error {
	for _, m := range s.config.Catalogue.Models {
		if m.ID != key.Model {
			continue
		}
		if !s.config.Policy.Allows(m) {
			return domain.Fail(domain.PolicyDenied)
		}
		found := false
		for _, v := range m.Variants {
			if key.Variant != "" && key.Variant != v.ID {
				continue
			}
			found = true
			if err := s.config.Packs.Remove(ctx, domain.Key{Model: m.ID, Variant: v.ID}); err != nil {
				return err
			}
		}
		if found {
			return nil
		}
	}
	return domain.Fail(domain.ModelUnknown)
}

// ModelStatus describes one variant with the download cost including shared files.
type ModelStatus struct {
	ID            string   `json:"id"`
	Variant       string   `json:"variant"`
	Languages     []string `json:"languages"`
	DownloadBytes int64    `json:"download_bytes"`
	MemoryMB      int      `json:"memory_mb"`
	License       string   `json:"license"`
	Installed     bool     `json:"installed"`
	Allowed       bool     `json:"allowed"`
}

// Status reports effective instance limits and the current pack inventory.
type Status struct {
	Installing     string                     `json:"installing,omitempty"`
	Draining       bool                       `json:"draining"`
	PendingResults int                        `json:"pending_results"`
	Ready          bool                       `json:"ready"`
	Version        string                     `json:"version"`
	Workers        int                        `json:"workers"`
	Active         int                        `json:"active"`
	Queue          int                        `json:"queue"`
	Limits         map[string]domain.Coverage `json:"limits"`
	Memory         domain.Limit               `json:"-"`
	QueueLimit     domain.Limit               `json:"-"`
	Disk           domain.Limit               `json:"-"`
	Models         []ModelStatus              `json:"models"`
}

// Status applies the same ceilings as scheduling and planning.
func (s *Service) Status(ctx context.Context) (Status, error) {
	c := s.config
	installed, err := c.Packs.Installed(ctx)
	if err != nil {
		return Status{}, err
	}
	waiting, active := s.queue.load()
	result := Status{Version: c.Version, Queue: waiting, Active: active, Workers: len(c.Workers), QueueLimit: c.QueueLimit, Memory: c.Policy.Cap(c.Machine.Memory), Limits: map[string]domain.Coverage{}, Disk: domain.Limit{Max: c.Policy.DiskBytes, Source: "policy"}}
	for _, use := range []string{"dictation", "voice_message", "recording"} {
		_, l, _ := domain.Usage(use)
		l = l.Effective(c.Policy, c.MaxDuration)
		result.Limits[use] = domain.Coverage{MaxSeconds: l.Max.Seconds(), Source: l.Source}
	}
	result.Installing = s.upgrades.status()
	result.Models = []ModelStatus{}
	for _, m := range c.Catalogue.Models {
		if m.Kind == "detector" {
			continue
		}
		for _, v := range m.Variants {
			size := m.DownloadBytes(v)
			local := installed[domain.Key{Model: m.ID, Variant: v.ID}]
			allowed := c.Policy.Allows(m) && int64(v.MemoryMB) <= result.Memory.Max
			result.Models = append(result.Models, ModelStatus{m.ID, v.ID, v.Languages, size, v.MemoryMB, m.License, local, allowed})
			result.Ready = result.Ready || local && allowed
		}
	}
	return result, nil
}
