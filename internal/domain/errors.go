package domain

import (
	"context"
	"errors"
)

// Code identifies a failure without exposing private data.
type Code string

// Error contains only safe messages from the contract.
type Error struct {
	Code      Code   `json:"code"`
	Message   string `json:"message"`
	Action    string `json:"action"`
	Retryable bool   `json:"retryable"`
}

// Error returns the safe diagnostic.
func (e *Error) Error() string { return e.Message }

// Fail creates a copy to keep the contract immutable.
func Fail(code Code) *Error {
	e, ok := errorsByCode[code]
	if !ok {
		e = errorsByCode[EngineFailed]
	}
	return &e
}

// CodeOf maps boundary errors to the closed list.
func CodeOf(err error) Code {
	var e *Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &e):
		return e.Code
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return Cancelled
	default:
		return EngineFailed
	}
}
