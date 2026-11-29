package main

import (
	"context"
	"errors"
)

// failure is a runner error with a stable code that Commitkin records as the execution's reason.
type failure struct {
	code string
	err  error
}

func (f failure) Error() string { return f.err.Error() }
func (f failure) Unwrap() error { return f.err }

func fail(code string, err error) error {
	if err == nil {
		return nil
	}
	return failure{code, err}
}

func errorCode(err error) string {
	var f failure
	if errors.As(err, &f) {
		return f.code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed_out"
	}
	return "runner_error"
}

// errorDetail keeps the reported cause short; full output stays in the Actions log.
func errorDetail(err error) string {
	runes := []rune(err.Error())
	if len(runes) > 1024 {
		runes = runes[:1024]
	}
	return string(runes)
}
