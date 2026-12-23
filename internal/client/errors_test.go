package client

import "testing"

func TestAPIErrorExitCodeValidationStatuses(t *testing.T) {
	for status, want := range map[int]int{400: 3, 409: 3, 422: 3, 404: 4, 429: 5, 500: 1} {
		if got := (&APIError{StatusCode: status}).ExitCode(); got != want {
			t.Errorf("status %d: exit code %d, want %d", status, got, want)
		}
	}
}

// The program prints the hint on a line of its own, so Message leaves it out.
func TestAPIErrorMessageLeavesTheHintOut(t *testing.T) {
	cases := []struct {
		err            APIError
		message, error string
	}{
		{APIError{Kind: "validation", Detail: "bad flag", Hint: "drop it"}, "bad flag", "bad flag — drop it"},
		{APIError{Kind: "write_locked", Hint: "pass --yes"}, "write_locked", "write_locked — pass --yes"},
		{APIError{StatusCode: 404, Detail: "gone", Hint: "check the ID"}, "404: gone", "404: gone"},
		{APIError{Kind: "validation", StatusCode: 400, Detail: "bad query", Hint: "quote it"}, "400: bad query", "400: bad query — quote it"},
	}
	for _, tc := range cases {
		if got := tc.err.Message(); got != tc.message {
			t.Errorf("Message() = %q, want %q", got, tc.message)
		}
		if got := tc.err.Error(); got != tc.error {
			t.Errorf("Error() = %q, want %q", got, tc.error)
		}
	}
}
