// Package clierr defines the CLI's errors: a stable code, a message that says
// how to fix it, and the exit code the process ends with (design R3).
package clierr

import (
	"errors"
	"fmt"
)

// Exit codes. Stable: scripts and agents depend on them.
const (
	ExitOK           = 0
	ExitFailed       = 1
	ExitNotFound     = 3
	ExitRetryable    = 4
	ExitUsage        = 5
	ExitForbidden    = 6
	ExitPending      = 7
	ExitTimeout      = 8
	ExitInternal     = 9
	ExitUnauthorized = 10
	ExitInterrupted  = 130
)

// Error is an error the CLI reports with a code and an exit status.
type Error struct {
	Code    string
	Message string
	Exit    int
}

func (e *Error) Error() string { return e.Message }

func New(exit int, code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Exit: exit}
}

func Usage(format string, args ...any) *Error {
	return New(ExitUsage, "usage", format, args...)
}

func NotSignedIn(format string, args ...any) *Error {
	return New(ExitUnauthorized, "unauthenticated", format, args...)
}

// From returns err as an *Error, wrapping anything else as a failure.
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: "failed", Message: err.Error(), Exit: ExitFailed}
}
