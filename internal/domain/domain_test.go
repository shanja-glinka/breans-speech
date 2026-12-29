package domain_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func TestPlan(t *testing.T) {
	c, err := catalogue.Load()
	if err != nil {
		t.Fatal(err)
	}
	q8 := domain.Key{Model: "gigaam-v4-ru-en", Variant: "q8"}
	q4 := domain.Key{Model: q8.Model, Variant: "q4"}
	tiny := domain.Key{Model: "tinyasr", Variant: "en-ru-uk"}
	allow := domain.Policy{Downloads: true}
	ru := domain.Options{Languages: []string{"ru"}}
	tests := []struct {
		name           string
		policy         domain.Policy
		opts           domain.Options
		installed      domain.Key
		want           domain.Key
		code           domain.Code
		reason, better string
	}{
		{name: "auto", policy: allow, want: domain.Key{Model: "tinyasr", Variant: "en-fa"}, better: q8.Model + "/q8"},
		{name: "wer", installed: q8, policy: allow, opts: ru, want: q8, reason: "FLEURS"},
		{name: "fixed", policy: allow, opts: domain.Options{Model: q4.Model, Variant: q4.Variant}, want: q4},
		{name: "engine denied", policy: domain.Policy{Downloads: true, Engines: []string{"tinyasr"}}, opts: ru, want: tiny},
		{name: "model denied", policy: domain.Policy{Models: []string{}}, opts: ru, code: domain.PolicyDenied},
		{name: "unknown", policy: allow, opts: domain.Options{Model: "unknown"}, code: domain.ModelUnknown},
		{name: "unknown variant", policy: allow, opts: domain.Options{Model: tiny.Model, Variant: "q4"}, code: domain.ModelUnknown},
		{name: "language", policy: allow, opts: domain.Options{Languages: []string{"de"}}, want: domain.Key{Model: "tinyasr", Variant: "fr-de"}},
		{name: "unsupported", policy: allow, opts: domain.Options{Languages: []string{"zz"}}, code: domain.LanguageUnsupported},
		{name: "full set", policy: allow, opts: domain.Options{Languages: []string{"ru", "uk"}}, installed: q8, want: tiny},
		{name: "first only", installed: q8, policy: allow, opts: domain.Options{Languages: []string{"ru", "de"}}, want: q8, reason: "first language"},
		{name: "capability", policy: allow, opts: domain.Options{Languages: ru.Languages, Capabilities: []string{"language_detection"}}, want: tiny},
		{name: "hint", policy: allow, opts: domain.Options{Languages: ru.Languages, Vocabulary: []string{"hint"}}, installed: q8, want: q8, reason: "Vocabulary ignored"},
		{name: "unknown setting", policy: allow, opts: domain.Options{Settings: map[string]int{"width": 3}}, code: domain.SettingInvalid},
		{name: "memory", opts: ru, policy: domain.Policy{Downloads: true, MemoryMB: 365}, want: tiny, better: q4.Model + "/q4"},
		{name: "too large", opts: ru, policy: domain.Policy{Downloads: true, MemoryMB: 339}, installed: tiny, code: domain.MemoryLimit},
		{name: "small", opts: domain.Options{Profile: "small", Languages: ru.Languages}, policy: allow, want: tiny},
		{name: "no speed evidence", opts: domain.Options{Profile: "fast", Languages: ru.Languages}, policy: allow, want: tiny, reason: "No speed"},
		{name: "installed", opts: ru, installed: q4, want: q4, better: q8.Model + "/q8"},
		{name: "offline", opts: ru, code: domain.ModelNotInstalled},
		{name: "invalid profile", policy: allow, opts: domain.Options{Profile: "bad"}, code: domain.RequestInvalid},
	}
	machine := domain.Machine{Memory: domain.Limit{Max: 1024}}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := domain.Plan(tc.opts, c, map[domain.Key]bool{tc.installed: true}, machine, tc.policy)
			if domain.CodeOf(err) != tc.code || got.Key != tc.want || got.Better != tc.better || !strings.Contains(strings.Join(got.Reasons, " "), tc.reason) {
				t.Fatalf("plan %+v, error %v", got, err)
			}
			if tc.name == "first only" && !slices.Equal(got.Languages, []string{"ru"}) {
				t.Fatal("did not narrow languages")
			}
		})
	}
	c.Models[0].Variants[1].Evidence["rtf"] = 0.2
	c.Models[0].Variants[0].Evidence["rtf"] = 0.4
	p, err := domain.Plan(domain.Options{Profile: "fast"}, c, map[domain.Key]bool{q4: true, q8: true}, machine, allow)
	if err != nil || p.Key != q4 {
		t.Fatalf("measured speed: %+v %v", p, err)
	}
	machine.Memory.Max = 340
	if p, err := domain.Plan(ru, c, nil, machine, allow); err != nil || p.Key != tiny {
		t.Fatalf("machine cap: %+v %v", p, err)
	}
}

