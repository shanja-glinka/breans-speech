package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shanja-glinka/breans-speech/client"
	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func TestPaths(t *testing.T) {
	base := t.TempDir()
	inside := filepath.Join(base, "allowed")
	if err := os.Mkdir(inside, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{base, inside} {
		if err := os.WriteFile(filepath.Join(dir, "recording"), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"inside": "recording", "escape": "../recording", "directory": ".."} {
		if err := os.Symlink(target, filepath.Join(inside, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(inside)
	roots, err := allowed(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release(roots)
	for _, path := range []string{"escape", "directory/recording", "../recording", filepath.Join(base, "recording")} {
		if _, err := open(roots, path); domain.CodeOf(err) != domain.PathNotAllowed {
			t.Fatal("escaped", err)
		}
	}
	file, err := open(roots, "inside")
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
}

func TestPages(t *testing.T) {
	text := strings.Repeat("x", domain.PageBytes/2) + "\nsecond line"
	j := client.Job{ID: "a", Transcript: &client.Transcript{Truncated: true, ProcessedSeconds: 10, Speech: true, Segments: []client.Segment{{Text: text}, {Text: text}}}}
	for i := range 2 {
		res, _, err := page(j, i)
		if err != nil || res.IsError {
			t.Fatal("page rejected")
		}
		data := res.Content[0].(*sdk.TextContent).Text
		if !strings.HasPrefix(data, "Incomplete recording.") || len(data) > domain.PageBytes || strings.Count(data, "\n> second line") != 1 {
			t.Fatal("lost framing or split a segment")
		}
		cursor, more := res.StructuredContent.(map[string]any)["next_cursor"]
		if more != (i == 0) || more && cursor != 1 {
			t.Fatal("wrong continuation")
		}
	}
	if bad, _, _ := page(j, -1); !bad.IsError {
		t.Fatal("negative cursor accepted")
	}
	if res, _, _ := page(client.Job{ID: "a", State: "queued"}, 0); !strings.Contains(res.Content[0].(*sdk.TextContent).Text, "get_transcription") {
		t.Fatal("missing polling instruction")
	}
}

func TestOversizedSegment(t *testing.T) {
	j := client.Job{ID: "job", Transcript: &client.Transcript{Segments: []client.Segment{{Text: strings.Repeat("x", domain.PageBytes)}}}}
	res, _, _ := page(j, 0)
	if !res.IsError || !strings.HasPrefix(res.Content[0].(*sdk.TextContent).Text, "Incomplete") || res.StructuredContent.(map[string]any)["id"] != j.ID {
		t.Fatal("oversized segment lost without a recovery path")
	}
}
