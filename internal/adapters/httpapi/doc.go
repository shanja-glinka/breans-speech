// Package httpapi owns local listeners, HTTP framing and process lifetime.
// The application owns job and model decisions. Uploads stay private and
// delivery precedes confirmation. Adjacent and command tests cover OpenAPI,
// transport limits, authentication, cancellation, recovery and draining.
package httpapi
