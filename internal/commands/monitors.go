package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nicolasacchi/ddx/internal/client"
)

// monitorsPageSize is the largest page of the monitor list.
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

// listMonitors fetches monitors page by page until it has limit of them (0 =
// all). Without a page number the API returns every monitor.
func listMonitors(c *client.Client, params url.Values, limit int) ([]json.RawMessage, error) {
	rows, _, err := readList(c, pagedList{
		name: "monitors", path: "api/v1/monitor", params: params,
		pageParam: "page", sizeParam: "page_size", maxSize: monitorsPageSize,
		rows: rowsOf,
	}, limit)
	return rows, err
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

		if status == "" {
			rows, err := listMonitors(c, params, limitFlag)
			if err != nil {
				return err
			}
			return printData("monitors.list", joinRows(rows))
		}

		// The API has no status filter: --limit applies to the matches, not to
		// the monitors read.
		rows, err := listMonitors(c, params, 0)
		if err != nil {
			return err
		}
		if rows, err = rowsOf(filterByState(joinRows(rows), status)); err != nil {
			return err
		}
		if limitFlag > 0 && len(rows) > limitFlag {
			noteListCut("monitors", limitFlag, len(rows))
			rows = rows[:limitFlag]
		}
		return printData("monitors.list", joinRows(rows))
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
  ddx monitors search --query "notification:slack-ops"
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
		rows, _, err := readList(c, pagedList{
			name: "monitors search", path: "api/v1/monitor/search", params: params,
			pageParam: "page", sizeParam: "per_page", totalPath: "metadata.total_count",
			rows: func(raw json.RawMessage) ([]json.RawMessage, error) { return rowsAt(raw, "monitors") },
		}, limitFlag)
		if err != nil {
			return err
		}
		return printData("monitors.search", joinRows(rows))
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

// filterByState filters a JSON array, keeping only objects whose overall_state
// matches value after state normalization (case-insensitive).
func filterByState(data json.RawMessage, value string) json.RawMessage {
	var items []map[string]any
	if json.Unmarshal(data, &items) != nil {
		return data
	}
	var filtered []map[string]any
	for _, item := range items {
		if v, ok := item["overall_state"]; ok {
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
