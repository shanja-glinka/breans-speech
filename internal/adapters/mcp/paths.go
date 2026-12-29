package mcp

import (
	"os"
	"path/filepath"

	"github.com/shanja-glinka/breans-speech/internal/domain"
	"golang.org/x/sys/unix"
)

type folder struct {
	path string
	root *os.Root
}

func allowed(dirs []string) ([]folder, error) {
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	var roots []folder
	for _, dir := range dirs {
		path, err := resolve(dir)
		if err == nil {
			root, e := os.OpenRoot(path)
			if e == nil {
				roots = append(roots, folder{path, root})
				continue
			}
		}
		release(roots)
		return nil, domain.Fail(domain.PathNotAllowed)
	}
	return roots, nil
}

func resolve(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

func release(roots []folder) {
	for _, f := range roots {
		f.root.Close()
	}
}

func open(roots []folder, path string) (*os.File, error) {
	real, err := resolve(path)
	if os.IsNotExist(err) {
		return nil, domain.Fail(domain.FileNotFound)
	}
	if err != nil {
		return nil, domain.Fail(domain.PathNotAllowed)
	}
	for _, dir := range roots {
		rel, err := filepath.Rel(dir.path, real)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		// Resolve aliases for convenience, then enforce containment again on
		// the open descriptor in case a directory was swapped for a link.
		file, err := dir.root.OpenFile(rel, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if err != nil {
			return nil, domain.Fail(domain.PathNotAllowed)
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			return nil, domain.Fail(domain.AudioUnreadable)
		}
		return file, nil
	}
	return nil, domain.Fail(domain.PathNotAllowed)
}
