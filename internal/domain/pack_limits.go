package domain

import "time"

const (
	// UpgradeRetry prevents repeated failed background downloads on each job.
	UpgradeRetry = time.Hour
	// PackExpansionBytes is the built-in safety ceiling for one uncompressed
	// asset when the catalogue pins only the size on the wire.
	PackExpansionBytes int64 = 512 * MiB
	// OverrideBytes bounds the built-in integrity scan of an unpinned development worker.
	OverrideBytes int64 = 256 * MiB
	// PackLockPoll is the built-in delay between cancellable advisory lock attempts.
	PackLockPoll = 50 * time.Millisecond
	// PackTransferTimeout is the built-in deadline for one file transfer.
	PackTransferTimeout = 30 * time.Minute
	// PackRedirects follows the standard HTTP client's redirect budget.
	PackRedirects = 10
)
