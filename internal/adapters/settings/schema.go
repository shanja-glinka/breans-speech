package settings

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

type declaration struct {
	ports.Setting
	min, max int
	choices  []string
	request  bool
}

func field(name, kind string, value any, help string, request bool) declaration {
	return declaration{Setting: ports.Setting{Name: name, Type: kind, Value: value, Source: "default", Help: help}, request: request}
}

func choice(name, def, help string, request bool, values ...string) declaration {
	d := field(name, "enum", def, help, request)
	d.choices = values
	d.Range = strings.Join(values, " | ")
	return d
}

func integer(name string, def, min, max int, help string) declaration {
	d := field(name, "integer", def, help, false)
	d.min, d.max = min, max
	d.Range = fmt.Sprintf("%d..%d", min, max)
	return d
}

func declarations(cat domain.Catalogue) map[string]declaration {
	idle := field("idle_unload", "duration", domain.DefaultIdle.String(), "Unload an idle worker after this interval.", false)
	idle.Range = "0.." + domain.MaxIdle.String()
	seconds := field("max_seconds", "number", float64(0), "Lower the recording limit in seconds. Zero means no request limit by default.", true)
	seconds.Range = fmt.Sprintf("positive, up to %g effective", domain.Longest.Seconds())
	lang := field("language", "list", []string{}, "Use auto or an ordered list of language codes.", true)
	lang.Range = fmt.Sprintf("up to %d codes", domain.MaxLanguages)
	vocab := field("vocabulary", "list", []string{}, "Supply phrases as spelling hints.", true)
	vocab.Range = fmt.Sprintf("up to %d phrases of %d characters", domain.MaxVocabulary, domain.MaxPhrase)
	fields := []declaration{
		choice("profile", "accurate", "Rank eligible variants by this preference.", true, "accurate", "fast", "small"),
		choice("use", "recording", "Select a trusted duration and priority.", true, "recording", "dictation", "voice_message"),
		lang, vocab, idle, seconds,
		field("ffmpeg_path", "string", "ffmpeg", "Set the ffmpeg executable for compressed audio.", false),
		integer("memory_cap_mb", domain.DefaultMemoryMB, 1, domain.MaxMemoryMB, "Limit private worker memory in MiB."),
		integer("workers", 1, 1, domain.MaxWorkers, "Number of parallel recognition processes. Memory limits apply to each."),
		integer("queue_length", domain.DefaultQueue, 1, domain.MaxQueue, "Bound the number of waiting jobs."),
		field("model", "string", "", "Restrict selection to one model ID.", true),
		field("variant", "string", "", "Restrict selection to one variant ID.", true),
	}
	out := make(map[string]declaration)
	for _, d := range fields {
		out[d.Name] = d
	}
	for _, m := range cat.Models {
		prefix := "model." + m.ID + "."
		variants := []string{""}
		for _, v := range m.Variants {
			variants = append(variants, v.ID)
		}
		d := choice(prefix+"variant", "", "Pin a variant for this model.", true, variants...)
		d.Range = "automatic" + d.Range
		out[d.Name] = d
		d = choice(prefix+"device", "auto", "Choose the worker device.", true, "auto", "cpu", "metal", "vulkan")
		out[d.Name] = d
		for key, spec := range m.Settings {
			d = integer(prefix+key, spec.Default, spec.Min, spec.Max, spec.Help)
			d.Type = spec.Type
			d.Source = "catalogue"
			d.request = true
			out[d.Name] = d
		}
	}
	return out
}

func stringsOf(value any, raw bool) ([]string, bool) {
	switch x := value.(type) {
	case []string:
		return x, true
	case []any:
		result := make([]string, 0, len(x))
		for _, item := range x {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			result = append(result, s)
		}
		return result, true
	case string:
		if raw {
			return strings.Split(x, ","), true
		}
		return []string{x}, true
	}
	return nil, false
}

func (d declaration) parse(value any, raw bool) (any, bool) {
	str, isString := value.(string)
	switch d.Type {
	case "enum":
		return str, isString && slices.Contains(d.choices, str)
	case "string":
		return str, isString && str != ""
	case "list":
		if d.Name == "language" && str == "auto" {
			return []string{}, true
		}
		return stringsOf(value, raw)
	case "integer":
		if n, ok := value.(int64); ok {
			return int(n), int(n) >= d.min && int(n) <= d.max
		}
		n, err := strconv.Atoi(str)
		return n, raw && err == nil && n >= d.min && n <= d.max
	case "number":
		if !raw && isString {
			return nil, false
		}
		n, err := strconv.ParseFloat(fmt.Sprint(value), 64)
		return n, err == nil && !math.IsInf(n, 0) && n >= 1.0/domain.SampleRate
	case "duration":
		v, err := time.ParseDuration(str)
		return str, err == nil && v >= 0 && v <= domain.MaxIdle
	}
	return nil, false
}

// Declarations returns the documented defaults before instance-specific overrides.
func Declarations(cat domain.Catalogue) []ports.Setting {
	fields := declarations(cat)
	out := make([]ports.Setting, 0, len(fields))
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		out = append(out, fields[name].Setting)
	}
	return out
}
