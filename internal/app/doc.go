// Package app orchestrates transcription, queue admission, pack changes and status.
// It owns no presentation or worker protocol. Subscribers share at most one
// running attempt and only confirmed or expired results are discarded.
// Adjacent tests exercise these boundaries with a controlled clock and workers.
package app
