package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nicolasacchi/ddx/internal/client"
)

// monitorsPageSize is the page size used when --limit 0 asks for every monitor.
const monitorsPageSize = 1000

// monitorStates are the overall_state values a monitor can report, keyed by
// their normalized form (lowercase, spaces as underscores).
var monitorStates = map[string]bool{
	"alert": true, "warn": true, "ok": true, "no_data": true,
	"skipped": true, "ignored": true, "unknown": true,
}

// normalizeMonitorState lowercases a state and maps spaces to underscores, so
// "alert", "Alert", "No Data" and "no_data" compare equal.
func normalizeMonitorState(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), " ", "_")
}

// parseMonitorStatus validates a --status value and returns its normalized
// form, or a validation error (exit 3) for an unknown state.
func parseMonitorStatus(v string) (string, error) {
	n := normalizeMonitorState(v)
	if !monitorStates[n] {
		return "", &client.APIError{
			StatusCode: http.StatusBadRequest,
			Detail:     fmt.Sprintf("invalid --status %q", v),
			Hint:       "use one of: alert, warn, ok, no_data, skipped, ignored, unknown",
		}
	}
	return n, nil
}

// listMonitors fetches monitors. With limit > 0 it asks for one page of that
// size; with limit 0 it pages until the API returns a short page.
func listMonitors(ctx context.Context, c *client.Client, params url.Values, limit int) (json.RawMessage, error) {
	if limit > 0 {
		params.Set("page_size", strconv.Itoa(limit))
		return c.Get(ctx, "api/v1/monitor", params)
	}
	params.Set("page_size", strconv.Itoa(monitorsPageSize))
	var all []json.RawMessage
	for page := 0; ; page++ {
		params.Set("page", strconv.Itoa(page))
		data, err := c.Get(ctx, "api/v1/monitor", params)
		if err != nil {
			return nil, err
		}
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return data, nil
		}
		all = append(all, items...)
		if len(items) < monitorsPageSize {
			break
		}
	}
	if all == nil {
		all = []json.RawMessage{}
	}
	return json.Marshal(all)
}

var (
	monitorsTags   string
	monitorsStatus string
	monitorsQuery  string
	monitorsSort   string
)

func init() {
	rootCmd.AddCommand(monitorsCmd)
	monitorsCmd.AddCommand(monitorsListCmd)
	monitorsCmd.AddCommand(monitorsGetCmd)
	monitorsCmd.AddCommand(monitorsSearchCmd)
	monitorsCmd.AddCommand(monitorsMuteCmd)
	monitorsCmd.AddCommand(monitorsUnmuteCmd)
	monitorsCmd.AddCommand(monitorsDeleteCmd)

	monitorsListCmd.Flags().StringVar(&monitorsTags, "tags", "", "Filter by tags (e.g., env:production)")
	monitorsListCmd.Flags().StringVar(&monitorsStatus, "status", "", "Filter by status (alert, warn, ok, no_data)")

	monitorsSearchCmd.Flags().StringVar(&monitorsQuery, "query", "", "Search query (title, status, team, priority, tag, notification)")
	monitorsSearchCmd.Flags().StringVar(&monitorsSort, "sort", "", "Sort by field (title, status, id, type, created)")
}

var monitorsCmd = &cobra.Command{
	Use:   "monitors",
	Short: "Manage Datadog monitors",
}

var monitorsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List monitors",
	RunE: func(cmd *cobra.Command, args []string) error {
		status := ""
		if monitorsStatus != "" {
			var err error
			if status, err = parseMonitorStatus(monitorsStatus); err != nil {
				return err
			}
		}
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		params := url.Values{}
		if monitorsTags != "" {
			params.Set("monitor_tags", monitorsTags)
		}

		data, err := listMonitors(context.Background(), c, params, limitFlag)
		if err != nil {
			return err
		}

		// Filter by status client-side if requested
		if status != "" {
			data = filterByField(data, "overall_state", status)
		}

		return printData("monitors.list", data)
	},
}

var monitorsGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get a monitor by ID",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v1/monitor/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var monitorsSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search monitors with rich query syntax",
	Long: `Search monitors using Datadog's monitor search API.

Examples:
  ddx monitors search --query "status:alert"
  ddx monitors search --query "notification:slack-logs-team-ops"
  ddx monitors search --query "priority:p2 AND (title:cpu OR title:memory)"
  ddx monitors search --query "team:backend muted:false"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		params := url.Values{}
		if monitorsQuery != "" {
			params.Set("query", monitorsQuery)
		}
		if monitorsSort != "" {
			params.Set("sort", monitorsSort)
		}
		params.Set("per_page", strconv.Itoa(limitFlag))

		data, err := c.Get(context.Background(), "api/v1/monitor/search", params)
		if err != nil {
			return err
		}

		// Extract monitors array from search response
		var resp struct {
			Monitors json.RawMessage `json:"monitors"`
		}
		if json.Unmarshal(data, &resp) == nil && resp.Monitors != nil {
			data = resp.Monitors
		}

		return printData("monitors.search", data)
	},
}

var monitorsMuteCmd = &cobra.Command{
	Use:   "mute <id>",
	Short: "Mute a monitor",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		if dryRun() {
			emitf(cmd.OutOrStdout(), "--dry-run: would mute monitor %s, no changes made\n", args[0])
			return nil
		}
		if err := requireConfirm(fmt.Sprintf("muting monitor %s", args[0])); err != nil {
			return err
		}
		data, err := c.Post(context.Background(), "api/v1/monitor/"+url.PathEscape(args[0])+"/mute", nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var monitorsUnmuteCmd = &cobra.Command{
	Use:   "unmute <id>",
	Short: "Unmute a monitor",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Post(context.Background(), "api/v1/monitor/"+url.PathEscape(args[0])+"/unmute", nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var monitorsDeleteCmd = &cobra.Command{
	Use:   "delete <id>",
	Short: "Delete a monitor",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		if dryRun() {
			emitf(cmd.OutOrStdout(), "--dry-run: would delete monitor %s, no changes made\n", args[0])
			return nil
		}
		if err := requireConfirm(fmt.Sprintf("deleting monitor %s", args[0])); err != nil {
			return err
		}
		if err := c.Delete(context.Background(), "api/v1/monitor/"+url.PathEscape(args[0])); err != nil {
			return err
		}
		if !quietFlag {
			emitf(cmd.OutOrStdout(), "Monitor %s deleted\n", args[0])
		}
		return nil
	},
}

// filterByField filters a JSON array, keeping only objects whose string field
// matches value after state normalization (case-insensitive).
func filterByField(data json.RawMessage, field, value string) json.RawMessage {
	var items []map[string]any
	if json.Unmarshal(data, &items) != nil {
		return data
	}
	var filtered []map[string]any
	for _, item := range items {
		if v, ok := item[field]; ok {
			if s, ok := v.(string); ok && normalizeMonitorState(s) == normalizeMonitorState(value) {
				filtered = append(filtered, item)
			}
		}
	}
	if filtered == nil {
		filtered = []map[string]any{}
	}
	result, _ := json.Marshal(filtered)
	return result
}
