// Package privatefile creates anonymous storage for uploads and decoded audio.
// It owns no audio limits. Only an unlinked, caller-owned descriptor escapes.
// Decoder and HTTP tests check cleanup and failure paths.
package privatefile
