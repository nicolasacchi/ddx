package client

import (
	"fmt"

	"github.com/nicolasacchi/clicore/cierrors"
)

type APIError struct {
	StatusCode int
	Code       string
	Title      string
	Detail     string
	Hint       string

	// Kind classifies errors that ddx itself explains. Client-side guard
	// errors raised before a request keep StatusCode 0: "write_locked"
	// (confirm gate) and "validation" (bad arguments); "validation" also marks
	// an API 400 whose Hint says how to write the arguments.
	Kind string
}

// Error is Message, followed by the hint for errors with a Kind.
func (e *APIError) Error() string {
	if e.Kind != "" && e.Hint != "" {
		return fmt.Sprintf("%s — %s", e.Message(), e.Hint)
	}
	return e.Message()
}

// Message is the error without its hint, for output that shows the hint apart.
func (e *APIError) Message() string {
	// Client-side guard errors have no HTTP status.
	if e.Kind != "" && e.StatusCode == 0 {
		if e.Detail != "" {
			return e.Detail
		}
		return e.Kind
	}
	if e.Detail != "" {
		return fmt.Sprintf("%d: %s", e.StatusCode, e.Detail)
	}
	if e.Title != "" {
		return fmt.Sprintf("%d: %s", e.StatusCode, e.Title)
	}
	return fmt.Sprintf("API error %d", e.StatusCode)
}

// ExitCode delegates to the shared table (auth=2, validation=3
// for 400/409/422,
// not_found=4, rate_limited=5, write_locked=6, async_timeout=7, else 1).
func (e *APIError) ExitCode() int {
	// The shared table maps "validation" by HTTP status only.
	if e.Kind == "validation" && e.StatusCode == 0 {
		return cierrors.ExitCodeFor(400, "")
	}
	return cierrors.ExitCodeFor(e.StatusCode, e.Kind)
}

func hintForError(statusCode int) string {
	switch statusCode {
	case 401:
		return "check your API key: --api-key flag, DD_API_KEY env, or 'ddx config list'"
	case 403:
		return "your App key may lack the required scopes — check DD_APP_KEY"
	case 429:
		return "rate limited — reduce request frequency or wait"
	case 404:
		return "resource not found — check the ID or query"
	}
	return ""
}
