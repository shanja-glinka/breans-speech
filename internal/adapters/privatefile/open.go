package privatefile

import (
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"os"
)

// Open unlinks before the first write so a crash cannot leave audio behind.
func Open(home string) (*os.File, error) {
	f, err := os.CreateTemp(home, ".audio-")
	if err != nil {
		return nil, domain.Fail(domain.DiskFull)
	}
	if os.Remove(f.Name()) != nil {
		f.Close()
		return nil, domain.Fail(domain.ServiceUnavailable)
	}
	return f, nil
}
