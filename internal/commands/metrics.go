package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nicolasacchi/ddx/internal/client"
	"github.com/spf13/cobra"
)

var (
	metricsQueries    []string
	metricsFormulas   []string
	metricsInterval   string
	metricsRaw        bool
	metricsCloudCost  bool
	metricsSummary    bool
	metricsNameFilter string
	metricsTagFilter  string
	metricsSubmitName string
	metricsSubmitVal  float64
	metricsSubmitTags string
	metricsCtxTags    bool
	metricsCtxAssets  bool
	metricsCtxScope   string

	// metrics-ergo package additions — flags below are new surface added on
	// top of the pre-existing metrics command tree. See metricsergo* helpers
	// further down for the pure logic behind them.
	metricsergoMetricHint  string
	metricsergoStrictTypes bool
)

func init() {
	rootCmd.AddCommand(metricsCmd)
	metricsCmd.AddCommand(metricsQueryCmd)
	metricsCmd.AddCommand(metricsListCmd)
	metricsCmd.AddCommand(metricsMetadataCmd)
	metricsCmd.AddCommand(metricsContextCmd)
	metricsCmd.AddCommand(metricsSubmitCmd)

	metricsQueryCmd.Flags().StringArrayVar(&metricsQueries, "queries", nil, "Metric queries (repeatable, e.g. --queries \"avg:a{*}\" --queries \"avg:b{*}\"; a single value may also comma-join multiple queries — split happens outside {}/()/quotes, so \"avg:a{x:1,y:2},avg:b{*}\" works). Alias: --query")
	aliasFlag(metricsQueryCmd, "query", "queries")
	metricsQueryCmd.Flags().StringArrayVar(&metricsFormulas, "formulas", nil, "Formula expressions (repeatable, e.g. --formulas \"query0 + query1\"; a single value may also comma-join multiple formulas — split happens outside {}/()/quotes, so \"anomalies(query0, \\\"basic\\\", 2)\" with an internal comma works). A metric that does not exist can count as 0: \"query0 / query1\" is 0, without a warning, when query0 is mistyped")
	metricsQueryCmd.Flags().StringVar(&metricsInterval, "interval", "", "Time bucket interval: milliseconds (e.g. 300000, back-compat), a Go duration (e.g. 90s, 1h30m), or day/week suffix (e.g. 1d, 2w)")
	metricsQueryCmd.Flags().BoolVar(&metricsRaw, "raw", false, "Not supported")
	removedFlag(metricsQueryCmd, "raw", "the output is already the unprocessed series, as JSON", "drop the flag; --summary gives min, max and average")
	metricsQueryCmd.Flags().BoolVar(&metricsCloudCost, "cloud-cost", false, "Query Cloud Cost Management data")
	metricsQueryCmd.Flags().BoolVar(&metricsSummary, "summary", false, "Return binned stats (min/max/avg per time bucket)")
	metricsQueryCmd.Flags().StringVar(&metricsergoMetricHint, "metric", "", "Shortcut for a single query: builds \"avg:<metric>{*}\" (mutually exclusive with --queries)")
	metricsQueryCmd.Flags().BoolVar(&metricsergoStrictTypes, "strict-types", false, "Error instead of warn when a sum: query targets a gauge metric")

	metricsListCmd.Flags().StringVar(&metricsNameFilter, "name-filter", "", "Only metrics whose name contains this text, ignoring case; * is a wildcard over the whole name (e.g., \"system.cpu\", \"system.*.idle\"). Alias: --query")
	aliasFlag(metricsListCmd, "query", "name-filter")
	metricsListCmd.Flags().StringVar(&metricsTagFilter, "tag-filter", "", "Tag filter (e.g., \"service:redis* AND host:prod-1\")")

	metricsContextCmd.Flags().BoolVar(&metricsCtxTags, "include-tags", true, "Include the tag values; --include-tags=false gives the tag names only")
	metricsContextCmd.Flags().BoolVar(&metricsCtxAssets, "include-assets", false, "Include related dashboards/monitors/SLOs")
	metricsContextCmd.Flags().StringVar(&metricsCtxScope, "scope-tags", "", "Pre-filter tags (comma-separated, e.g., env:prod,region:eu)")

	metricsSubmitCmd.Flags().StringVar(&metricsSubmitName, "metric", "", "Metric name (required)")
	metricsSubmitCmd.Flags().Float64Var(&metricsSubmitVal, "value", 0, "Metric value (required)")
	metricsSubmitCmd.Flags().StringVar(&metricsSubmitTags, "tags", "", "Comma-separated tags (e.g., env:prod,service:web)")
	mustRequireFlag(metricsSubmitCmd, "metric")
}

