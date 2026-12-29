// Package ports declares the narrow operations consumed by entry points and workers.
// It does not implement policy or I/O. Model keys and subscription IDs are opaque.
// CLI and supervisor tests exercise the contracts with real and fake adapters.
package ports
