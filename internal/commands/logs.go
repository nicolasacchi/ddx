package commands

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var (
	logsQuery       string
	logsSort        string
	logsStorage     string
	logsCompute     string
	logsGroupBy     []string
	logsAggSort     string
	logsPatterns    bool
	logsExtraFields string
)

func init() {
	rootCmd.AddCommand(logsCmd)
	logsCmd.AddCommand(logsSearchCmd)
	logsCmd.AddCommand(logsAggregateCmd)

	logsSearchCmd.Flags().StringVar(&logsQuery, "query", "*", "Datadog search query")
	logsSearchCmd.Flags().StringVar(&logsSort, "sort", "-timestamp", "Sort order: timestamp or -timestamp")
	logsSearchCmd.Flags().StringVar(&logsStorage, "storage", "", "Storage tier: indexes, flex, online-archives")
	logsSearchCmd.Flags().BoolVar(&logsPatterns, "patterns", false, "Not supported by the Datadog API")
	mustHideFlag(logsSearchCmd, "patterns")
	logsSearchCmd.Flags().StringVar(&logsExtraFields, "extra-fields", "", "Not supported by the Datadog API")
	mustHideFlag(logsSearchCmd, "extra-fields")

	logsAggregateCmd.Flags().StringVar(&logsQuery, "query", "*", "Datadog search query")
	logsAggregateCmd.Flags().StringVar(&logsCompute, "compute", "count", "Aggregation: count, or avg|sum|min|max|median|cardinality|pc75|pc90|pc95|pc98|pc99 of a field, e.g. pc95(@duration)")
	logsAggregateCmd.Flags().StringArrayVar(&logsGroupBy, "group-by", nil, "Field(s) to group by: comma list, repeatable (e.g., service or \"service,@http.status_code\")")
	logsAggregateCmd.Flags().StringVar(&logsAggSort, "sort", "-value", aggregateSortUsage)
}

var logsCmd = &cobra.Command{
	Use:   "logs",
	Short: "Search and analyze logs",
}

var logsSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search logs with Datadog query syntax",
	Long: `Search logs using Datadog query syntax.

Examples:
  ddx logs search --query "status:error" --from 1h
  ddx logs search --query "service:web kube_namespace:prod" --from 4h
  ddx logs search --query "@http.status_code:500" --from 24h --limit 20`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("extra-fields") {
			return validationError("--extra-fields is not supported: the Datadog logs API has no such parameter",
				`drop the flag; every log already carries all its custom attributes under attributes.attributes (list their names with --jq "0.attributes.attributes.@keys")`)
		}
		if logsPatterns {
			return validationError("--patterns is not supported: the Datadog logs API has no such parameter",
				"group logs by a field with \"ddx logs aggregate --group-by\", or use the Patterns view of the Log Explorer")
		}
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

		body := map[string]any{
			"filter": map[string]any{
				"query": logsQuery,
				"from":  strconv.FormatInt(from*1000, 10), // milliseconds
				"to":    strconv.FormatInt(to*1000, 10),
			},
			"sort": logsSort,
			"page": map[string]any{
				"limit": pageLimit(),
			},
		}

		if logsStorage != "" {
			body["filter"].(map[string]any)["storage_tier"] = logsStorage
		}

		data, err := c.PostRead(context.Background(), "api/v2/logs/events/search", body)
		if err != nil {
			return explainLogQueryError(err, logsQuery, doubleColonHint)
		}

		// Show explorer URL in verbose mode
		if verboseFlag {
			explorerURL := buildExplorerURL(c.AppURL(), "logs", logsQuery, from, to)
			emitln(cmd.ErrOrStderr(), "Explorer:", explorerURL)
		}

		logs := extractWithMeta(data, "logs")
		return printData("logs.search", logs)
	},
}

var logsAggregateCmd = &cobra.Command{
	Use:   "aggregate",
	Short: "Aggregate logs with server-side grouping",
	Long: `Aggregate logs with server-side compute and grouping.

Examples:
  ddx logs aggregate --query "status:error" --compute "count" --group-by "service" --from 1h
  ddx logs aggregate --query "service:web" --compute "avg(@duration)" --group-by "@http.status_code" --from 4h
  ddx logs aggregate --query "service:web" --compute "pc95(@duration)" --group-by "service,status"

--group-by takes a comma list and is repeatable: --group-by "a,b" and
--group-by a --group-by b are the same. --limit applies to each field, and with
several fields the limits may multiply to at most 10000 groups.

Groups come highest --compute value first, so --limit 10 is the top 10. With
several fields each level is ranked on its own: the top values of the first
field and, inside each of them, the top values of the second. --sort value
gives the lowest first; --sort name and -name order by name instead.

For several aggregates in one call, use "ddx logs sql":
  ddx logs sql "SELECT service, COUNT(*), AVG(@duration) FROM logs GROUP BY service"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		groupBy, err := aggregateGroupByFromFlags(logsGroupBy, logsAggSort, logsCompute)
		if err != nil {
			return err
		}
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

		fromISO := timeToISO(from)
		toISO := timeToISO(to)

		body := map[string]any{
			"filter": map[string]any{
				"query": logsQuery,
				"from":  fromISO,
				"to":    toISO,
			},
			"compute": []map[string]any{aggregateCompute(logsCompute)},
		}

		if len(groupBy) > 0 {
			body["group_by"] = groupBy
		}

		data, err := c.PostRead(context.Background(), "api/v2/logs/analytics/aggregate", body)
		if err != nil {
			return explainLogQueryError(err, logsQuery, doubleColonHint)
		}
		noteGroupsAtLimit(data, groupLimits(groupBy), "--limit")

		return printData("", data)
	},
}

func timeToISO(unix int64) string {
	return time.Unix(unix, 0).UTC().Format(time.RFC3339)
}

func splitComma(s string) []string {
	var result []string
	for _, part := range strings.Split(s, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// extractData unwraps {"data": [...]} from Datadog v2 API responses.
func extractData(raw json.RawMessage) json.RawMessage {
	var wrapper struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &wrapper) == nil && wrapper.Data != nil {
		return wrapper.Data
	}
	return raw
}