var metricsCmd = &cobra.Command{
	Use:   "metrics",
	Short: "Query, list, and submit metrics",
}

var metricsQueryCmd = &cobra.Command{
	Use:   "query",
	Short: "Query metrics with multi-query support and formulas",
	Long: `Query one or more metrics with optional formula expressions.

Examples:
  ddx metrics query --queries "avg:system.cpu.user{*}" --from 1h
  ddx metrics query --queries "avg:system.cpu.user{env:prod}" --queries "avg:system.cpu.system{env:prod}" --formulas "query0 + query1" --from 4h
  ddx metrics query --queries "avg:trace.servlet.request.hits{service:web}" --formulas 'anomalies(query0, "basic", 2)' --from 24h
  ddx metrics query --queries "avg:system.cpu.user{*} by {host}" --formulas 'top(query0, 10, "mean", "desc")'
  ddx metrics query --queries "avg:a{x:1,y:2},avg:b{*}" --from 1h   # comma-joined, split outside {}
  ddx metrics query --metric system.cpu.user --from 1h             # shortcut for avg:system.cpu.user{*}
  ddx metrics query --queries "avg:system.cpu.user{*}" --interval 1h --from 24h
  ddx metrics query --queries "sum:system.disk.used{*}" --strict-types --from 1h`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(metricsQueries) > 0 && metricsergoMetricHint != "" {
			return fmt.Errorf("--metric and --queries are mutually exclusive — drop --metric and express it as a --queries value instead")
		}
		if len(metricsQueries) == 0 && metricsergoMetricHint == "" {
			return fmt.Errorf("at least one of --queries or --metric is required")
		}

		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		var queryStrs []string
		if metricsergoMetricHint != "" {
			q := metricsergoBuildMetricQuery(metricsergoMetricHint)
			fmt.Fprintf(os.Stderr, "--metric interpreted as %s; use --queries for full control\n", q)
			queryStrs = []string{q}
		} else {
			queryStrs = splitQueriesTopLevel(metricsQueries)
		}

		if err := metricsergoCheckGaugeSums(c, queryStrs, metricsergoStrictTypes); err != nil {
			return err
		}

		intervalMillis, err := metricsergoParseIntervalMillis(metricsInterval)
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

		// Build query objects
		queries := make([]map[string]any, len(queryStrs))
		for i, q := range queryStrs {
			dataSource := "metrics"
			if metricsCloudCost {
				dataSource = "cloud_cost"
			}
			queries[i] = map[string]any{
				"name":        "query" + strconv.Itoa(i),
				"data_source": dataSource,
				"query":       q,
			}
		}

		body := map[string]any{
			"data": map[string]any{
				"type": "timeseries_request",
				"attributes": map[string]any{
					"from":    from * 1000,
					"to":      to * 1000,
					"queries": queries,
				},
			},
		}

		attrs := body["data"].(map[string]any)["attributes"].(map[string]any)

		formulaStrs := splitQueriesTopLevel(metricsFormulas)
		if len(formulaStrs) > 0 {
			formulas := make([]map[string]any, len(formulaStrs))
			for i, f := range formulaStrs {
				formulas[i] = map[string]any{"formula": f}
			}
			attrs["formulas"] = formulas
		}

		if intervalMillis > 0 {
			attrs["interval"] = intervalMillis
		}

		data, err := c.PostRead(context.Background(), "api/v2/query/timeseries", body)
		if err != nil {
			return err
		}

		// Cloud cost metrics are not in the metric metadata API.
		if !metricsCloudCost {
			explainEmptyMetrics(c, metricsWithoutData(data, queryStrs, formulaStrs))
		}

		if metricsSummary {
			data = computeMetricsSummary(data)
		}

		return printData("", data)
	},
}

