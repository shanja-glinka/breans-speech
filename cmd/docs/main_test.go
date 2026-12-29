package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReferencesCurrent(t *testing.T) {
	pages, err := references()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range pages {
		got, err := os.ReadFile(filepath.Join("..", "..", "docs", name+".md"))
		if err != nil || string(got) != want {
			t.Errorf("%s reference is missing or stale, run go run ./cmd/docs", name)
		}
	}
}
