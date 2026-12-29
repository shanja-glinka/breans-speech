package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/adapters/cli"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

func testWave(t *testing.T, dir string) string {
	t.Helper()
	n := 31 * domain.SampleRate
	b := make([]byte, 44+2*n)
	copy(b, "RIFF")
	le := binary.LittleEndian
	le.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], 1)
	le.PutUint32(b[24:], domain.SampleRate)
	le.PutUint32(b[28:], 2*domain.SampleRate)
	le.PutUint16(b[32:], 2)
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(n*2))
	for i := 44; i < len(b); i += 4 {
		le.PutUint16(b[i:], 1000)
	}
	file := filepath.Join(dir, "recording.wav")
	if err := os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestStandalone(t *testing.T) {
	home := t.TempDir()
	exe := filepath.Join(home, "fakeworker")
	cmd := exec.Command("go", "build", "-o", exe, "../../testdata/fakeworker")
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fake worker build: %s %v", data, err)
	}
	t.Setenv("BREANS_SPEECH_ENGINE_TRANSCRIBE_CPP", exe)
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("policy.toml", []byte("allow_engine_override = true\nmemory_cap_mb = 512\n"))
	// Seed a pinned test object so all publication, resolution and removal
	// paths run without network access or any real model weights.
	data := []byte("fixture")
	digest := sha256.Sum256(data)
	pin := domain.File{Asset: "model", Bytes: int64(len(data)), SHA256: hex.EncodeToString(digest[:])}
	if err := os.Mkdir(filepath.Join(home, "packs"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join("packs", pin.SHA256), data)
	variant := domain.Variant{ID: "test", Languages: []string{"ru", "en"}, MemoryMB: 128, Files: []domain.File{pin}}
	cat := domain.Catalogue{Models: []domain.Model{{ID: "fixture", Engine: "transcribe-cpp", Variants: []domain.Variant{variant}}}}
	setup := func(req map[string]string) (ports.Instance, error) { return openInstance(home, cat, req) }
	call := func(args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		code := cli.Run(t.Context(), append(args, "--json"), version, &out, &diag, setup)
		if code != 0 || diag.Len() != 0 || !json.Valid(out.Bytes()) {
			t.Fatalf("%s failed, exit %d: %s", args[0], code, diag.String())
		}
		return out.Bytes()
	}
	call("models", "install", "fixture")
	call("models", "list")
	call("settings", "explain")
	call("version")
	if !bytes.Contains(call("doctor"), []byte(`"ready":true`)) {
		t.Fatal("installed model unavailable")
	}
	path := testWave(t, home)
	for _, file := range append([]string{path}, filepath.SplitList(os.Getenv("BREANS_TEST_RECORDINGS"))...) {
		var result domain.Transcript
		if err := json.Unmarshal(call("transcribe", file), &result); err != nil {
			t.Fatal(err)
		}
		if !result.Speech || result.Truncated || result.DurationSeconds == nil || result.ProcessedSeconds <= 0 || len(result.Models) != 1 || len(result.Segments) == 0 {
			t.Fatal("bad coverage")
		}
		if file == path && (result.ProcessedSeconds != 31 || len(result.Segments) != 2) {
			t.Fatal("long recording was not reassembled")
		}
		t.Logf("processed %.3f seconds in %d windows", result.ProcessedSeconds, len(result.Segments))
		if err := json.Unmarshal(call("transcribe", file, "--max-seconds", "1.25", "--language", "ru"), &result); err != nil {
			t.Fatal(err)
		}
		if !result.Truncated || result.ProcessedSeconds != 1.25 || result.Language != "ru" || result.Limit.Source != "request" {
			t.Fatal("request limit missing")
		}
	}
	entries, err := os.ReadDir(filepath.Join(home, "results"))
	if err != nil || len(entries) != 0 {
		t.Fatal("confirmed text retained")
	}
	call("models", "remove", "fixture")
	if !bytes.Contains(call("doctor"), []byte(`"ready":false`)) {
		t.Fatal("model survived removal")
	}
}

func TestRejectPipe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BREANS_SPEECH_HOME", home)
	path := filepath.Join(home, "pipe")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- cli.Run(t.Context(), []string{"transcribe", path}, "dev", &out, &diag, start) }()
	select {
	case code := <-done:
		if code != 3 {
			t.Fatal("expected audio_unreadable", code)
		}
	case <-time.After(2 * time.Second):
		f, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
		if err == nil {
			f.Close()
		}
		t.Fatal("blocked on FIFO open")
	}
}
