package domain

import (
	"io"
	"time"
)

// SampleRate is the mono PCM rate required by worker protocol v1.
const SampleRate = 16000

// MiB converts memory limits to bytes.
const MiB = 1 << 20

// DurationLimit bounds processing to complete samples.
type DurationLimit struct {
	Max    time.Duration
	Source string
}

// Samples rounds down so a fractional limit is never exceeded.
func (l DurationLimit) Samples() int { return int(l.Max / (time.Second / SampleRate)) }

// Apply reports how much of a known recording fits.
func (l DurationLimit) Apply(total time.Duration) (time.Duration, bool) {
	return min(total, l.Max), total > l.Max
}

// Recording holds only the permitted PCM and any independently known duration.
type Recording struct {
	PCM interface {
		io.ReaderAt
		io.Closer
	}
	Samples         int
	Signal          bool
	FirstSignal     int
	DurationSeconds *float64
	Truncated       bool
}

// Segment uses seconds relative to the beginning of its input.
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// Class orders jobs by latency sensitivity.
type Class int

const (
	// Interactive serves live dictation first.
	Interactive Class = iota
	// Message serves voice messages after dictation.
	Message
	// Batch runs long recordings at low priority.
	Batch
)

// Run describes the worker and the constraints of one recognition attempt.
type Run struct {
	Key            Key
	Engine, Device string
	MemoryMB       int
	Class          Class
	Capabilities   []string
	Settings       map[string]int
}

// Piece holds one window of protocol input.
type Piece struct {
	PCM                   io.Reader
	Samples               int
	Identify              bool
	Languages, Vocabulary []string
	Progress              func(float64)
}

// Recognition contains one successful worker response.
type Recognition struct {
	Language string
	Speech   bool
	Segments []Segment
}

// Recognize sends one window to a loaded worker.
type Recognize func(Piece) (Recognition, error)
