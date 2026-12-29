// Package packstore owns the instance's content-addressed pack files.
// Callers choose a catalogue variant and supervise the worker.
// Only verified downloads become visible, and every launch rechecks the
// worker against its catalogue digest or the trusted development snapshot.
// Package tests use temporary homes and local HTTPS servers.
package packstore
