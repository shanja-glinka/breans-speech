package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

type pending struct{ confirmed bool }

func (p *pending) Transcribe(_ context.Context, f *os.File, _ domain.Options) (string, error) {
	f.Close()
	return "id", nil
}
func (p *pending) Wait(context.Context, string) (domain.Job, error) {
	return domain.Job{Transcript: &domain.Transcript{Text: "test", ProcessedSeconds: 1.5, Truncated: true, Limit: domain.Coverage{Source: "request"}}}, nil
}
func (p *pending) Confirm(string) error { p.confirmed = true; return nil }

type broken struct{}

func (broken) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestDelivery(t *testing.T) {
	p := &pending{}
	start := func(opts map[string]string) (ports.Instance, error) {
		return ports.Instance{Transcriber: p, Close: func() {}}, nil
	}
	var out, diag bytes.Buffer
	args := []string{"transcribe", "doc.go", "--language", "en"}
	if code := Run(t.Context(), args, "dev", broken{}, &diag, start); code != 5 || p.confirmed {
		t.Fatal("lost unconfirmed result")
	}
	diag.Reset()
	if code := Run(t.Context(), args, "dev", &out, &diag, start); code != 0 || !p.confirmed || !strings.HasPrefix(out.String(), "[Truncated after 1.5 seconds") || diag.Len() != 0 {
		t.Fatal("bad terminal separation")
	}
	out.Reset()
	if code := Run(t.Context(), append(args, "--json"), "dev", &out, &diag, start); code != 0 || !json.Valid(out.Bytes()) || diag.Len() != 0 {
		t.Fatal("bad JSON")
	}
}

func TestExitCodes(t *testing.T) {
	for code, want := range map[domain.Code]int{domain.RequestInvalid: 2, domain.FileNotFound: 3, domain.ModelUnknown: 4, domain.EngineFailed: 5, domain.Cancelled: 130} {
		var out, diag bytes.Buffer
		got := Run(t.Context(), []string{"doctor", "--json"}, "dev", &out, &diag, func(map[string]string) (ports.Instance, error) { return ports.Instance{}, domain.Fail(code) })
		var problem domain.Error
		if got != want || out.Len() != 0 || json.Unmarshal(diag.Bytes(), &problem) != nil || problem != *domain.Fail(code) {
			t.Fatal(code, got)
		}
	}
}

type failedJob struct{ pending }

func (p *failedJob) Wait(context.Context, string) (domain.Job, error) {
	return domain.Job{Error: domain.Fail(domain.MemoryLimit)}, nil
}

func TestErrorDelivery(t *testing.T) {
	p := &failedJob{}
	start := func(map[string]string) (ports.Instance, error) {
		return ports.Instance{Transcriber: p, Close: func() {}}, nil
	}
	var out, diag bytes.Buffer
	args := []string{"transcribe", "doc.go", "--json"}
	if code := Run(t.Context(), args, "dev", &out, broken{}, start); code != 5 || p.confirmed {
		t.Fatal("confirmed an undelivered failure")
	}
	if code := Run(t.Context(), args, "dev", &out, &diag, start); code != 5 || !p.confirmed || !json.Valid(diag.Bytes()) || out.Len() != 0 {
		t.Fatal("failed result delivery")
	}
}

type failedConfirmation struct{ failedJob }

func (p *failedConfirmation) Confirm(string) error { return domain.Fail(domain.JobNotFound) }

func TestFailedConfirmationKeepsOneDiagnostic(t *testing.T) {
	start := func(map[string]string) (ports.Instance, error) {
		return ports.Instance{Transcriber: &failedConfirmation{}, Close: func() {}}, nil
	}
	var out, diag bytes.Buffer
	code := Run(t.Context(), []string{"transcribe", "doc.go", "--json"}, "dev", &out, &diag, start)
	var problem domain.Error
	if code != 5 || json.Unmarshal(diag.Bytes(), &problem) != nil || problem.Code != domain.MemoryLimit {
		t.Fatal("diagnostic overwritten or duplicated")
	}
}
