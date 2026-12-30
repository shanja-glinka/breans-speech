package domain

import "time"

const (
	// UploadBytes allows four hours of native stereo 48 kHz float WAV plus metadata.
	UploadBytes int64 = int64(Longest/time.Second)*DecoderMaxRate*DecoderMaxChannels*4 + DecoderProbeBytes
	// BodyBytes includes options and multipart framing.
	BodyBytes = UploadBytes + 2*ConfigBytes
	// HeaderBytes bounds local HTTP headers including authorization.
	HeaderBytes = 32 << 10
	// HeaderTimeout protects idle listeners during local scheduling pauses.
	HeaderTimeout = 30 * time.Second
	// ReadTimeout allows a local copy of the largest accepted recording.
	ReadTimeout = 10 * time.Minute
	// WriteTimeout limits stalled local receivers after recognition finishes.
	WriteTimeout = time.Minute
	// PollMax comes from the OpenAPI wait_ms maximum.
	PollMax = 30 * time.Second
	// ReconnectDelay backs off after a failed read on a managed tunnel.
	ReconnectDelay = 250 * time.Millisecond
	// MaxReconnectDelay caps the retry sequence at four reads.
	MaxReconnectDelay = 2 * time.Second
	// ProgressPoll bounds the time between client progress snapshots.
	ProgressPoll = time.Second
	// IdleExit is the standalone quiet interval from the worker default.
	IdleExit = DefaultIdle
	// ShutdownTimeout bounds cleanup of connections on a signal.
	ShutdownTimeout = 5 * time.Second
	// StartupLineBytes allows one safe JSON error within the HTTP header budget.
	StartupLineBytes = HeaderBytes
	// StartTimeout includes slow filesystem and loader startup.
	StartTimeout = time.Minute
	// ServicePoll bounds readiness and idle detection latency.
	ServicePoll = 50 * time.Millisecond
	// MCPWait is the default synchronous tool budget.
	MCPWait = 20 * time.Second
	// PageBytes is the MCP text budget including framing.
	PageBytes = 24 << 10
	// SocketBytes reserves a terminating NUL in Darwin's shorter sun_path.
	SocketBytes = 103
	// TokenBytes bounds the optional bearer credential.
	TokenBytes = 4096
)
