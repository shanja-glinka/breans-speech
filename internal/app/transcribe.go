package app

import (
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"maps"
	"strings"
)

func (s *Service) process(f *flight) (domain.Transcript, error) {
	c := s.config
	_, profile, _ := domain.Usage(f.options.Use)
	l := profile.Effective(c.Policy, f.options.Max)
	recording, err := c.Decoder.Decode(f.ctx, f.input, l)
	if err != nil {
		return domain.Transcript{}, err
	}
	result := recording.Result(l)
	if !recording.HasSignal() {
		result.Reason = "no_speech"
		return result, s.phase(f, domain.Running, nil)
	}
	installed, err := c.Packs.Installed(f.ctx)
	if err != nil {
		return result, err
	}
	machine := c.Machine
	machine.Memory = c.Policy.Cap(machine.Memory)
	workerCap := int(machine.Memory.Max)
	for attempt := 0; attempt < 2; attempt++ {
		plan, err := domain.Plan(f.options, c.Catalogue, installed, machine, c.Policy)
		if err != nil {
			if attempt > 0 {
				return result, domain.Fail(domain.MemoryLimit)
			}
			return result, err
		}
		m, v, _ := c.Catalogue.Lookup(plan.Key)
		if attempt > 0 {
			plan.Reasons = append(plan.Reasons, "Retrying once with a lighter variant after memory_limit.")
		}
		if !installed[plan.Key] {
			if attempt == 0 {
				if err := s.phase(f, domain.Preparing, &plan); err != nil {
					return result, err
				}
			}
			if err = c.Packs.Install(f.ctx, plan.Key); err != nil {
				return result, err
			}
		}
		if err = s.phase(f, domain.Running, &plan); err != nil {
			return result, err
		}
		run := runConfig(f, plan, m, workerCap)
		result.Models = append(result.Models, plan.Model+"/"+plan.Variant)
		// Restart from sample zero after failure. Never combine a failed prefix
		// with a complete second recognition.
		current := result
		err = c.Worker.Run(f.ctx, run, func(maxSeconds int, recognize domain.Recognize) error {
			return s.recognize(f, recording, plan, maxSeconds, recognize, &current)
		})
		if err == nil {
			return current, nil
		}
		if domain.CodeOf(err) != domain.MemoryLimit || attempt != 0 {
			return result, err
		}
		// The estimate filters retry candidates. It is not a new operating limit.
		machine.Memory = domain.Limit{Max: int64(v.MemoryMB - 1), Source: "retry"}
	}
	return result, domain.Fail(domain.MemoryLimit)
}

func runConfig(f *flight, p domain.Selection, m domain.Model, cap int) domain.Run {
	settings := make(map[string]int)
	for name, spec := range m.Settings {
		settings[name] = spec.Default
	}
	maps.Copy(settings, f.options.Models[m.ID].Settings)
	maps.Copy(settings, f.options.Settings)
	return domain.Run{Key: p.Key, Engine: m.Engine, Device: p.Device, MemoryMB: cap, Class: f.class, Capabilities: m.Capabilities, Settings: settings}
}

func (s *Service) phase(f *flight, state domain.State, plan *domain.Selection) error {
	s.queue.mu.Lock()
	defer s.queue.mu.Unlock()
	if f.ctx.Err() != nil {
		return domain.Fail(domain.Cancelled)
	}
	f.job.Plan = plan
	if f.job.State == state {
		return nil
	}
	return f.job.Transition(state)
}

func (s *Service) progress(f *flight, seconds float64) {
	s.queue.mu.Lock()
	defer s.queue.mu.Unlock()
	f.job.ProcessedSeconds = max(f.job.ProcessedSeconds, seconds)
}

func (s *Service) recognize(f *flight, r domain.Recording, p domain.Selection, seconds int, recognize domain.Recognize, t *domain.Transcript) error {
	languages := p.Languages
	var text strings.Builder
	for at := 0; at < len(r.PCM); {
		if f.ctx.Err() != nil {
			return domain.Fail(domain.Cancelled)
		}
		n := domain.Window(r.PCM[at:], seconds)
		if n == 0 {
			return domain.Fail(domain.EngineFailed)
		}
		offset := float64(at) / domain.SampleRate
		piece := domain.Piece{PCM: r.PCM[at : at+n], Languages: languages, Vocabulary: f.options.Vocabulary,
			Progress: func(value float64) { s.progress(f, offset+value) }}
		response, err := recognize(piece)
		if err != nil {
			return err
		}
		if t.Language == "" && response.Language != "" {
			t.Language = response.Language
			languages = []string{t.Language}
		}
		t.Speech = t.Speech || response.Speech
		for _, segment := range response.Segments {
			segment.Start += offset
			segment.End += offset
			if text.Len()+len(segment.Text)+len(t.Segments)*domain.SegmentOverhead > domain.MaxResultBytes/2 {
				return domain.Fail(domain.EngineFailed)
			}
			if text.Len() > 0 {
				text.WriteByte(' ')
			}
			text.WriteString(segment.Text)
			t.Segments = append(t.Segments, segment)
		}
		at += n
		s.progress(f, float64(at)/domain.SampleRate)
	}
	t.Text = text.String()
	if !t.Speech {
		t.Reason = "no_speech"
	}
	return nil
}
