package domain

import "time"

const (
	// WorkerLineBytes includes the terminating newline under worker protocol v1.
	WorkerLineBytes = MiB
	// WorkerStderrBytes bounds lifetime diagnostics under worker protocol v1.
	WorkerStderrBytes = 64 << 10
	// WorkerSampleInterval backs up the worker's own 50 ms watchdog.
	WorkerSampleInterval = time.Second
	// WorkerLoadTimeout is the service startup budget for a cold model.
	WorkerLoadTimeout = time.Minute
	// WorkerResponseTimeout tolerates whole-host pauses of 5 to 12 seconds
	// observed on small virtual servers. Progress stops during each pause.
	WorkerResponseTimeout = time.Minute
	// WorkerResponseBytes is the service budget for all messages of one window.
	WorkerResponseBytes = 8 * WorkerLineBytes
	// WorkerBatchThreads keeps batch inference on one thread when the OS denies nice.
	WorkerBatchThreads = 1
	// WorkerBatchNice selects the lowest ordinary Unix scheduling priority.
	WorkerBatchNice = 19
)

// WorkerWindowTimeout is the service deadline for a full exchange. Allow
// six times the input duration for slow inference and repeated host pauses.
// Progress cannot extend this deadline.
func WorkerWindowTimeout(samples int) time.Duration {
	return WorkerResponseTimeout + 6*time.Duration(samples)*(time.Second/SampleRate)
}
