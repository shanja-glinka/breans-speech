package domain

import "time"

const (
	// WorkerLineBytes includes the terminating newline under worker protocol v1.
	WorkerLineBytes = MiB
	// WorkerStderrBytes bounds lifetime diagnostics under worker protocol v1.
	WorkerStderrBytes = 64 << 10
	// WorkerSampleInterval matches the internal watchdog cadence of protocol v1.
	WorkerSampleInterval = 50 * time.Millisecond
	// WorkerLoadTimeout is the service startup budget for a cold model.
	WorkerLoadTimeout = time.Minute
	// WorkerResponseTimeout allows two v1 progress intervals for scheduling delays.
	WorkerResponseTimeout = 2 * (2 * time.Second)
	// WorkerResponseBytes is the service budget for all messages of one window.
	WorkerResponseBytes = 8 * WorkerLineBytes
	// WorkerPCMBlock bounds encoding scratch space to one second of v1 audio.
	WorkerPCMBlock = SampleRate
	// WorkerBatchThreads keeps batch inference on one thread when the OS denies nice.
	WorkerBatchThreads = 1
	// WorkerBatchNice selects the lowest ordinary Unix scheduling priority.
	WorkerBatchNice = 19
)

// WorkerWindowTimeout is the service deadline for a full exchange. Allow
// the response startup budget plus twice the input duration even if progress
// continues. Protocol windows contain at most the recording profile limit.
func WorkerWindowTimeout(samples int) time.Duration {
	return WorkerResponseTimeout + 2*time.Duration(samples)*(time.Second/SampleRate)
}
