// Package cli parses commands and renders replies. All transcription and model
// decisions belong to the service. Only a successful write confirms delivery.
// Adjacent tests cover parsing, output channels and exit codes. Command tests
// exercise the complete pipeline using the fake worker.
//
// Exit codes are 0 for success, 2 for invalid usage or settings, 3 for input
// errors, 4 for model, policy or installation failures, 5 for service or
// recognition failures and 130 for cancellation.
package cli
