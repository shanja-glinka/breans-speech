package domain

import (
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Options contains effective preferences, including per-model defaults.
type Options struct {
	Use, Profile, Model, Variant        string
	Languages, Vocabulary, Capabilities []string
	Max                                 time.Duration
	Settings                            map[string]int
	Models                              map[string]Preferences
}

// Preferences are applied only when their model is selected.
type Preferences struct {
	Variant, Device string
	Settings        map[string]int
}

// Machine describes the worker memory available on this instance.
type Machine struct{ Memory Limit }

// Selection explains the plan without exposing vocabulary or asset paths.
type Selection struct {
	Key
	Device    string   `json:"device"`
	Reasons   []string `json:"reasons"`
	Better    string   `json:"better,omitempty"`
	Languages []string `json:"-"`
}

// ValidLanguage accepts the two- and three-letter codes used by language packs.
func ValidLanguage(code string) bool {
	if len(code) < 2 || len(code) > 3 {
		return false
	}
	for _, c := range code {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// Validate rejects invalid request values before they can influence scheduling.
func (o Options) Validate() error {
	if _, _, err := Usage(o.Use); err != nil {
		return err
	}
	if !slices.Contains([]string{"", "accurate", "small", "fast"}, o.Profile) || o.Max < 0 ||
		(o.Max > 0 && o.Max < time.Second/SampleRate) || len(o.Languages) > MaxLanguages || len(o.Vocabulary) > MaxVocabulary {
		return Fail(RequestInvalid)
	}
	for _, l := range o.Languages {
		if !ValidLanguage(l) {
			return Fail(RequestInvalid)
		}
	}
	for _, v := range o.Vocabulary {
		if !utf8.ValidString(v) || utf8.RuneCountInString(v) > MaxPhrase {
			return Fail(RequestInvalid)
		}
	}
	return nil
}

// Lookup resolves an exact pack without applying policy.
func (c Catalogue) Lookup(key Key) (Model, Variant, bool) {
	for _, m := range c.Models {
		if m.ID == key.Model {
			for _, v := range m.Variants {
				if key.Variant == v.ID {
					return m, v, true
				}
			}
		}
	}
	return Model{}, Variant{}, false
}

// Allows interprets an omitted list as unrestricted and an empty list as deny-all.
func (p Policy) Allows(m Model) bool {
	return (p.Models == nil || slices.Contains(p.Models, m.ID)) && (p.Engines == nil || slices.Contains(p.Engines, m.Engine))
}

func containsAll(have, want []string) bool {
	for _, s := range want {
		if !slices.Contains(have, s) {
			return false
		}
	}
	return true
}

type candidate struct {
	model     Model
	variant   Variant
	score     float64
	secondary float64
	reason    string
}

// DownloadBytes includes shared assets in the catalogue's transfer estimate.
func (m Model) DownloadBytes(v Variant) int64 {
	var total int64
	for _, files := range [][]File{m.SharedFiles, v.Files} {
		for _, file := range files {
			total += file.Bytes
		}
	}
	return total
}

func (c candidate) cost() int64 { return c.model.DownloadBytes(c.variant) }

func (c candidate) key() Key { return Key{c.model.ID, c.variant.ID} }

func (c candidate) measure(name string) (float64, bool) {
	if n, ok := c.variant.Evidence[name]; ok {
		return n, true
	}
	n, ok := c.model.Evidence[name].(float64)
	return n, ok
}

func (c *candidate) rank(o Options) {
	c.score = math.Inf(1)
	if o.Profile == "small" {
		c.score = float64(c.variant.MemoryMB)
		c.secondary = c.accuracy(o.Languages)
		c.reason = "Lowest estimated memory use."
		return
	}
	if o.Profile == "fast" {
		if speed, ok := c.measure("rtf"); ok {
			c.score = speed
			c.reason = "Lowest measured real-time factor."
			return
		}
		c.secondary = float64(c.variant.MemoryMB)
		c.reason = "No speed measurement. Prefer lower memory use."
		return
	}
	c.score = c.accuracy(o.Languages)
	if math.IsInf(c.score, 1) {
		c.reason = "No comparable accuracy measurement. Prefer the default variant."
	} else {
		c.reason = "Lowest mean FLEURS word error rate for measured languages."
	}
}

func (c candidate) accuracy(langs []string) float64 {
	if len(langs) == 0 {
		langs = c.variant.Languages
	}
	// Compare like benchmarks. Noise and long-form tests cover only some languages.
	var sum float64
	count := 0
	for _, lang := range langs {
		if wer, ok := c.measure("fleurs-" + lang); ok {
			sum += wer
			count++
		}
	}
	if count == 0 {
		return math.Inf(1)
	}
	return sum / float64(count)
}

func better(a, b candidate) bool {
	if a.score != b.score {
		return a.score < b.score
	}
	if a.secondary != b.secondary {
		return a.secondary < b.secondary
	}
	if a.variant.Default != b.variant.Default {
		return a.variant.Default
	}
	if a.variant.MemoryMB != b.variant.MemoryMB {
		return a.variant.MemoryMB < b.variant.MemoryMB
	}
	return len(a.variant.Languages) > len(b.variant.Languages)
}

func (o Options) matches(m Model, v Variant) bool {
	if o.Model != "" && o.Model != m.ID {
		return false
	}
	variant := o.Variant
	if variant == "" {
		variant = o.Models[m.ID].Variant
	}
	return variant == "" || variant == v.ID
}

func (o Options) compatible(m Model) bool {
	if !containsAll(m.Capabilities, o.Capabilities) {
		return false
	}
	for k, value := range o.Settings {
		spec, ok := m.Settings[k]
		if !ok || value < spec.Min || value > spec.Max {
			return false
		}
	}
	return true
}

// Plan ranks only eligible variants and never lets installation override a hard limit.
func Plan(o Options, cat Catalogue, installed map[Key]bool, machine Machine, policy Policy) (Selection, error) {
	if err := o.Validate(); err != nil {
		return Selection{}, err
	}
	cap := policy.Cap(machine.Memory).Max
	var all, first []candidate
	failure := ModelUnknown
	stage := 0
	advance := func(next int, code Code) {
		if next > stage {
			stage, failure = next, code
		}
	}
	for _, m := range cat.Models {
		if m.Kind == "detector" {
			continue
		}
		for _, v := range m.Variants {
			if !o.matches(m, v) {
				continue
			}
			advance(1, PolicyDenied)
			if !policy.Allows(m) {
				continue
			}
			advance(2, LanguageUnsupported)
			if len(o.Languages) > 0 && !slices.Contains(v.Languages, o.Languages[0]) {
				continue
			}
			advance(3, SettingInvalid)
			if !o.compatible(m) {
				continue
			}
			advance(4, MemoryLimit)
			if v.MemoryMB <= 0 || int64(v.MemoryMB) > cap {
				continue
			}
			item := candidate{model: m, variant: v}
			if containsAll(v.Languages, o.Languages) {
				all = append(all, item)
			} else {
				first = append(first, item)
			}
		}
	}
	var reasons []string
	if len(all) == 0 {
		if len(first) == 0 {
			return Selection{}, Fail(failure)
		}
		all = first
		o.Languages = o.Languages[:1]
		reasons = append(reasons, "No eligible variant supports the full set. Using the first language, "+o.Languages[0]+".")
	}
	for i := range all {
		all[i].rank(o)
	}
	return choose(all, o, installed, policy, reasons)
}

func choose(items []candidate, o Options, installed map[Key]bool, p Policy, reasons []string) (Selection, error) {
	best := items[0]
	smallest := best
	var local *candidate
	for i, item := range items {
		if item.cost() < smallest.cost() || item.cost() == smallest.cost() && better(item, smallest) {
			smallest = item
		}
		if better(item, best) {
			best = item
		}
		if installed[item.key()] && (local == nil || better(item, *local)) {
			local = &items[i]
		}
	}
	var offer string
	if local != nil && !installed[best.key()] {
		offer = best.model.ID + "/" + best.variant.ID
		best = *local
		reasons = append(reasons, "Using an installed pack. A higher-ranked pack is available.")
	} else if local == nil {
		if !p.Downloads {
			return Selection{}, Fail(ModelNotInstalled)
		}
		if smallest.key() != best.key() {
			offer = best.model.ID + "/" + best.variant.ID
		}
		best = smallest
		reasons = append(reasons, "Smallest eligible download for first use.")
	}
	if len(o.Vocabulary) > 0 && !slices.Contains(best.model.Capabilities, "vocabulary") {
		reasons = append(reasons, "Vocabulary ignored because this model does not support hints.")
	}
	device := o.Models[best.model.ID].Device
	if device == "" {
		device = "auto"
	}
	if offer == "" {
		reasons = append(reasons, best.reason)
	}
	if len(o.Languages) > 0 {
		reasons = append(reasons, "Supports "+strings.Join(o.Languages, ", ")+".")
	}
	return Selection{best.key(), device, reasons, offer, slices.Clone(o.Languages)}, nil
}

// Snapshot detaches the scheduling key and the worker input from mutable caller data.
func (o Options) Snapshot() Options {
	o.Languages = slices.Clone(o.Languages)
	o.Vocabulary = slices.Clone(o.Vocabulary)
	o.Capabilities = slices.Clone(o.Capabilities)
	o.Settings = maps.Clone(o.Settings)
	o.Models = maps.Clone(o.Models)
	for key, p := range o.Models {
		p.Settings = maps.Clone(p.Settings)
		o.Models[key] = p
	}
	return o
}
