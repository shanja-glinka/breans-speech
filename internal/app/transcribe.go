package app

import (
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"io"
	"maps"
	"slices"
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
	defer recording.PCM.Close()
	result := recording.Result(l)
	if !recording.Signal {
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
	reason := ""
	if len(f.options.Languages) == 0 {
		lang, why := s.detect(f, recording, installed, workerCap)
		if f.ctx.Err() != nil {
			return result, domain.Fail(domain.Cancelled)
		}
		if lang != "" {
			f.options.Languages = []string{lang}
		}
		reason = why
	}
	for attempt := 0; attempt < 2; attempt++ {
		plan, err := domain.Plan(f.options, c.Catalogue, installed, machine, c.Policy)
		if err != nil {
			if attempt > 0 {
				return result, domain.Fail(domain.MemoryLimit)
			}
			return result, err
		}
		if reason != "" {
			plan.Reasons = append(plan.Reasons, reason)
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
			if attempt == 0 && plan.Better != "" && c.Policy.Downloads {
				s.upgrade(plan.Better)
			}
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
	for at := 0; at < r.Samples; {
		if f.ctx.Err() != nil {
			return domain.Fail(domain.Cancelled)
		}
		n, err := window(r, at, seconds)
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.Fail(domain.EngineFailed)
		}
		offset := float64(at) / domain.SampleRate
		piece := domain.Piece{PCM: io.NewSectionReader(r.PCM, int64(2*at), int64(n*2)), Samples: n, Languages: languages, Vocabulary: f.options.Vocabulary,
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

func window(r domain.Recording, at, seconds int) (int, error) {
	if seconds <= 0 {
		return 0, domain.Fail(domain.EngineFailed)
	}
	left := r.Samples - at
	if seconds >= (left+domain.SampleRate-1)/domain.SampleRate {
		return left, nil
	}
	end := seconds * domain.SampleRate
	tail := make([]byte, 2*domain.TailSamples(end))
	if _, err := r.PCM.ReadAt(tail, int64(2*(at+end)-len(tail))); err != nil {
		return 0, domain.Fail(domain.AudioUnreadable)
	}
	return domain.QuietCut(tail, end), nil
}

func (s *Service) detect(f *flight, r domain.Recording, installed map[domain.Key]bool, cap int) (string, string) {
	c := s.config
	for _, m := range c.Catalogue.Models {
		if m.Kind != "detector" || !slices.Contains(m.Capabilities, "identify") {
			continue
		}
		if !c.Policy.Allows(m) {
			return "", "Policy forbids language detection. Using model defaults."
		}
		for _, v := range m.Variants {
			if v.MemoryMB <= 0 || v.MemoryMB > cap {
				continue
			}
			key := domain.Key{Model: m.ID, Variant: v.ID}
			if !installed[key] {
				if !c.Policy.Downloads {
					return "", "Detector unavailable offline. Using model defaults."
				}
				if s.phase(f, domain.Preparing, nil) != nil || c.Packs.Install(f.ctx, key) != nil {
					return "", "Detector installation failed. Using model defaults."
				}
			}
			run := domain.Run{Key: key, Engine: m.Engine, Device: "auto", MemoryMB: cap, Class: f.class, Capabilities: m.Capabilities}
			var lang string
			err := c.Worker.Run(f.ctx, run, func(seconds int, send domain.Recognize) error {
				// Skip leading digital silence only for identification. Recognition
				// always receives the entire timeline.
				n := min(domain.IdentifySamples, r.Samples-r.FirstSignal, min(seconds, domain.IdentifySamples/domain.SampleRate)*domain.SampleRate)
				res, err := send(domain.Piece{PCM: io.NewSectionReader(r.PCM, int64(r.FirstSignal*2), int64(n*2)), Samples: n, Identify: true})
				if res.Speech {
					lang = res.Language
				}
				return err
			})
			if err == nil && domain.ValidLanguage(lang) {
				return lang, "Detected language " + lang + "."
			}
			return "", "Language detection was inconclusive. Using model defaults."
		}
	}
	return "", "No eligible detector. Using model defaults."
}
