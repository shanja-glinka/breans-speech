// Package instance resolves local service endpoints and verifies Unix peers.
// It does not own HTTP or run jobs. Only the current user may hold a lock
// or connect to a private socket. Command tests cover crashes and contention.
package instance
