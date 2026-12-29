package settings

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

// Effective separates instance configuration from per-transcription options.
type Effective struct {
	App      app.Config
	Idle     time.Duration
	Options  domain.Options
	Settings []ports.Setting
}

// Home locates the instance without taking a directory from a request.
func Home() (string, error) {
	if home := os.Getenv("BREANS_SPEECH_HOME"); home != "" {
		if !filepath.IsAbs(home) {
			return "", domain.Fail(domain.SettingInvalid)
		}
		return home, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", domain.Fail(domain.SettingInvalid)
	}
	return filepath.Join(dir, "breans-speech"), nil
}

func read(path string, dst any) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > domain.ConfigBytes {
		return domain.Fail(domain.SettingInvalid)
	}
	metadata, err := toml.DecodeFile(path, dst)
	// Nested map entries are checked against the catalogue by schema.file.
	_, dynamic := dst.(*map[string]any)
	if err != nil || !dynamic && len(metadata.Undecoded()) > 0 {
		return domain.Fail(domain.SettingInvalid)
	}
	return nil
}

func policy(home string) (domain.Policy, error) {
	// Start closed for overrides even when no operator file exists.
	p := struct {
		Models    []string `toml:"allowed_models"`
		Engines   []string `toml:"allowed_engines"`
		Memory    int      `toml:"memory_cap_mb"`
		Seconds   int      `toml:"max_seconds"`
		Disk      int64    `toml:"disk_bytes"`
		Downloads bool     `toml:"allow_downloads"`
		Override  bool     `toml:"allow_engine_override"`
	}{Downloads: true}
	if err := read(filepath.Join(home, "policy.toml"), &p); err != nil {
		return domain.Policy{}, err
	}
	if p.Memory < 0 || p.Memory > domain.MaxMemoryMB || p.Seconds < 0 || p.Seconds > int(domain.Longest.Seconds()) || p.Disk < 0 {
		return domain.Policy{}, domain.Fail(domain.SettingInvalid)
	}
	return domain.Policy{Models: p.Models, Engines: p.Engines, MemoryMB: p.Memory, MaxSeconds: p.Seconds, DiskBytes: p.Disk, Downloads: p.Downloads, AllowOverride: p.Override}, nil
}

type schema map[string]declaration

func (s schema) apply(name string, value any, source string) error {
	d, ok := s[name]
	if !ok || source == "request" && !d.request {
		return domain.Fail(domain.SettingInvalid)
	}
	parsed, ok := d.parse(value, source != "file")
	if !ok {
		return domain.Fail(domain.SettingInvalid)
	}
	d.Value, d.Source = parsed, source
	s[name] = d
	return nil
}

func (s schema) file(prefix string, data map[string]any) error {
	for key, value := range data {
		name := prefix + key
		if nested, ok := value.(map[string]any); ok {
			if len(nested) == 0 {
				return domain.Fail(domain.SettingInvalid)
			}
			if err := s.file(name+".", nested); err != nil {
				return err
			}
		} else if err := s.apply(name, value, "file"); err != nil {
			return err
		}
	}
	return nil
}

func (s schema) environment() error {
	prefix := "BREANS_SPEECH_"
	names := make(map[string]string)
	for key := range s {
		suffix := strings.NewReplacer(".", "_", "-", "_").Replace(strings.ToUpper(key))
		names[prefix+suffix] = key
	}
	for _, pair := range os.Environ() {
		name, value, _ := strings.Cut(pair, "=")
		if !strings.HasPrefix(name, prefix) || name == prefix+"HOME" || strings.HasPrefix(name, prefix+"ENGINE_") {
			continue
		}
		if err := s.apply(names[name], value, "environment"); err != nil {
			return err
		}
	}
	return nil
}

// Load merges the layers independently of map order. Policy is never a layer.
func Load(home string, cat domain.Catalogue, request map[string]string) (Effective, error) {
	p, err := policy(home)
	if err != nil {
		return Effective{}, err
	}
	s := schema(declarations(cat))
	var file map[string]any
	if err = read(filepath.Join(home, "settings.toml"), &file); err != nil {
		return Effective{}, err
	}
	if err = s.file("", file); err != nil {
		return Effective{}, err
	}
	if err = s.environment(); err != nil {
		return Effective{}, err
	}
	for key, value := range request {
		if err = s.apply(key, value, "request"); err != nil {
			return Effective{}, err
		}
	}
	return s.resolve(cat, p)
}

func (s schema) resolve(cat domain.Catalogue, p domain.Policy) (Effective, error) {
	limit := func(name string) domain.Limit {
		return domain.Limit{Max: int64(s[name].Value.(int)), Source: s[name].Source}
	}
	memory := p.Cap(limit("memory_cap_mb"))
	d := s["memory_cap_mb"]
	d.Value, d.Source = int(memory.Max), memory.Source
	s[d.Name] = d
	idle, _ := time.ParseDuration(s["idle_unload"].Value.(string))
	str := func(name string) string { return s[name].Value.(string) }
	o := domain.Options{Use: str("use"), Profile: str("profile"), Model: str("model"), Variant: str("variant"),
		Languages: s["language"].Value.([]string), Vocabulary: s["vocabulary"].Value.([]string),
		Models: map[string]domain.Preferences{}}
	seconds := s["max_seconds"].Value.(float64)
	o.Max = time.Duration(min(seconds, domain.Longest.Seconds()) * float64(time.Second))
	for _, m := range cat.Models {
		prefix := "model." + m.ID + "."
		prefs := domain.Preferences{Variant: str(prefix + "variant"), Device: str(prefix + "device"), Settings: map[string]int{}}
		for k := range m.Settings {
			prefs.Settings[k] = s[prefix+k].Value.(int)
		}
		o.Models[m.ID] = prefs
	}
	if err := o.Validate(); err != nil {
		return Effective{}, domain.Fail(domain.SettingInvalid)
	}
	// Explain the effective duration even when no explicit request value exists.
	_, profile, _ := domain.Usage(o.Use)
	bound := profile.Effective(p, o.Max)
	duration := s["max_seconds"]
	duration.Value = bound.Max.Seconds()
	if bound.Source != "request" {
		duration.Source = bound.Source
	}
	s["max_seconds"] = duration
	result := Effective{App: app.Config{Catalogue: cat, Policy: p, Machine: domain.Machine{Memory: memory}, QueueLimit: limit("queue_length")}, Idle: idle, Options: o}
	for _, name := range slices.Sorted(maps.Keys(s)) {
		result.Settings = append(result.Settings, s[name].Setting)
	}
	return result, nil
}
