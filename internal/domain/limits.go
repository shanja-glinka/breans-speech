package domain

import "time"

const (
	// MaxLanguages is the OpenAPI Options limit.
	MaxLanguages = 100
	// MaxVocabulary is the protocol v1 phrase count.
	MaxVocabulary = 200
	// MaxPhrase is the protocol v1 character count per phrase.
	MaxPhrase = 80
	// Retention is the unconfirmed result lifetime in architecture section 6.
	Retention = 15 * time.Minute
	// DefaultIdle is the unloading interval in the section 8 example.
	DefaultIdle = 5 * time.Minute
	// DefaultMemoryMB is the worker ceiling in the section 8 example.
	DefaultMemoryMB = 1024
	// MaxWorkers caps the number of simultaneous decoders and resident engines per instance.
	MaxWorkers = 32
	// DefaultQueue bounds pending file descriptors independently of running jobs.
	DefaultQueue = 32
	// MaxQueue prevents an operator error from exhausting the descriptor table.
	MaxQueue = 512
	// MaxMemoryMB bounds configuration arithmetic to one TiB.
	MaxMemoryMB = 1 << 20
	// MaxIdle prevents a worker being retained beyond a day.
	MaxIdle = 24 * time.Hour
	// Longest is the trusted recording profile in section 9.
	Longest = 4 * time.Hour
	// MaxResultBytes bounds a retained transcript including segment metadata.
	MaxResultBytes = 32 * MiB
)

// Limit records the origin of a non-duration resource ceiling.
type Limit struct {
	Max    int64  `json:"max"`
	Source string `json:"source"`
}

// Usage returns the trusted profile from architecture section 9.
func Usage(use string) (Class, DurationLimit, error) {
	switch use {
	case "voice_message":
		return Message, DurationLimit{3 * time.Minute, use}, nil
	case "dictation":
		return Interactive, DurationLimit{5 * time.Minute, use}, nil
	case "", "recording":
		return Batch, DurationLimit{Longest, "recording"}, nil
	default:
		return 0, DurationLimit{}, Fail(RequestInvalid)
	}
}

// Effective applies policy before a caller's optional lower ceiling.
func (l DurationLimit) Effective(policy Policy, request time.Duration) DurationLimit {
	if policy.MaxSeconds > 0 && policy.MaxSeconds < int(l.Max/time.Second) {
		l = DurationLimit{time.Duration(policy.MaxSeconds) * time.Second, "policy"}
	}
	if request > 0 && request < l.Max {
		l = DurationLimit{request, "request"}
	}
	return l
}

// Cap applies the operator's worker limit even to an explicit request.
func (p Policy) Cap(configured Limit) Limit {
	if p.MemoryMB > 0 && int64(p.MemoryMB) < configured.Max {
		return Limit{int64(p.MemoryMB), "policy"}
	}
	return configured
}

// HashBlock bounds the scratch space of admission hashing.
const HashBlock = 64 * 1024

// SegmentOverhead reserves JSON metadata even for empty worker segments.
const SegmentOverhead = 128

// SweepRetry limits retries following a transient result-store error.
const SweepRetry = time.Minute

// ConfigBytes bounds TOML parsing to the protocol's header budget.
const ConfigBytes = MiB
