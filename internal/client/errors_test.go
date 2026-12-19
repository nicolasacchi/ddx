package client

import "testing"

func TestAPIErrorExitCodeValidationStatuses(t *testing.T) {
	for status, want := range map[int]int{400: 3, 409: 3, 422: 3, 404: 4, 429: 5, 500: 1} {
		if got := (&APIError{StatusCode: status}).ExitCode(); got != want {
			t.Errorf("status %d: exit code %d, want %d", status, got, want)
		}
	}
}
