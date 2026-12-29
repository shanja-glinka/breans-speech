// Package client connects programs to a per-user speech service.
// It owns local transport and startup, leaving model selection to the service.
// Each submitted job has a private subscription. Confirm after durable delivery.
// Command integration tests exercise startup, recovery and the HTTP lifecycle.
package client
