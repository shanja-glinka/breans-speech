package app

import (
	"context"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

// Diagnose exercises each allowed installed engine through the normal guarded
// launch path. It never installs a missing model just to test readiness.
func (s *Service) Diagnose(ctx context.Context) []domain.Code {
	var problems []domain.Code
	if err := s.config.Decoder.Check(ctx); err != nil {
		problems = append(problems, domain.CodeOf(err))
	}
	check := s.config.Packs.Check(ctx)
	if err := check; err != nil {
		problems = append(problems, domain.CodeOf(err))
	}
	status, err := s.Status(ctx)
	if err != nil {
		return append(problems, domain.CodeOf(err))
	}
	eligible := false
	checked := map[string]bool{}
	for _, v := range status.Models {
		if !v.Allowed {
			continue
		}
		eligible = true
		if !v.Installed {
			continue
		}
		key := domain.Key{Model: v.ID, Variant: v.Variant}
		model, _, _ := s.config.Catalogue.Lookup(key)
		if checked[model.Engine] {
			continue
		}
		checked[model.Engine] = true
		run := domain.Run{Key: key, Engine: model.Engine, MemoryMB: int(status.Memory.Max), Device: "auto"}
		err := s.config.Workers[0].Run(ctx, run, func(int, domain.Recognize) error { return nil })
		if err != nil {
			problems = append(problems, domain.CodeOf(err))
		}
	}
	if !eligible {
		problems = append(problems, domain.PolicyDenied)
	} else if !status.Ready && check == nil {
		problems = append(problems, domain.ModelNotInstalled)
	}
	return problems
}
