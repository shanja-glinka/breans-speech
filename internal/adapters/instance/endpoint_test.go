package instance

import (
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLongSocket(t *testing.T) {
	home := filepath.Join(t.TempDir(), strings.Repeat("a", 120))
	short, err := filepath.Abs("../../../testdata")
	if err != nil {
		t.Fatal(err)
	}
	path, err := socket(home, short)
	if err != nil || len(path) > domain.SocketBytes {
		t.Fatal("fallback too long", err)
	}
	defer os.Remove(filepath.Dir(path))
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := os.Chmod(home, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := socket(home, short); domain.CodeOf(err) != domain.PolicyDenied {
		t.Fatal("public home accepted")
	}
}
