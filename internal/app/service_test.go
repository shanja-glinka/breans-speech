package app_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/catalogue"
	"github.com/shanja-glinka/breans-speech/internal/adapters/results"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type fakePCM struct{ *bytes.Reader }

func (fakePCM) Close() error { return nil }

type fake struct {
	installed map[domain.Key]bool
	run       func(context.Context, domain.Run, func(int, domain.Recognize) error) error
	decoded   atomic.Int32
	installs  atomic.Int32
	silent    bool
}

func (f *fake) Decode(ctx context.Context, file *os.File, l domain.DurationLimit) (domain.Recording, error) {
	f.decoded.Add(1)
	return domain.Recording{PCM: fakePCM{bytes.NewReader(make([]byte, 4*domain.SampleRate))}, Signal: !f.silent, Samples: min(l.Samples(), domain.SampleRate*2), Truncated: l.Samples() < 2*domain.SampleRate}, nil
}

func (f *fake) UpgradeFailure(domain.Key) (time.Time, error)           { return time.Time{}, nil }
func (f *fake) RecordUpgradeFailure(domain.Key, time.Time) error       { return nil }
func (f *fake) Check(context.Context) error                            { return nil }
func (f *fake) Installed(context.Context) (map[domain.Key]bool, error) { return f.installed, nil }
func (f *fake) Install(context.Context, domain.Key) error              { f.installs.Add(1); return nil }
func (f *fake) Remove(context.Context, domain.Key) error               { return nil }
func (f *fake) Run(ctx context.Context, r domain.Run, fn func(int, domain.Recognize) error) error {
	if r.Key.Model == "language-detector" {
		return domain.Fail(domain.EngineFailed)
	}
	return f.run(ctx, r, fn)
}

func service(t *testing.T, f *fake, capacity int64, now func() time.Time, extra ...app.Worker) *app.Service {
	t.Helper()
	c, err := catalogue.Load()
	if err != nil {
		t.Fatal(err)
	}
	storage, err := results.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := app.New(app.Config{Catalogue: c, Policy: domain.Policy{Downloads: true, MemoryMB: 600},
		Machine: domain.Machine{Memory: domain.Limit{Max: 1024}}, QueueLimit: domain.Limit{Max: capacity}, Now: now,
		Decoder: f, Packs: f, Workers: append([]app.Worker{f}, extra...), Results: storage})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc
}

