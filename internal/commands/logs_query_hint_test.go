package commands

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/nicolasacchi/ddx/internal/client"
)

func TestUnquotedDoubleColon(t *testing.T) {
	for query, want := range map[string]bool{
		`service:Foo::Bar`:               true,
		`@a:Foo::*`:                      true,
		`"x y" service:Foo::Bar`:         true,
		`service:"Foo::Bar"`:             false,
		`service:"a \"b\" Foo::Bar"`:     false,
		`service:Foo\:\:*`:               false,
		`service:web`:                    false,
		`service:"Foo::Bar" @b:Foo::Qux`: true,
	} {
		if got := unquotedDoubleColon(query); got != want {
			t.Errorf("unquotedDoubleColon(%s) = %v, want %v", query, got, want)
		}
	}
}

// The JSON error object on stdout prints Error(), the "Hint:" line on stderr
// prints Hint: the way out must be in both.
func TestLogQueryDoubleColonHint(t *testing.T) {
	const cannotParse = `{"errors":[{"detail":"invalid_argument(Cannot parse query: 'x')"}]}`
	cases := []struct {
		name string
		args []string
		body string
		hint bool
	}{
		{"search", []string{"logs", "search", "--query", "service:Foo::Bar"}, cannotParse, true},
		{"aggregate", []string{"logs", "aggregate", "--query", "@a:Foo::*"}, cannotParse, true},
		{"sql", []string{"logs", "sql", "SELECT COUNT(*) FROM logs WHERE service = 'Foo::Bar'"}, cannotParse, true},
		{"already quoted", []string{"logs", "search", "--query", `service:"Foo::Bar" (`}, cannotParse, false},
		{"another error", []string{"logs", "search", "--query", "service:Foo::Bar"}, `{"errors":["bad limit"]}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := &captureTransport{respond: func(*http.Request) (int, string) { return 400, tc.body }}
			_, err := runCLI(t, ct, tc.args...)
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || apiErr.ExitCode() != 3 {
				t.Fatalf("want the API's 400 with exit 3, got %v", err)
			}
			for where, text := range map[string]string{"Hint": apiErr.Hint, "Error()": apiErr.Error()} {
				for _, w := range []string{`"A::B"`, `A\:\:B*`} {
					if strings.Contains(text, w) != tc.hint {
						t.Errorf("%s: %q, contains %s wanted: %v", where, text, w, tc.hint)
					}
				}
			}
		})
	}
}
