package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/shanja-glinka/breans-speech/client"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

type broken struct{}

func (broken) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestDelivery(t *testing.T) {
	j := client.Job{Transcript: &client.Transcript{Text: "test", ProcessedSeconds: 1.5, Truncated: true, Limit: client.Limit{Source: "request"}}}
	var out, diag bytes.Buffer
	confirmed := false
	confirm := func() error { confirmed = true; return nil }
	c, err := parse([]string{"transcribe", "doc.go", "--language", "en"})
	if err != nil {
		t.Fatal(err)
	}
	if code := c.deliver(j, broken{}, &diag, confirm); code != 5 || confirmed {
		t.Fatal("lost unconfirmed result")
	}
	diag.Reset()
	if code := c.deliver(j, &out, &diag, confirm); code != 0 || !confirmed || !strings.HasPrefix(out.String(), "[Truncated after 1.5 seconds") || diag.Len() != 0 {
		t.Fatal("bad terminal separation")
	}
	out.Reset()
	c.json = true
	if code := c.deliver(j, &out, &diag, confirm); code != 0 || !json.Valid(out.Bytes()) || diag.Len() != 0 {
		t.Fatal("bad JSON")
	}
}

func TestExitCodes(t *testing.T) {
	for code, want := range map[domain.Code]int{domain.RequestInvalid: 2, domain.FileNotFound: 3, domain.ModelUnknown: 4, domain.EngineFailed: 5, domain.Cancelled: 130} {
		var diag bytes.Buffer
		got := command{json: true}.finish(&diag, &client.Error{Code: string(code)})
		var problem domain.Error
		if got != want || json.Unmarshal(diag.Bytes(), &problem) != nil || problem != *domain.Fail(code) {
			t.Fatal(code, got)
		}
	}
}

func TestErrorDelivery(t *testing.T) {
	j := client.Job{Error: &client.Error{Code: "memory_limit"}}
	var diag bytes.Buffer
	confirmed := false
	confirm := func() error { confirmed = true; return domain.Fail(domain.JobNotFound) }
	c := command{json: true}
	if code := c.deliver(j, &diag, broken{}, confirm); code != 5 || confirmed {
		t.Fatal("confirmed an undelivered failure")
	}
	var problem domain.Error
	if code := c.deliver(j, &diag, &diag, confirm); code != 5 || !confirmed || json.Unmarshal(diag.Bytes(), &problem) != nil || problem.Code != domain.MemoryLimit {
		t.Fatal("diagnostic overwritten or duplicated")
	}
}

func TestDoctorOutput(t *testing.T) {
	var out bytes.Buffer
	c := command{name: "doctor"}
	if code := c.diagnosis(&out, client.Status{Ready: true}, nil); code != 0 || out.String() != "All checks passed.\n" {
		t.Fatal("missing success summary")
	}
	out.Reset()
	problems := []client.Error{{Code: "engine_failed"}, {Code: "decoder_missing", Message: "Decoder missing."}}
	if code := c.diagnosis(&out, client.Status{}, problems); code != 5 {
		t.Fatal(code)
	}
	if strings.Count(out.String(), "\n") != 2 || !strings.Contains(out.String(), "Install a verified worker") || !strings.Contains(out.String(), "Set ffmpeg_path") {
		t.Fatal("missing one-line fixes")
	}
}
