package commands

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(overviewCmd)
}

var overviewCmd = &cobra.Command{
	Use:   "overview",
	Short: "Parallel health snapshot across monitors, incidents, and errors",
	Long: `Fetch monitors in alert, active incidents, and top errors in parallel.

Examples:
  ddx overview
  ddx overview --from 1h`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		from, err := parseFrom()
		if err != nil {
			return err
		}
		to, err := parseTo()
		if err != nil {
			return err
		}

		result := map[string]any{}
		var mu sync.Mutex
		var wg sync.WaitGroup

		// Monitors in alert
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := c.Get(context.Background(), "api/v1/monitor", nil)
			if err != nil {
				mu.Lock()
				result["monitors_error"] = err.Error()
				mu.Unlock()
				return
			}
			alerting := filterByState(data, "Alert")
			warning := filterByState(data, "Warn")
			mu.Lock()
			result["monitors_alert"] = jsonLen(alerting)
			result["monitors_warn"] = jsonLen(warning)
			mu.Unlock()
		}()

		// Active incidents
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := c.Get(context.Background(), "api/v2/incidents/search?query=state:active", nil)
			if err != nil {
				mu.Lock()
				result["incidents_error"] = err.Error()
				mu.Unlock()
				return
			}
			// The rows are one page; total counts every match.
			_, total, err := irParseIncidentSearchPage(data)
			mu.Lock()
			if err != nil {
				result["incidents_error"] = err.Error()
			} else {
				result["active_incidents"] = total
			}
			mu.Unlock()
		}()

		// Error tracking top issues
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := overviewErrorsBody(from, to)
			data, err := c.PostRead(context.Background(), "api/v2/error-tracking/issues/search", body)
			if err != nil {
				mu.Lock()
				result["errors_error"] = err.Error()
				mu.Unlock()
				return
			}
			issues := extractData(data)
			mu.Lock()
			result["top_errors"] = overviewTopErrorCount(issues)
			mu.Unlock()
		}()

		// Log error count
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := map[string]any{
				"filter": map[string]any{
					"query": "status:error",
					"from":  timeToISO(from),
					"to":    timeToISO(to),
				},
				"compute": []map[string]any{
					{"aggregation": "count"},
				},
			}
			data, err := c.PostRead(context.Background(), "api/v2/logs/analytics/aggregate", body)
			if err != nil {
				mu.Lock()
				result["log_errors_error"] = err.Error()
				mu.Unlock()
				return
			}
			mu.Lock()
			var raw any
			if err := json.Unmarshal(data, &raw); err != nil {
				result["log_errors_error"] = "decode log aggregate: " + err.Error()
			} else {
				result["log_error_aggregate"] = raw
			}
			mu.Unlock()
		}()

		wg.Wait()

		out, _ := json.Marshal(result)
		return printData("", out)
	},
}

func jsonLen(data json.RawMessage) int {
	var arr []json.RawMessage
	if json.Unmarshal(data, &arr) == nil {
		return len(arr)
	}
	return 0
}

// overviewTopErrorsLimit is how many issues the overview reports. The
// error-tracking search schema has no limit field (it sorts by order_by,
// default TOTAL_COUNT), so the cap is applied client-side.
const overviewTopErrorsLimit = 5

// overviewErrorsBody builds the error-tracking issues search body: only the
// documented fields (query, from, to, persona=BACKEND, order_by=TOTAL_COUNT).
func overviewErrorsBody(from, to int64) map[string]any {
	body := irBuildIssueSearchBody("*", from, to, "BACKEND")
	attrs := body["data"].(map[string]any)["attributes"].(map[string]any)
	attrs["order_by"] = "TOTAL_COUNT"
	return body
}

// overviewTopErrorCount returns the number of issues, capped at
// overviewTopErrorsLimit.
func overviewTopErrorCount(issues json.RawMessage) int {
	n := jsonLen(issues)
	if n > overviewTopErrorsLimit {
		return overviewTopErrorsLimit
	}
	return n
}
