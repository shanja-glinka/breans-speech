// Package domain owns transcription rules, coverage, planning and job states.
// It performs no I/O. Final jobs are immutable and limits can only decrease.
// The adjacent tests cover the planner, audio windows, contracts and transitions.
package domain
