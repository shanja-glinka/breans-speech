package app_test

import (
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/internal/adapters/results"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type firstUse struct {
	fake
	detectorFails bool
	detected      int
	started       chan struct{}
	release       chan struct{}
	ready         chan struct{}
}

func (f *firstUse) Decode(context.Context, *os.File, domain.DurationLimit) (domain.Recording, error) {
	pcm := make([]byte, domain.SampleRate*80)
	pcm[domain.SampleRate*2] = 1
	return domain.Recording{PCM: fakePCM{bytes.NewReader(pcm)}, Samples: len(pcm) / 2, Signal: true, FirstSignal: domain.SampleRate}, nil
}

func (f *firstUse) Installed(context.Context) (map[domain.Key]bool, error) {
	return maps.Clone(f.installed), nil
}

func (f *firstUse) Install(ctx context.Context, key domain.Key) error {
	if key.Model == "language-detector" && f.detectorFails {
		return domain.Fail(domain.DownloadFailed)
	}
	if key.Variant == "q8" {
		close(f.started)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.release:
			defer close(f.ready)
		}
	}
	f.installed[key] = true
	return nil
}

func (f *firstUse) Run(_ context.Context, r domain.Run, fn func(int, domain.Recognize) error) error {
	if !f.installed[r.Key] {
		return domain.Fail(domain.ModelNotInstalled)
	}
	return fn(60, func(p domain.Piece) (domain.Recognition, error) {
		data, err := io.ReadAll(p.PCM)
		if err != nil || len(data) != p.Samples*2 {
			return domain.Recognition{}, domain.Fail(domain.EngineFailed)
		}
		if p.Identify {
			if r.Key.Model != "language-detector" || len(data) != domain.IdentifySamples*2 || data[0] != 1 {
				return domain.Recognition{}, domain.Fail(domain.RequestInvalid)
			}
			f.detected++
			return domain.Recognition{Speech: true, Language: "ru"}, nil
		}
		if p.Samples != 40*domain.SampleRate || data[0] != 0 || f.detected != 0 && !slices.Equal(p.Languages, []string{"ru"}) {
			return domain.Recognition{}, domain.Fail(domain.RequestInvalid)
		}
		return domain.Recognition{Speech: true, Language: "ru", Segments: []domain.Segment{{End: 40, Text: "test"}}}, nil
	})
}

func TestFirstUse(t *testing.T) {
	for _, mode := range []string{"auto", "denied", "offline", "fixed"} {
		t.Run(mode, func(t *testing.T) {
			cat, err := catalogue.Load()
			if err != nil {
				t.Fatal(err)
			}
			storage, err := results.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			f := &firstUse{started: make(chan struct{}), detectorFails: mode == "offline"}
			f.installed = make(map[domain.Key]bool)
			policy := domain.Policy{Downloads: true}
			var opts domain.Options
			if mode == "denied" {
				policy.Models = []string{"tinyasr", "gigaam-v4-ru-en"}
			}
			if mode == "fixed" {
				opts.Languages = []string{"ru"}
				f.release, f.ready = make(chan struct{}), make(chan struct{})
			}
			s, err := app.New(app.Config{Catalogue: cat, Policy: policy, Machine: domain.Machine{Memory: domain.Limit{Max: 1024}}, QueueLimit: domain.Limit{Max: 1}, Results: storage, Packs: f, Decoder: f, Workers: []app.Worker{f}})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			j := wait(t, s, submit(t, s, "recording", opts))
			if j.Error != nil || j.Plan == nil || j.Plan.Model != "tinyasr" || j.Plan.Better != "gigaam-v4-ru-en/q8" {
				t.Fatal("wrong first use plan", j.Error)
			}
			if (mode == "auto") != (f.detected == 1) {
				t.Fatal("detector selection")
			}
			if (mode == "offline" || mode == "denied") && !strings.Contains(strings.Join(j.Plan.Reasons, " "), "defaults") {
				t.Fatal("missing fallback reason")
			}
			select {
			case <-f.started:
			case <-time.After(time.Second):
				t.Fatal("no upgrade")
			}
			status, err := s.Status(t.Context())
			if err != nil || status.Installing != j.Plan.Better {
				t.Fatal("invisible upgrade", err)
			}
			for _, model := range status.Models {
				if model.ID == "language-detector" {
					t.Fatal("detector listed")
				}
			}
			if mode == "fixed" {
				// The next recording needs the detector for the first time.
				next := wait(t, s, submit(t, s, "auto", domain.Options{}))
				if next.Error != nil || next.Plan == nil || next.Plan.Key != j.Plan.Key || f.detected != 1 {
					t.Fatal("automatic detection during upgrade", next.Error)
				}
				close(f.release)
				<-f.ready
				best := wait(t, s, submit(t, s, "upgraded", opts))
				if best.Error != nil || best.Plan == nil || best.Plan.Model+"/"+best.Plan.Variant != j.Plan.Better {
					t.Fatal("newly installed model was not selected", best.Error)
				}
			}
		})
	}
}
