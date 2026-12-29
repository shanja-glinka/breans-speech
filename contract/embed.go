// Package contract embeds the HTTP contract and closed error list.
// It interprets neither. Domain and HTTP tests compare the exact source data.
package contract

import _ "embed"

// Errors contains the closed, versioned error catalogue.
//
//go:embed errors.json
var Errors string

// OpenAPI is the local HTTP contract used by route and schema tests.
//
//go:embed openapi.yaml
var OpenAPI string