func TestTransitions(t *testing.T) {
	states := []domain.State{domain.Queued, domain.Preparing, domain.Running, domain.Succeeded, domain.Failed, domain.JobCancelled}
	for _, from := range states {
		for _, to := range states {
			j := domain.Job{State: from}
			terminal := from == domain.Succeeded || from == domain.Failed || from == domain.JobCancelled
			allowed := !terminal && (to == domain.Failed || to == domain.JobCancelled || from == domain.Queued && to == domain.Preparing ||
				(from == domain.Queued || from == domain.Preparing) && to == domain.Running || from == domain.Running && to == domain.Succeeded)
			if err := j.Transition(to); (err == nil) != allowed || allowed && j.State != to || !allowed && j.State != from {
				t.Errorf("%s to %s: %v", from, to, err)
			}
		}
	}
}

func TestCoverageAndLimits(t *testing.T) {
	class, l, err := domain.Usage("voice_message")
	if err != nil || class != domain.Message || l.Max != 3*time.Minute {
		t.Fatal(l, err)
	}
	if d, cut := l.Apply(l.Max); cut || d != l.Max {
		t.Fatal("exact duration cut")
	}
	if _, cut := l.Apply(l.Max + 1); !cut {
		t.Fatal("lost truncation")
	}
	l = l.Effective(domain.Policy{MaxSeconds: 100}, time.Hour)
	if l.Source != "policy" || l.Max != 100*time.Second {
		t.Fatal(l)
	}
	l = l.Effective(domain.Policy{}, time.Second+time.Nanosecond)
	if l.Source != "request" || l.Samples() != domain.SampleRate {
		t.Fatal(l)
	}
	r := domain.Recording{Samples: l.Samples(), Truncated: true}
	if got := r.Result(l); got.ProcessedSeconds != 1 || got.DurationSeconds != nil || !got.Truncated || got.LimitSource != "request" {
		t.Fatal(got)
	}
	for _, o := range []domain.Options{
		{Max: 1}, {Vocabulary: make([]string, 201)}, {Vocabulary: []string{strings.Repeat("a", 81)}}, {Languages: []string{"EN1"}}, {Languages: make([]string, 101)},
	} {
		if o.Validate() == nil {
			t.Error("accepted invalid request")
		}
	}
}

func TestQuietCut(t *testing.T) {
	pcm := make([]byte, 2*domain.SampleRate)
	for i := range pcm {
		pcm[i] = 1
	}
	clear(pcm[2*13440 : 2*14080])
	n := domain.QuietCut(pcm[len(pcm)-2*domain.TailSamples(domain.SampleRate):], domain.SampleRate)
	if n < 13440 || n >= 14080 {
		t.Fatal(n)
	}
	if domain.QuietCut(nil, 0) != 0 {
		t.Fatal("invalid window")
	}
}