// computeMetricsSummary reduces each series to its min, max, average and the
// value per interval. Intervals without a point are left out, not counted as 0.
func computeMetricsSummary(data json.RawMessage) json.RawMessage {
	// Datadog timeseries v2 response: attributes.times[], attributes.values[][], attributes.series[]
	var resp struct {
		Data struct {
			Attributes struct {
				Times  []int64      `json:"times"`
				Values [][]*float64 `json:"values"` // null = no point in the interval
				Series []struct {
					QueryIndex int      `json:"query_index"`
					GroupTags  []string `json:"group_tags"`
					Unit       []struct {
						Name string `json:"name"`
					} `json:"unit"`
				} `json:"series"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &resp) != nil {
		return data
	}

	attrs := resp.Data.Attributes
	summaries := []map[string]any{}

	for i, series := range attrs.Series {
		if i >= len(attrs.Values) {
			continue
		}
		var min, max, sum float64
		count := 0
		buckets := []map[string]any{}
		for j, p := range attrs.Values[i] {
			if p == nil {
				continue
			}
			v := *p
			if count == 0 || v < min {
				min = v
			}
			if count == 0 || v > max {
				max = v
			}
			sum += v
			count++

			bucket := map[string]any{"value": v}
			if j < len(attrs.Times) {
				bucket["time"] = time.Unix(attrs.Times[j]/1000, 0).UTC().Format(time.RFC3339)
			}
			buckets = append(buckets, bucket)
		}
		if count == 0 {
			continue
		}

		s := map[string]any{
			"query_index": series.QueryIndex,
			"points":      count,
			"overall": map[string]any{
				"min": min,
				"max": max,
				"avg": sum / float64(count),
			},
		}
		if len(series.GroupTags) > 0 {
			s["group_tags"] = series.GroupTags
		}
		if len(series.Unit) > 0 && series.Unit[0].Name != "" {
			s["unit"] = series.Unit[0].Name
		}

		s["buckets"] = buckets

		summaries = append(summaries, s)
	}

	out, _ := json.Marshal(summaries)
	return out
}

var metricsListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"search"},
	Short:   "List available metrics",
	Long: `List the metrics that reported in the last 24 hours, or since --from (at most
60 days ago). The list always runs until now: --to is ignored.

--name-filter is applied to the complete list, before --limit.

Examples:
  ddx metrics list --name-filter system.cpu
  ddx metrics list --name-filter "system.*.idle" --limit 0
  ddx metrics list --tag-filter "service:redis* AND host:prod-1"
  ddx metrics list --name-filter batch --from 7d`,
	Args: func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return fmt.Errorf("%q takes no argument; to filter by name use --query %q", cmd.CommandPath(), args[0])
		}
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		window, err := metricsListWindowSeconds()
		if err != nil {
			return err
		}
		data, total, more, err := fetchMetricsList(c, metricsNameFilter, metricsTagFilter, window, limitFlag)
		if err != nil {
			return err
		}
		if more && !quietFlag {
			if metricsNameFilter != "" {
				emitf(os.Stderr, "metrics: showing %d of %d matches; raise --limit (0 = all)\n", limitFlag, total)
			} else {
				emitf(os.Stderr, "metrics: showing %d, more exist; raise --limit (0 = all) or use --name-filter\n", min(total, limitFlag))
			}
		}
		return printData("metrics.list", data)
	},
}

var metricsMetadataCmd = &cobra.Command{
	Use:   "metadata <metric-name>",
	Short: "Get metric metadata (type, unit, description)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v1/metrics/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var metricsContextCmd = &cobra.Command{
	Use:   "context <metric-name>",
	Short: "Get metric context: tags, dimensions, related assets",
	Long: `Get detailed context for a metric including available tags and related assets.

Examples:
  ddx metrics context system.cpu.user
  ddx metrics context system.cpu.user --include-tags=false   # tag names without values
  ddx metrics context system.cpu.user --include-assets
  ddx metrics context system.cpu.user --scope-tags "env:prod,region:eu"`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		result := map[string]any{"metric": args[0]}

		// Fetch tags
		params := url.Values{}
		if !metricsCtxTags {
			params.Set("filter[include_tag_values]", "false")
		}
		if metricsCtxScope != "" {
			for _, tag := range strings.Split(metricsCtxScope, ",") {
				params.Add("filter[tags]", strings.TrimSpace(tag))
			}
		}
		tags, tagsErr := c.Get(context.Background(), "api/v2/metrics/"+url.PathEscape(args[0])+"/all-tags", params)
		if tagsErr == nil {
			var tagData any
			if tagsErr = json.Unmarshal(tags, &tagData); tagsErr == nil {
				result["tags"] = tagData
			}
		}
		if tagsErr != nil {
			// Nothing else to show: fail (wrong metric name, missing scope)
			// instead of printing a bare {"metric": ...} with exit 0.
			if !metricsCtxAssets {
				return tagsErr
			}
			result["tags_error"] = tagsErr.Error()
		}

		// Fetch related assets if requested
		if metricsCtxAssets {
			assets, assetsErr := c.Get(context.Background(), "api/v2/metrics/"+url.PathEscape(args[0])+"/assets", nil)
			if assetsErr == nil {
				var assetData any
				if assetsErr = json.Unmarshal(assets, &assetData); assetsErr == nil {
					result["related_assets"] = assetData
				}
			}
			if assetsErr != nil {
				if tagsErr != nil {
					return tagsErr // both lookups failed
				}
				result["related_assets_error"] = assetsErr.Error()
			}
		}

		out, _ := json.Marshal(result)
		return printData("", out)
	},
}

// metricsSubmitBody builds the v2 series intake payload for one gauge point.
// v2 points are {"timestamp","value"} objects with an explicit POSIX timestamp
// in seconds (the v1 [[ts, value]] tuples and "0 means now" do not apply), and
// type 3 is gauge (0 is "unspecified").
func metricsSubmitBody(name string, value float64, tags []string, nowUnix int64) map[string]any {
	series := map[string]any{
		"metric": name,
		"type":   3, // gauge
		"points": []map[string]any{
			{"timestamp": nowUnix, "value": value},
		},
	}
	if len(tags) > 0 {
		series["tags"] = tags
	}
	return map[string]any{"series": []map[string]any{series}}
}

var metricsSubmitCmd = &cobra.Command{
	Use:   "submit",
	Short: "Submit a custom metric data point",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		if dryRun() {
			emitf(cmd.OutOrStdout(), "--dry-run: would submit metric %q=%v, no data sent\n", metricsSubmitName, metricsSubmitVal)
			return nil
		}
		if err := requireConfirm(fmt.Sprintf("submitting metric %q", metricsSubmitName)); err != nil {
			return err
		}

		var tags []string
		if metricsSubmitTags != "" {
			tags = strings.Split(metricsSubmitTags, ",")
		}

		body := metricsSubmitBody(metricsSubmitName, metricsSubmitVal, tags, time.Now().Unix())

		data, err := c.Post(context.Background(), "api/v2/series", body)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

// --- metrics-ergo helpers -------------------------------------------------
//
// Pure parsing/extraction logic backing the query-ergonomics flags above
// (--metric, --interval, --strict-types) lives below, each covered by
// metrics_ergo_test.go.

var (
	// metricsergoAllDigitsRe matches an --interval value that is only digits,
	// preserving back-compat with the old IntVar-milliseconds flag.
	metricsergoAllDigitsRe = regexp.MustCompile(`^[0-9]+$`)

	// metricsergoDayWeekRe matches an --interval value using the "d"/"w"
	// suffixes that time.ParseDuration does not understand (e.g. "1d", "2w",
	// "1.5d").
	metricsergoDayWeekRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(d|w)$`)

	// metricsergoSumPrefixRe extracts the metric name from a query whose
	// aggregator is "sum:" — everything up to (but not including) the first
	// "{", so "by {tag}" clauses and scope filters are excluded.
	metricsergoSumPrefixRe = regexp.MustCompile(`^sum:([^{]+)`)
)

// metricsergoParseIntervalMillis parses the --interval flag into
// milliseconds. An all-digit string is treated as already-milliseconds
// (back-compat with the previous IntVar flag). Otherwise it accepts Go
// duration syntax (e.g. "90s", "1h30m") plus "d"/"w" suffixes for days/weeks
// that time.ParseDuration doesn't support. An empty string means "no
// interval" and returns 0, nil.
func metricsergoParseIntervalMillis(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}

	if metricsergoAllDigitsRe.MatchString(s) {
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, fmt.Errorf("invalid --interval %q: %w", s, err)
		}
		return n, nil
	}

	if d, err := time.ParseDuration(s); err == nil {
		return int(d.Milliseconds()), nil
	}

	if d, ok := metricsergoParseDayWeekDuration(s); ok {
		return int(d.Milliseconds()), nil
	}

	return 0, fmt.Errorf("invalid --interval %q: accepted forms are milliseconds (e.g. 300000), a Go duration (e.g. 90s, 1h30m), or a day/week suffix (e.g. 1d, 2w)", s)
}

