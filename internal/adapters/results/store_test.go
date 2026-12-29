package results

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func TestPersistence(t *testing.T) {
	home := t.TempDir()
	s, err := New(home)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(100, 0)
	expiry := now.Add(domain.Retention)
	id := strings.Repeat("a", 32)
	job := domain.Job{ID: id, State: domain.Succeeded, ExpiresAt: &expiry, Transcript: &domain.Transcript{Text: "test"}}
	if err = s.Save(job); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(s.dir, id))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("public result", err)
	}
	s, err = New(home)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := s.Sweep(now); err != nil || !next.Equal(expiry) {
		t.Fatal(next, err)
	}
	if got, err := s.Fetch(id); err != nil || got.Transcript.Text != "test" {
		t.Fatal("restart lost result", err)
	}
	if _, err := s.Sweep(expiry); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fetch(id); domain.CodeOf(err) != domain.JobNotFound {
		t.Fatal("expiry ignored")
	}
	for _, invalid := range []string{"..", "../" + id, "", strings.Repeat("z", 32)} {
		if _, err := s.Fetch(invalid); domain.CodeOf(err) != domain.JobNotFound {
			t.Fatal("accepted invalid ID")
		}
	}
	if err := os.WriteFile(filepath.Join(s.dir, id), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sweep(now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, id)); !os.IsNotExist(err) {
		t.Fatal("corrupt result retained")
	}
}
