package commands

import (
	"errors"
	"net/http"
	"strings"

	"github.com/nicolasacchi/ddx/internal/client"
)

const (
	doubleColonHint = `"::" does not parse outside double quotes: for an exact name write service:"A::B"; with a wildcard, which does not work inside quotes, write service:A\:\:B*`
	// logs sql leaves a value without a space, or in double quotes, as it is.
	doubleColonSQLHint = doubleColonHint + `. In SQL: service = '"A::B"' or service = 'A\:\:B*'`
)

// explainLogQueryError adds hint to the API's "Cannot parse query" when the
// query has "::" outside double quotes. Any other error is returned as it is.
func explainLogQueryError(err error, query, hint string) error {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest &&
		strings.Contains(apiErr.Detail, "Cannot parse query") && unquotedDoubleColon(query) {
		apiErr.Kind, apiErr.Hint = "validation", hint
	}
	return err
}

// unquotedDoubleColon reports whether query has "::" outside double quotes. A
// backslash escapes the character after it.
func unquotedDoubleColon(query string) bool {
	quoted := false
	for i := 0; i < len(query); i++ {
		switch {
		case query[i] == '\\':
			i++
		case query[i] == '"':
			quoted = !quoted
		case !quoted && strings.HasPrefix(query[i:], "::"):
			return true
		}
	}
	return false
}
