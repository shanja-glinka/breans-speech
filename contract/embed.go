// Package contract embeds the authoritative error list without interpreting it.
// It preserves the exact JSON. Domain tests compare every entry.
package contract

import _ "embed"

// Errors contains the closed, versioned error catalogue.
//
//go:embed errors.json
var Errors string
