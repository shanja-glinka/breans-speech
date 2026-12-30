package settings

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func put(t *testing.T, home, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, name+".toml"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLayers(t *testing.T) {
	c, err := catalogue.Load()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	def, err := Load(home, c, nil)
	if err != nil || def.WorkerCount != 1 || def.App.Policy.AllowOverride || def.Options.Models["tinyasr"].Settings["beam"] != 4 {
		t.Fatal("incorrect defaults", err)
	}
	put(t, home, "settings", `profile = "fast"
language = ["ru", "en"]
workers = 3
memory_cap_mb = 800
idle_unload = "2m"
vocabulary = ["first", "second"]
[model."tinyasr"]
beam = 6
[model."gigaam-v4-ru-en"]
variant = "q4"
device = "cpu"`)
	put(t, home, "policy", `memory_cap_mb = 500
max_seconds = 42
allowed_models = ["tinyasr"]
allow_downloads = false`)
	t.Setenv("BREANS_SPEECH_PROFILE", "small")
	t.Setenv("BREANS_SPEECH_MODEL_TINYASR_BEAM", "5")
	t.Setenv("BREANS_SPEECH_MEMORY_CAP_MB", "900")
	got, err := Load(home, c, map[string]string{"profile": "accurate", "max_seconds": "2.25"})
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkerCount != 3 || got.Options.Profile != "accurate" || got.Idle != 2*time.Minute || got.Options.Max != 2250*time.Millisecond || got.App.Machine.Memory.Max != 500 || got.App.Policy.Downloads ||
		got.Options.Models["tinyasr"].Settings["beam"] != 5 || got.Options.Models["gigaam-v4-ru-en"].Variant != "q4" || len(got.Options.Languages) != 2 {
		t.Fatal("layers not applied")
	}
	expected := map[string]string{"max_seconds": "request", "profile": "request", "model.tinyasr.beam": "environment", "language": "file", "queue_length": "default", "memory_cap_mb": "policy"}
	for _, v := range got.Settings {
		if source, ok := expected[v.Name]; ok {
			if source != v.Source || v.Help == "" || v.Type == "" {
				t.Errorf("%s layer %s", v.Name, v.Source)
			}
			delete(expected, v.Name)
		}
	}
	if len(expected) != 0 {
		t.Fatal("missing explanations", expected)
	}
	limited, err := Load(home, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range limited.Settings {
		if item.Name == "max_seconds" && (item.Value != float64(42) || item.Source != "policy") {
			t.Fatal("missing policy ceiling")
		}
	}
	for k, v := range map[string]string{"memory_cap_mb": "2000", "model.tinyasr.beam": "9", "allow_engine_override": "true", "max_seconds": "NaN", "unknown": "on"} {
		if _, err := Load(home, c, map[string]string{k: v}); domain.CodeOf(err) != domain.SettingInvalid {
			t.Errorf("accepted %s", k)
		}
	}
}

func TestInvalidFiles(t *testing.T) {
	c, err := catalogue.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, data string }{
		{"settings", "workers=0"}, {"settings", "workers=33"}, {"settings", "typo=4"}, {"settings", "queue_length=-1"}, {"settings", "queue_length='1'"}, {"settings", "profile='unknown'"},
		{"policy", "allow_override=true"}, {"policy", "max_seconds=-1"}, {"policy", "[malformed"},
	} {
		home := t.TempDir()
		put(t, home, test.name, test.data)
		if _, err := Load(home, c, nil); domain.CodeOf(err) != domain.SettingInvalid {
			t.Errorf("accepted %s", test.data)
		}
	}
}

func TestDecoderPath(t *testing.T) {
	home := t.TempDir()
	put(t, home, "settings", `ffmpeg_path = "/file"`)
	c := domain.Catalogue{}
	cfg, err := Load(home, c, nil)
	if err != nil || cfg.FFmpeg != "/file" {
		t.Fatal("file path missing", err)
	}
	t.Setenv("BREANS_SPEECH_FFMPEG_PATH", "/env")
	cfg, err = Load(home, c, nil)
	if err != nil || cfg.FFmpeg != "/env" {
		t.Fatal("environment lost", err)
	}
	if _, err := Load(home, c, map[string]string{"ffmpeg_path": "/request"}); domain.CodeOf(err) != domain.SettingInvalid {
		t.Fatal("request selected an executable")
	}
}
