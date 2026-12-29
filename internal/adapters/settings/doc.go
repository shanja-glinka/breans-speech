// Package settings resolves the five configuration layers and operator policy.
// It never chooses a model. Unknown values fail closed and origins are retained.
// Adjacent tests cover precedence, validation, provenance and policy isolation.
package settings
