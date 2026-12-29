// Package results stores short-lived final jobs in a private instance directory.
// It does not choose retention or hold audio. Only complete JSON is published.
// Adjacent tests cover restart, expiry, corrupt data and ID validation.
package results
