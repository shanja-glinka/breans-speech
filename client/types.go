package client

import "time"

// Version is the release expected by this client.
const Version = "1.0.0"

// Options configures service discovery. The default executable is breans-speech
// on PATH. A nil IdleExit selects the standalone timeout. Zero disables it.
type Options struct {
	Executable string
	Home       string
	Env        []string
	IdleExit   *time.Duration
	Version    string
}

// Request contains per-recording preferences. An explicit empty language
// list selects detection even when the instance has a language preference.
type Request struct {
	Use        string         `json:"use,omitempty"`
	Profile    string         `json:"profile,omitempty"`
	Languages  []string       `json:"languages,omitzero"`
	Model      string         `json:"model,omitempty"`
	Variant    string         `json:"variant,omitempty"`
	Vocabulary []string       `json:"vocabulary,omitzero"`
	MaxSeconds float64        `json:"max_seconds,omitempty"`
	Settings   map[string]int `json:"settings,omitempty"`
}

// Job is a subscription snapshot. A final result remains until confirmation or expiry.
type Job struct {
	ID               string      `json:"id"`
	State            string      `json:"state"`
	Position         int         `json:"position,omitempty"`
	ProcessedSeconds float64     `json:"processed_seconds,omitempty"`
	Plan             *Plan       `json:"plan,omitempty"`
	Transcript       *Transcript `json:"transcript,omitempty"`
	Error            *Error      `json:"error,omitempty"`
	ExpiresAt        *time.Time  `json:"expires_at,omitempty"`
}

// Plan explains the model decision without including vocabulary.
type Plan struct {
	Model   string   `json:"model"`
	Variant string   `json:"variant"`
	Device  string   `json:"device"`
	Reasons []string `json:"reasons"`
	Better  string   `json:"better,omitempty"`
}

// Transcript covers the indicated prefix of the recording.
type Transcript struct {
	Text             string    `json:"text"`
	Language         string    `json:"language"`
	Speech           bool      `json:"speech"`
	Segments         []Segment `json:"segments,omitempty"`
	ProcessedSeconds float64   `json:"processed_seconds"`
	DurationSeconds  *float64  `json:"duration_seconds,omitempty"`
	Truncated        bool      `json:"truncated"`
	Limit            Limit     `json:"limit"`
	Models           []string  `json:"models,omitempty"`
}

// Segment uses seconds from the beginning of the recording.
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// Limit reports the winning duration ceiling.
type Limit struct {
	MaxSeconds float64 `json:"max_seconds"`
	Source     string  `json:"source"`
}

// Status reports service lifetime, effective limits and model availability.
type Status struct {
	Version        string           `json:"version"`
	Ready          bool             `json:"ready"`
	Workers        int              `json:"workers"`
	Active         int              `json:"active"`
	Queue          int              `json:"queue"`
	Limits         map[string]Limit `json:"limits"`
	Models         []Model          `json:"models"`
	Installing     string           `json:"installing,omitempty"`
	Draining       bool             `json:"draining"`
	PendingResults int              `json:"pending_results"`
}

// Model describes one transcription pack.
type Model struct {
	ID            string   `json:"id"`
	Variant       string   `json:"variant"`
	Languages     []string `json:"languages"`
	DownloadBytes int64    `json:"download_bytes"`
	MemoryMB      int      `json:"memory_mb"`
	License       string   `json:"license"`
	Installed     bool     `json:"installed"`
	Allowed       bool     `json:"allowed"`
}

// Setting identifies the layer supplying an effective value.
type Setting struct {
	Name   string `json:"name"`
	Value  any    `json:"value"`
	Source string `json:"source"`
	Help   string `json:"help"`
}

// Error reports a stable API code and a safe next action.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Action    string `json:"action"`
	Retryable bool   `json:"retryable"`
}

// Error returns a safe diagnostic without recording contents.
func (e *Error) Error() string { return e.Message }
