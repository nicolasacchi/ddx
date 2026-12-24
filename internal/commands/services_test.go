package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// 120 definitions over two pages. As the API does, filter[team] is ignored.
func serviceDefinitionPages(req *http.Request) (int, string) {
	var rows []string
	page, _ := strconv.Atoi(req.URL.Query().Get("page[number]"))
	for n := page * 100; n < min((page+1)*100, 120); n++ {
		schema := `{"schema-version":"v2","dd-service":"s","team":"ops"}`
		switch n {
		case 3:
			schema = `{"schema-version":"v2","dd-service":"s","team":"Platform"}`
		case 4:
			schema = `{"schema-version":"v2","dd-service":"s"}`
		case 5:
			schema = `{"schema-version":"v1","org":{"team":"platform"}}`
		case 110:
			schema = `{"apiVersion":"v3","metadata":{"name":"s","owner":"platform"}}`
		case 111:
			schema = `{"apiVersion":"v3","metadata":{"name":"s","owner":"ops","additionalOwners":[{"name":"platform","type":"team"}]}}`
		}
		rows = append(rows, fmt.Sprintf(`{"id":"svc-%d","attributes":{"schema":%s}}`, n, schema))
	}
	return 200, `{"data":[` + strings.Join(rows, ",") + `]}`
}

func TestServicesTeamFiltersEveryPage(t *testing.T) {
	ids := func(t *testing.T, args ...string) []string {
		t.Helper()
		out, err := runCLIStdout(t, &captureTransport{respond: serviceDefinitionPages}, append([]string{"services", "team"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		var rows []struct{ ID string }
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("not a JSON array: %v\n%s", err, out)
		}
		got := []string{}
		for _, r := range rows {
			got = append(got, r.ID)
		}
		return got
	}
	if got, want := ids(t, "platform"), []string{"svc-3", "svc-5", "svc-110", "svc-111"}; !slices.Equal(got, want) {
		t.Errorf("platform: %v, want %v", got, want)
	}
	// ops owns the rest: all but 3, 4, 5 and 110.
	if got := ids(t, "ops", "--limit", "1000"); len(got) != 116 {
		t.Errorf("ops: %d services, want 116", len(got))
	}
	if got := ids(t, "nobody"); len(got) != 0 {
		t.Errorf("unknown team: %v", got)
	}
}

func TestServicesTeamNotesAnUnknownTeam(t *testing.T) {
	stderr, err := runCLI(t, &captureTransport{respond: serviceDefinitionPages}, "services", "team", "nobody")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, `none of the 120 service definitions names team "nobody" (their teams: Platform, ops, platform)`) {
		t.Errorf("note missing: %s", stderr)
	}
}
