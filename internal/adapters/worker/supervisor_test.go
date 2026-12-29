package worker

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type fixture struct {
	exe    string
	starts int
}

func (f *fixture) WithAssets(_ context.Context, _ domain.Key, use func(domain.Assets) error) error {
	f.starts++
	return use(domain.Assets{Executable: f.exe})
}

func TestSupervisor(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "fakeworker")
	cmd := exec.Command("go", "build", "-o", exe, "../../../testdata/fakeworker")
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake worker: %v %s", err, data)
	}
	worker := func(t *testing.T, mode string) *fixture {
		t.Helper()
		alias := filepath.Join(t.TempDir(), "fakeworker."+mode)
		if err := os.Link(exe, alias); err != nil {
			t.Fatal(err)
		}
		return &fixture{exe: alias}
	}
	run := domain.Run{Engine: "transcribe-cpp", Device: "cpu", MemoryMB: 128}
	piece := domain.Piece{Samples: domain.SampleRate, Languages: []string{"ru"}, Vocabulary: []string{"test"}}
	once := func(_ int, recognize domain.Recognize) error {
		input := piece
		input.PCM = bytes.NewReader(make([]byte, 2*input.Samples))
		_, err := recognize(input)
		return err
	}
	t.Run("reuse and unload", func(t *testing.T) {
		f := worker(t, "novocab")
		s := New(f, time.Second)
		defer s.Close()
		twice := func(window int, recognize domain.Recognize) error {
			if window != 30 {
				t.Fatal("wrong window")
			}
			for range 2 {
				var progress float64
				input := piece
				input.PCM = bytes.NewReader(make([]byte, 2*input.Samples))
				input.Progress = func(seconds float64) { progress = seconds }
				result, err := recognize(input)
				if err != nil {
					return err
				}
				if result.Language != "ru" || !result.Speech || len(result.Segments) != 1 || result.Segments[0].End != 1 || progress != 1 {
					t.Fatal("wrong recognition")
				}
			}
			return nil
		}
		for range 2 {
			if err := s.Run(t.Context(), run, twice); err != nil {
				t.Fatal(err)
			}
		}
		if f.starts != 1 {
			t.Fatal("reloaded too early")
		}
		s.mu.Lock()
		p := s.current
		s.mu.Unlock()
		if p == nil {
			t.Fatal("worker unloaded too early")
		}
		select {
		case <-p.stopped:
		case <-time.After(3 * time.Second):
			t.Fatal("worker survived idle period")
		}
		if err := s.Run(t.Context(), run, once); err != nil || f.starts != 2 {
			t.Fatalf("restart: %v", err)
		}
		batch := run
		batch.Class = domain.Batch
		if err := s.Run(t.Context(), batch, once); err != nil || f.starts != 3 {
			t.Fatalf("batch launch: %v", err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.current == nil {
			t.Fatal("missing batch worker")
		}
		cmd := s.current.cmd
		i := slices.Index(cmd.Args, "--threads")
		if i < 0 || i+1 >= len(cmd.Args) || cmd.Args[i+1] != "1" {
			t.Fatal("missing batch thread limit")
		}
		if cmd.Env == nil || len(cmd.Env) != 0 {
			t.Fatal("worker inherits parent environment")
		}
	})
	t.Run("window deadline survives progress", func(t *testing.T) {
		s := New(worker(t, "progress"), time.Minute)
		defer s.Close()
		if s.budgets.Window(domain.SampleRate) != domain.WorkerResponseTimeout+6*time.Second {
			t.Fatal("unexpected window budget")
		}
		s.budgets.Response = 250 * time.Millisecond
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		var reports int
		err := s.Run(ctx, run, func(_ int, recognize domain.Recognize) error {
			_, err := recognize(domain.Piece{Samples: 1, PCM: bytes.NewReader([]byte{1, 0}), Progress: func(float64) { reports++ }})
			return err
		})
		if domain.CodeOf(err) != domain.EngineFailed || reports < 2 {
			t.Fatalf("window deadline after %d reports: %v", reports, err)
		}
	})
	for _, mode := range []string{"slow", "loading"} {
		t.Run("deadline "+mode, func(t *testing.T) {
			s := New(worker(t, mode), time.Minute)
			defer s.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer cancel()
			if err := s.Run(ctx, run, once); domain.CodeOf(err) != domain.Cancelled || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("deadline: %v", err)
			}
		})
	}
	for _, mode := range []string{"loading", "slow"} {
		t.Run("supervisor budget "+mode, func(t *testing.T) {
			s := New(worker(t, mode), 0)
			defer s.Close()
			if mode == "loading" {
				s.budgets.Load = 200 * time.Millisecond
			} else {
				s.budgets.Response = 200 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := s.Run(ctx, run, once); domain.CodeOf(err) != domain.EngineFailed || ctx.Err() != nil || s.current != nil {
				t.Fatalf("supervisor timeout: %v", err)
			}
		})
	}
	t.Run("settings", func(t *testing.T) {
		s := New(worker(t, "verify.tinyasr"), time.Minute)
		defer s.Close()
		tiny := run
		tiny.Engine = "tinyasr"
		tiny.Capabilities = []string{"vocabulary"}
		tiny.Settings = map[string]int{"beam": 4}
		if err := s.Run(t.Context(), tiny, once); err != nil {
			t.Fatal(err)
		}
		tiny.Settings["unknown"] = 1
		if err := s.Run(t.Context(), tiny, once); domain.CodeOf(err) != domain.SettingInvalid {
			t.Fatalf("setting: %v", err)
		}
	})
	t.Run("callback failure", func(t *testing.T) {
		s := New(worker(t, ""), 0)
		defer s.Close()
		want := errors.New("callback")
		if err := s.Run(t.Context(), run, func(int, domain.Recognize) error { return want }); err != want {
			t.Fatal("lost callback error")
		}
	})
	for mode, want := range map[string]domain.Code{
		"slow": domain.Cancelled, "blocked": domain.Cancelled, "version": domain.EngineFailed,
		"garbage": domain.EngineFailed, "output": domain.EngineFailed, "stderr": domain.EngineFailed,
		"crash": domain.EngineFailed, "memory": domain.MemoryLimit, "wrongid": domain.EngineFailed,
		"exit99": domain.MemoryLimit, "badmodel": domain.ModelInvalid, "error": domain.LanguageUnsupported,
		"noid": domain.LanguageUnsupported, "wrongerrorid": domain.EngineFailed,
	} {
		t.Run(mode, func(t *testing.T) {
			s := New(worker(t, mode), time.Minute)
			defer s.Close()
			attempt := run
			if mode == "memory" {
				attempt.MemoryMB = 32
				s.budgets.Sample = 50 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			invoke := once
			if want == domain.Cancelled {
				invoke = func(window int, recognize domain.Recognize) error {
					time.AfterFunc(50*time.Millisecond, cancel)
					_, err := recognize(domain.Piece{Samples: window * domain.SampleRate, PCM: bytes.NewReader(make([]byte, 2*window*domain.SampleRate))})
					return err
				}
			}
			err := s.Run(ctx, attempt, invoke)
			var safe *domain.Error
			if !errors.As(err, &safe) || safe.Code != want || *safe != *domain.Fail(want) {
				t.Fatalf("expected safe %s error, got %v", want, err)
			}
			if s.current != nil {
				t.Fatal("failed worker retained")
			}
		})
	}
}
