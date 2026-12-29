package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDependencies(t *testing.T) {
	const module = "github.com/shanja-glinka/breans-speech/"
	order := map[string]int{"domain": 0, "app": 1, "ports": 2, "adapters": 3}
	root := filepath.Join("..", "..", "internal")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		level, ok := order[parts[0]]
		if !ok {
			t.Errorf("unclassified package in %s", path)
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			name, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if !strings.HasPrefix(name, module) {
				if level == 0 && (name == "os" || name == "net" || strings.HasPrefix(name, "net/") || strings.HasPrefix(name, "os/")) {
					t.Errorf("domain I/O import %q", name)
				}
				continue
			}
			dep := strings.TrimPrefix(name, module+"internal/")
			layer, _, _ := strings.Cut(dep, "/")
			target, known := order[layer]
			shared := dep == "adapters/process" && parts[0] == "adapters" && (parts[1] == "worker" || parts[1] == "decoder")
			if parts[0] == "adapters" {
				shared = shared || dep == "adapters/privatefile" && (parts[1] == "decoder" || parts[1] == "httpapi") ||
					dep == "adapters/instance" && parts[1] == "httpapi"
				if name == module+"client" && (parts[1] == "cli" || parts[1] == "httpapi" || parts[1] == "mcp") {
					continue
				}
			}
			if !known || target >= level && !shared {
				t.Errorf("%s imports %s against dependency direction", rel, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
