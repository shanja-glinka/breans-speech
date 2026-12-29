// Package process reads resident memory for decoder and recognition processes.
// It never enforces policy. Successful samples report bytes for the given PID.
// Its tests sample the test process and reject invalid PIDs.
package process