// metricsergoParseDayWeekDuration parses a "<number>d" or "<number>w"
// duration string. It returns ok=false when s doesn't match that shape.
func metricsergoParseDayWeekDuration(s string) (time.Duration, bool) {
	m := metricsergoDayWeekRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	num, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	unit := 24 * time.Hour
	if m[2] == "w" {
		unit = 7 * 24 * time.Hour
	}
	return time.Duration(num * float64(unit)), true
}

// metricsergoBuildMetricQuery builds the shorthand query used by --metric.
func metricsergoBuildMetricQuery(metric string) string {
	return "avg:" + metric + "{*}"
}

// metricsergoSumMetricName extracts the metric name from a query whose
// aggregator is "sum:" (e.g. "sum:system.disk.used{*} by {host}" ->
// "system.disk.used"). ok is false when the query's aggregator isn't
// "sum:", or when "sum:" is followed by nothing but a "{" (no metric name).
func metricsergoSumMetricName(query string) (name string, ok bool) {
	m := metricsergoSumPrefixRe.FindStringSubmatch(query)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

// metricsergoCheckGaugeSums warns (or, with strict=true, errors) when a
// query's aggregator is sum: applied to a gauge metric: sum: performs a
// temporal rollup that inflates gauge values (often by an order of magnitude or more). Metadata lookups are
// best-effort — a failed lookup is silently ignored so a metadata hiccup
// never blocks the underlying query.
func metricsergoCheckGaugeSums(c *client.Client, queries []string, strict bool) error {
	for _, q := range queries {
		name, ok := metricsergoSumMetricName(q)
		if !ok || name == "" {
			continue
		}

		data, err := c.Get(context.Background(), "api/v1/metrics/"+url.PathEscape(name), nil)
		if err != nil {
			continue
		}
		var meta struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &meta) != nil {
			continue
		}
		if meta.Type != "gauge" {
			continue
		}

		msg := fmt.Sprintf("%s: sum: on a gauge applies a sum temporal rollup and inflates results - use avg:/max:, or as_count() on counters", name)
		if strict {
			return fmt.Errorf("%s", msg)
		}
		fmt.Fprintln(os.Stderr, "warning: "+msg)
	}
	return nil
}
