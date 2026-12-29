// Package worker supervises one verified engine and speaks worker protocol v1.
// It neither selects a model nor installs packs. Each exchange is bounded,
// diagnostics stay private and a failed process group cannot be reused.
// Tests exercise real pipes, failures and reuse with the fake worker.
package worker
