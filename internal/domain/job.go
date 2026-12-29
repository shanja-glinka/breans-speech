package domain

import "time"

// State identifies an externally visible job phase.
type State string

const (
	// Queued waits for a slot.
	Queued State = "queued"
	// Preparing installs a missing pack.
	Preparing State = "preparing"
	// Running is the recognition phase.
	Running State = "running"
	// Succeeded carries a complete or explicitly limited result.
	Succeeded State = "succeeded"
	// Failed carries a closed error.
	Failed State = "failed"
	// JobCancelled ends a subscription.
	JobCancelled State = "cancelled"
)

// Job represents the state visible to one subscriber.
type Job struct {
	ID               string      `json:"id"`
	State            State       `json:"state"`
	Position         int         `json:"position,omitempty"`
	ProcessedSeconds float64     `json:"processed_seconds,omitempty"`
	Plan             *Selection  `json:"plan,omitempty"`
	Transcript       *Transcript `json:"transcript,omitempty"`
	Error            *Error      `json:"error,omitempty"`
	ExpiresAt        *time.Time  `json:"expires_at,omitempty"`
}

// Transition enforces section 6, skipping preparation for an installed pack.
func (j *Job) Transition(to State) error {
	switch j.State {
	case Queued:
		if to != Preparing && to != Running && to != Failed && to != JobCancelled {
			return Fail(RequestInvalid)
		}
	case Preparing:
		if to != Running && to != Failed && to != JobCancelled {
			return Fail(RequestInvalid)
		}
	case Running:
		if to != Succeeded && to != Failed && to != JobCancelled {
			return Fail(RequestInvalid)
		}
	default:
		return Fail(RequestInvalid)
	}
	j.State = to
	return nil
}

// Coverage records the effective limit and its source in seconds.
type Coverage struct {
	MaxSeconds float64 `json:"max_seconds"`
	Source     string  `json:"source"`
}

// Transcript always describes the processed prefix, even when silent.
type Transcript struct {
	Text             string    `json:"text"`
	Language         string    `json:"language"`
	Speech           bool      `json:"speech"`
	Reason           string    `json:"reason,omitempty"`
	Segments         []Segment `json:"segments,omitempty"`
	ProcessedSeconds float64   `json:"processed_seconds"`
	DurationSeconds  *float64  `json:"duration_seconds,omitempty"`
	Truncated        bool      `json:"truncated"`
	Limit            Coverage  `json:"limit"`
	LimitSource      string    `json:"limit_source,omitempty"`
	Models           []string  `json:"models,omitempty"`
}

// Result initializes coverage from decoded samples rather than header claims.
func (r Recording) Result(l DurationLimit) Transcript {
	t := Transcript{ProcessedSeconds: float64(len(r.PCM)) / SampleRate, DurationSeconds: r.DurationSeconds, Truncated: r.Truncated, Limit: Coverage{l.Max.Seconds(), l.Source}}
	if r.Truncated {
		t.LimitSource = l.Source
	}
	return t
}