func input(t *testing.T, contents string) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func submit(t *testing.T, s *app.Service, data string, o domain.Options) string {
	t.Helper()
	id, err := s.Transcribe(t.Context(), input(t, data), o)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func wait(t *testing.T, s *app.Service, id string) domain.Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	j, err := s.Wait(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestQueue(t *testing.T) {
	start := make(chan domain.Class, 4)
	release := make(chan struct{})
	f := &fake{run: func(ctx context.Context, r domain.Run, fn func(int, domain.Recognize) error) error {
		start <- r.Class
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
		}
		return fn(30, func(p domain.Piece) (domain.Recognition, error) { return domain.Recognition{}, nil })
	}}
	s := service(t, f, 3, nil)
	a := submit(t, s, "one", domain.Options{})
	if <-start != domain.Batch {
		t.Fatal("wrong class")
	}
	b := submit(t, s, "one", domain.Options{})
	other := submit(t, s, "one", domain.Options{Profile: "fast"})
	message := submit(t, s, "message", domain.Options{Use: "voice_message"})
	urgent := submit(t, s, "dictation", domain.Options{Use: "dictation"})
	if _, err := s.Transcribe(t.Context(), input(t, "overflow"), domain.Options{}); domain.CodeOf(err) != domain.QueueFull {
		t.Fatal("queue admitted excess work")
	}
	c := submit(t, s, "one", domain.Options{})
	if a == b || b == c || a == c {
		t.Fatal("subscriptions share an ID")
	}
	if j, err := s.Job(other); err != nil || j.Position != 3 {
		t.Fatal("wrong position", j, err)
	}
	if err := s.Leave(a); err != nil {
		t.Fatal(err)
	}
	if j, err := s.Job(b); err != nil || j.State != domain.Running {
		t.Fatal("leave cancelled the shared job", err)
	}
	close(release)
	for _, id := range []string{b, c, urgent, message, other} {
		if j := wait(t, s, id); j.State != domain.Succeeded || j.Transcript.Reason != "no_speech" {
			t.Fatal("bad result", j.State)
		}
		if err := s.Confirm(id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Job(id); domain.CodeOf(err) != domain.JobNotFound {
			t.Fatal("confirmation retained result")
		}
	}
	if f.decoded.Load() != 4 || <-start != domain.Interactive || <-start != domain.Message || <-start != domain.Batch {
		t.Fatal("single flight or priority violated")
	}
}

func TestLastCancellationStopsWorker(t *testing.T) {
	running, stopped := make(chan struct{}), make(chan struct{})
	f := &fake{run: func(ctx context.Context, _ domain.Run, _ func(int, domain.Recognize) error) error {
		close(running)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}}
	s := service(t, f, 1, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := s.Transcribe(ctx, input(t, "a"), domain.Options{}); err != nil {
		t.Fatal(err)
	}
	<-running
	pending := submit(t, s, "b", domain.Options{})
	if err := s.Leave(pending); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("worker survived cancellation")
	}
	if f.decoded.Load() != 1 {
		t.Fatal("cancelled pending job ran")
	}
}

func TestRetryAndLanguageLock(t *testing.T) {
	for _, failTwice := range []bool{false, true} {
		var runs []domain.Run
		var languages [][]string
		f := &fake{run: func(ctx context.Context, r domain.Run, fn func(int, domain.Recognize) error) error {
			runs = append(runs, r)
			if len(runs) == 1 || failTwice {
				return domain.Fail(domain.MemoryLimit)
			}
			return fn(1, func(p domain.Piece) (domain.Recognition, error) {
				languages = append(languages, p.Languages)
				p.Progress(0.5)
				return domain.Recognition{Speech: true, Language: "en", Segments: []domain.Segment{{End: 1, Text: "word"}}}, nil
			})
		}}
		f.installed = map[domain.Key]bool{{Model: "gigaam-v4-ru-en", Variant: "q8"}: true, {Model: "gigaam-v4-ru-en", Variant: "q4"}: true}
		s := service(t, f, 1, nil)
		j := wait(t, s, submit(t, s, "a", domain.Options{Languages: []string{"ru", "en"}}))
		if len(runs) != 2 || runs[0].Key.Variant != "q8" || runs[1].Key.Variant != "q4" || runs[0].MemoryMB != 600 || runs[1].MemoryMB != 600 {
			t.Fatal("retry did not get lighter")
		}
		if failTwice {
			if j.State != domain.Failed || j.Error.Code != domain.MemoryLimit {
				t.Fatal("second failure hidden")
			}
			continue
		}
		if j.State != domain.Succeeded || len(j.Transcript.Models) != 2 || j.Transcript.Text != "word word" || j.Transcript.Segments[1].Start != 1 {
			t.Fatal("bad assembly")
		}
		if len(languages) != 2 || !slices.Equal(languages[1], []string{"en"}) {
			t.Fatal("language lock missing")
		}
	}
}

func TestSilentCoverageAndExpiry(t *testing.T) {
	var seconds atomic.Int64
	now := func() time.Time { return time.Unix(seconds.Load(), 0) }
	f := &fake{silent: true}
	s := service(t, f, 1, now)
	id := submit(t, s, "silence", domain.Options{Max: time.Second})
	j := wait(t, s, id)
	if j.State != domain.Succeeded || j.Transcript.Reason != "no_speech" || !j.Transcript.Truncated || j.Transcript.ProcessedSeconds != 1 || f.installs.Load() != 0 {
		t.Fatal("silence bypass failed")
	}
	seconds.Store(int64(domain.Retention.Seconds()))
	if _, err := s.Job(id); domain.CodeOf(err) != domain.JobNotFound {
		t.Fatal("stale result visible")
	}
}

type fullDisk struct{ app.Results }

func (fullDisk) Save(domain.Job) error { return domain.Fail(domain.DiskFull) }

func TestLateWaitAfterStoreFailure(t *testing.T) {
	store, err := results.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{silent: true}
	svc, err := app.New(app.Config{QueueLimit: domain.Limit{Max: 1}, Results: fullDisk{store}, Workers: []app.Worker{f}, Decoder: f})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	id := submit(t, svc, "input", domain.Options{})
	for range 2 {
		if _, err := svc.Wait(t.Context(), id); domain.CodeOf(err) != domain.DiskFull {
			t.Fatal("lost publication error", err)
		}
	}
}

func TestParallelQueue(t *testing.T) {
	type event struct {
		slot  int
		class domain.Class
	}
	started := make(chan event, 4)
	release := make(chan struct{})
	slot := func(n int) *fake {
		return &fake{run: func(ctx context.Context, r domain.Run, fn func(int, domain.Recognize) error) error {
			started <- event{n, r.Class}
			select {
			case <-ctx.Done():
				return domain.Fail(domain.Cancelled)
			case <-release:
			}
			return fn(30, func(domain.Piece) (domain.Recognition, error) { return domain.Recognition{}, nil })
		}}
	}
	next := func() event {
		select {
		case e := <-started:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no worker started")
			return event{}
		}
	}
	s := service(t, slot(1), 2, nil, slot(2))
	first := submit(t, s, "a", domain.Options{})
	a := next()
	other := submit(t, s, "b", domain.Options{})
	b := next()
	if a.slot == b.slot {
		t.Fatal("two jobs on one worker")
	}
	shared := submit(t, s, "b", domain.Options{})
	last := submit(t, s, "c", domain.Options{})
	urgent := submit(t, s, "d", domain.Options{Use: "dictation"})
	if st, err := s.Status(t.Context()); err != nil || st.Active != 2 || st.Workers != 2 || st.Queue != 2 {
		t.Fatal(st, err)
	}
	if _, err := s.Transcribe(t.Context(), input(t, "e"), domain.Options{}); domain.CodeOf(err) != domain.QueueFull {
		t.Fatal(err)
	}
	if s.Leave(other) != nil || s.Leave(first) != nil {
		t.Fatal("cancellation failed")
	}
	if got := next(); got != (event{a.slot, domain.Interactive}) {
		t.Fatal(got)
	}
	if j, err := s.Job(last); err != nil || j.Position != 1 {
		t.Fatal(j, err)
	}
	close(release)
	for _, id := range []string{urgent, shared, last} {
		if j := wait(t, s, id); j.State != domain.Succeeded {
			t.Fatal(j.State)
		}
	}
}
