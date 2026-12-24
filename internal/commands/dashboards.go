package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/nicolasacchi/ddx/internal/client"
	"github.com/spf13/cobra"
)

var (
	dashboardsQuery   string
	dashboardsSort    string
	dashboardsIncVars bool
)

func init() {
	rootCmd.AddCommand(dashboardsCmd)
	dashboardsCmd.AddCommand(dashboardsListCmd)
	dashboardsCmd.AddCommand(dashboardsGetCmd)
	dashboardsCmd.AddCommand(dashboardsSearchCmd)

	dashboardsSearchCmd.Flags().StringVar(&dashboardsQuery, "query", "", "Search query (title, metric, widget type, author, team)")
	dashboardsSearchCmd.Flags().StringVar(&dashboardsSort, "sort", "", "Sort by title, created_at or modified_at; a leading - reverses the order (e.g. -modified_at)")
	dashboardsSearchCmd.Flags().BoolVar(&dashboardsIncVars, "include-vars", false, "Not supported")
	removedFlag(dashboardsSearchCmd, "include-vars", "the dashboard list has no template variables", "read them with \"ddx dashboards get <id> --jq template_variables\"")
}

var dashboardsCmd = &cobra.Command{
	Use:   "dashboards",
	Short: "Search and inspect dashboards",
}

var dashboardsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all dashboards",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		rows, err := readDashboards(c)
		if err != nil {
			return err
		}
		return printData("dashboards.list", joinRows(rows))
	},
}

var dashboardsGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get a dashboard by ID",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v1/dashboard/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var dashboardsSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search dashboards by title, description, author, or metric",
	Long: `Search dashboards by matching against title, description, and author handle.

Examples:
  ddx dashboards search --query "backend"
  ddx dashboards search --query "cpu"
  ddx dashboards search --query "checkout" --sort -modified_at`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkDashboardSort(dashboardsSort); err != nil {
			return err
		}
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		rows, err := readDashboards(c)
		if err != nil {
			return err
		}
		data := joinRows(rows)
		if dashboardsQuery != "" {
			data = filterDashboards(data, dashboardsQuery)
		}
		return printData("dashboards.search", sortDashboards(data, dashboardsSort))
	},
}

// readDashboards reads every dashboard: the API returns 100 per call.
func readDashboards(c *client.Client) ([]json.RawMessage, error) {
	rows, _, err := readList(c, pagedList{
		name: "dashboards", path: "api/v1/dashboard", pageParam: "start", sizeParam: "count", byOffset: true,
		rows: func(raw json.RawMessage) ([]json.RawMessage, error) { return rowsAt(raw, "dashboards") },
	}, 0)
	return rows, err
}

// checkDashboardSort refuses a --sort that the fields of the list cannot give.
func checkDashboardSort(sort string) error {
	switch strings.TrimPrefix(sort, "-") {
	case "", "title", "created_at", "modified_at":
		return nil
	}
	return validationError(fmt.Sprintf("invalid --sort %q", sort), "use title, created_at or modified_at, with a leading - for descending order")
}

// sortDashboards orders a dashboard array by a field, descending with a
// leading "-". The dates are ISO 8601 in UTC, so they sort as text.
func sortDashboards(data json.RawMessage, sort string) json.RawMessage {
	field, desc := strings.CutPrefix(sort, "-")
	var items []map[string]any
	if field == "" || json.Unmarshal(data, &items) != nil {
		return data
	}
	key := func(item map[string]any) string {
		s, _ := item[field].(string)
		return strings.ToLower(s)
	}
	slices.SortStableFunc(items, func(a, b map[string]any) int {
		if desc {
			a, b = b, a
		}
		return strings.Compare(key(a), key(b))
	})
	out, _ := json.Marshal(items)
	return out
}

func filterDashboards(data json.RawMessage, query string) json.RawMessage {
	var items []map[string]any
	if json.Unmarshal(data, &items) != nil {
		return data
	}
	var filtered []map[string]any
	for _, item := range items {
		title, _ := item["title"].(string)
		desc, _ := item["description"].(string)
		author, _ := item["author_handle"].(string)
		if containsInsensitive(title, query) || containsInsensitive(desc, query) || containsInsensitive(author, query) {
			filtered = append(filtered, item)
		}
	}
	if filtered == nil {
		filtered = []map[string]any{}
	}
	result, _ := json.Marshal(filtered)
	return result
}

func containsInsensitive(s, substr string) bool {
	if len(substr) == 0 {
		return true
	}
	return len(s) >= len(substr) &&
		(s == substr ||
			len(s) > 0 && len(substr) > 0 &&
				(strings_contains_fold(s, substr)))
}

func strings_contains_fold(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if equal_fold(s[i:i+len(substr)], substr) {
			return true
		}
	}
	return false
}

func equal_fold(s, t string) bool {
	for i := 0; i < len(s); i++ {
		a, b := s[i], t[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}
