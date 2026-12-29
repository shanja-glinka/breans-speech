package process

import (
	"os"
	"testing"
)

func TestResidentBytes(t *testing.T) {
	if n, err := ResidentBytes(os.Getpid()); err != nil || n <= 0 {
		t.Fatalf("resident bytes %d, error %v", n, err)
	}
	if _, err := ResidentBytes(-1); err == nil {
		t.Fatal("accepted invalid PID")
	}
}
