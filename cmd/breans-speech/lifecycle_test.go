package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/client"
	"github.com/shanja-glinka/breans-speech/internal/adapters/cli"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func expectCode(t *testing.T, err error, want domain.Code) {
	t.Helper()
	var e *client.Error
	if !errors.As(err, &e) || e.Code != string(want) {
		t.Fatalf("want %s, got %v", want, err)
	}
}

func TestStartupProblems(t *testing.T) {
	home := serviceHome(t)
	o := client.Options{Home: home, Executable: os.Args[0]}
	if err := os.Chmod(home, 0750); err != nil {
		t.Fatal(err)
	}
	_, err := client.Connect(t.Context(), o)
	expectCode(t, err, domain.HomeUnsafe)
	if err = os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"settings.toml", "policy.toml"} {
		path := filepath.Join(home, name)
		if err = os.WriteFile(path, []byte("unknown = true"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err = client.Connect(t.Context(), o)
		expectCode(t, err, domain.SettingInvalid)
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	// A failure with the same exit status as other service errors must retain its code.
	if err = os.Mkdir(filepath.Join(home, "results"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(filepath.Join(home, "results"), 0755); err != nil {
		t.Fatal(err)
	}
	_, err = client.Connect(t.Context(), o)
	expectCode(t, err, domain.PolicyDenied)
}

func TestConfigurationRestart(t *testing.T) {
	home := serviceHome(t)
	o := client.Options{Home: home, Executable: os.Args[0], Version: "0.2.0-rc.1", Env: []string{"SPEECH_RELEASE=0.2.0-rc.1"}}
	connect(t, o)
	check := func(name, want string) {
		t.Helper()
		old := pid(t, home)
		c := connect(t, o)
		if pid(t, home) == old {
			t.Fatal("stale service")
		}
		settings, err := c.Settings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range settings {
			if s.Name == name && s.Value == want {
				return
			}
		}
		t.Fatalf("missing %s = %s", name, want)
	}
	path := filepath.Join(home, "settings.toml")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, `profile="fast"`)
	check("profile", "fast")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	write(path, `profile="small"`)
	if err = os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	check("profile", "small")
	policy := filepath.Join(home, "policy.toml")
	stamp := time.Unix(100, 0)
	if err = os.Chtimes(policy, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	check("profile", "small")
	write(policy, "max_seconds=2")
	if err = os.Chtimes(policy, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	old := pid(t, home)
	c := connect(t, o)
	s, err := c.Status(t.Context())
	if err != nil || s.Limits["recording"].MaxSeconds != 2 || pid(t, home) == old {
		t.Fatal("policy change missed", err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check("profile", "accurate")
	write(policy, "bogus=true")
	_, err = client.Connect(t.Context(), o)
	expectCode(t, err, domain.SettingInvalid)
	if running(home) {
		t.Fatal("invalid policy left stale service running")
	}
}

func TestStopAndConfirm(t *testing.T) {
	home := serviceHome(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	o := client.Options{Home: home, Executable: os.Args[0]}
	c := connect(t, o)
	data, err := os.ReadFile(testWave(t, home))
	if err != nil {
		t.Fatal(err)
	}
	j, err := c.Transcribe(ctx, bytes.NewReader(data), client.Request{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- client.Stop(ctx, home) }()
	for {
		s, e := c.Status(ctx)
		if e != nil || s.PendingResults != 1 {
			t.Fatal("missing pending result", e)
		}
		if s.Draining {
			if s.Ready {
				t.Fatal("ready during drain")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("stop returned before confirmation")
	default:
	}
	_, err = c.Submit(ctx, bytes.NewReader(data), client.Request{})
	expectCode(t, err, domain.ServiceUnavailable)
	reader := connect(t, o)
	if _, err = reader.Job(ctx, j.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err = reader.Confirm(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil || running(home) {
		t.Fatal("stop failed", err)
	}
	var out, diag bytes.Buffer
	code := cli.Run(ctx, []string{"stop", "--json"}, &out, &diag, commands(home, os.Args[0], fixtureCatalogue()))
	if code != 0 || !strings.Contains(out.String(), `"stopped":true`) || running(home) {
		t.Fatal("stop restarted service", code)
	}
}
