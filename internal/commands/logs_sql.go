package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/nicolasacchi/ddx/internal/sqlparse"
	"github.com/spf13/cobra"
)

var (
	logsSQLExtraCols string
	logsSQLQuery     string
)

func init() {
	logsCmd.AddCommand(logsSQLCmd)
	logsSQLCmd.Flags().StringVar(&logsSQLExtraCols, "extra-columns", "", "Not supported by the Datadog API")
	mustHideFlag(logsSQLCmd, "extra-columns")
	logsSQLCmd.Flags().StringVar(&logsSQLQuery, "query", "", "The SQL, instead of the argument")
	mustHideFlag(logsSQLCmd, "query")
}

var logsSQLCmd = &cobra.Command{
	Use:   "sql <query>",
	Short: "Query logs with SQL syntax",
	Long: `Run SQL queries against logs. Translates SQL to the Datadog aggregate API.

Supported: SELECT with COUNT/AVG/SUM/MIN/MAX (multiple allowed), WHERE, GROUP BY,
           HAVING, ORDER BY, LIMIT, IN, LIKE, DATE_TRUNC.
Not supported: JOIN, subqueries, window functions.

Groups come highest first by the first aggregate; ORDER BY picks another
aggregate, a GROUP BY field, or ASC (DESC is the default, unlike standard SQL).
It takes one key. LIMIT applies to each GROUP BY field and is 10 when omitted;
a stderr note (not with --quiet) says when a field reached it. A query with a
part that is not understood (NULLS LAST, an expression, OFFSET) exits 3 and is
not sent.

Examples:
  ddx logs sql "SELECT COUNT(*) FROM logs WHERE status = 'error'" --from 1h
  ddx logs sql "SELECT service, COUNT(*) FROM logs WHERE status = 'error' GROUP BY service LIMIT 10" --from 1h
  ddx logs sql "SELECT service, COUNT(*), AVG(@duration) FROM logs GROUP BY service" --from 1h
  ddx logs sql "SELECT service, COUNT(*) FROM logs GROUP BY service HAVING COUNT(*) > 100" --from 1h

WHERE translation:
  field = 'value'     →  field:value
  field > N           →  field:>N
  field IN ('a','b')  →  field:(a OR b)
  field LIKE '%a b%'  →  field:*a\ b*    (_ is a plain character; in message
                         a % does not match across words)
  field = 'a b'       →  field:"a b"
  a = 'x' AND b = 'y' → a:x b:y
AND binds tighter than OR; parentheses group.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if !cmd.Flags().Changed("query") {
			return cobra.ExactArgs(1)(cmd, args)
		}
		if len(args) > 0 {
			return fmt.Errorf("give the SQL as the argument or with --query, not both; log filters go in its WHERE clause")
		}
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		query := logsSQLQuery
		if len(args) > 0 {
			query = args[0]
		}
		if cmd.Flags().Changed("extra-columns") {
			return validationError("--extra-columns is not supported: the Datadog aggregate API has no such parameter",
				"drop the flag and name the attribute in the query, e.g. AVG(@duration); it must be indexed as a facet or measure")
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

		// Parse SQL
		parsed, err := sqlparse.Parse(query)
		if err != nil {
			return validationError("SQL parse error: "+err.Error(),
				"clause order: SELECT, FROM, WHERE, GROUP BY, HAVING, ORDER BY <one key> [ASC|DESC], LIMIT n; no expressions, table aliases, NULLS FIRST/LAST or OFFSET")
		}
		if !quietFlag {
			for _, note := range parsed.Notes {
				emitf(os.Stderr, "note: %s\n", note)
			}
		}

		// Extract all aggregates
		aggs := parsed.Aggregates()
		if len(aggs) == 0 {
			return fmt.Errorf("query must include an aggregate function (COUNT, AVG, SUM, MIN, MAX).\n" +
				"For raw log search, use: ddx logs search --query \"...\"")
		}

		// Build compute — support multiple aggregates
		var computes []map[string]any
		for _, agg := range aggs {
			computes = append(computes, sqlCompute(agg))
		}

		// Build filter
		filter := parsed.Filter
		if filter == "" {
			filter = "*"
		}

		body := map[string]any{
			"filter": map[string]any{
				"query": filter,
				"from":  timeToISO(from),
				"to":    timeToISO(to),
			},
			"compute": computes,
		}

		// Build group_by from parsed GROUP BY (or plain SELECT fields)
		groupByFields := parsed.GroupBy
		if len(groupByFields) == 0 {
			groupByFields = parsed.PlainFields()
		}

		sortFor, err := sqlGroupSort(parsed, computes[0], groupByFields)
		if err != nil {
			return err
		}

		var groupBy []map[string]any
		if len(groupByFields) > 0 {
			for _, field := range groupByFields {
				// DATE_TRUNC_hour → timeseries with interval
				if strings.HasPrefix(field, "DATE_TRUNC_") {
					unit := strings.TrimPrefix(field, "DATE_TRUNC_")
					interval := dateTruncInterval(unit)
					// Add timeseries compute type
					for i := range computes {
						computes[i]["type"] = "timeseries"
						computes[i]["interval"] = interval
					}
					continue // Skip adding as group_by facet
				}
				gb := map[string]any{
					"facet": field,
					"sort":  sortFor(field),
				}
				if parsed.Limit > 0 {
					gb["limit"] = parsed.Limit
				}
				groupBy = append(groupBy, gb)
			}
			if len(groupBy) > 0 {
				body["group_by"] = groupBy
			}
		}

		data, err := c.PostRead(context.Background(), "api/v2/logs/analytics/aggregate", body)
		if err != nil {
			return explainLogQueryError(err, filter, doubleColonSQLHint)
		}

		noteGroupsAtLimit(data, groupLimits(groupBy), "LIMIT")

		// Apply HAVING filter client-side
		if parsed.HavingOp != "" {
			data = applyHaving(data, parsed.HavingOp, parsed.HavingValue)
		}

		// Show explorer URL
		if verboseFlag {
			explorerURL := buildExplorerURL(c.AppURL(), "logs", filter, from, to)
			emitln(cmd.ErrOrStderr(), "Explorer:", explorerURL)
		}

		return printData("", data)
	},
}

// sqlCompute is the compute entry of an aggregate column.
func sqlCompute(agg sqlparse.Column) map[string]any {
	compute := map[string]any{"aggregation": agg.Aggregate}
	if agg.Metric != "" && agg.Metric != "*" {
		compute["metric"] = agg.Metric
	}
	return compute
}

// sqlGroupSort translates ORDER BY into the sort of each group_by facet.
// Without ORDER BY, groups come highest first by the first aggregate. An
// aggregate key sorts every facet by that value; a facet key sorts that facet
// by name and leaves the others on the default. A time bucket cannot be
// sorted: the API returns the points of a series in time order.
func sqlGroupSort(q *sqlparse.ParsedQuery, first map[string]any, groupBy []string) (func(facet string) map[string]any, error) {
	byFirst := func(string) map[string]any { return measureSort(first, "desc") }
	if len(q.OrderBy) == 0 {
		return byFirst, nil
	}
	if len(q.OrderBy) > 1 {
		return nil, validationError("ORDER BY takes one key: the aggregate API cannot sort by several", "keep the first key only")
	}
	key := q.OrderBy[0]
	col := key.Column
	if col.Aggregate == "" && !slices.Contains(groupBy, col.Field) {
		// Not a grouped field: it may be the alias of a SELECT column.
		for _, c := range q.Columns {
			if c.Alias != "" && strings.EqualFold(c.Alias, col.Field) {
				col = c
				break
			}
		}
	}
	timeBuckets := slices.ContainsFunc(groupBy, func(f string) bool { return strings.HasPrefix(f, "DATE_TRUNC_") })
	switch {
	case col.Aggregate != "":
		compute := sqlCompute(col)
		return func(string) map[string]any { return measureSort(compute, key.Order) }, nil
	case strings.HasPrefix(col.Field, "DATE_TRUNC_") || timeBuckets && col.Field == "timestamp":
		return byFirst, nil
	case slices.Contains(groupBy, col.Field), slices.Contains(groupBy, key.Column.Field):
		return func(facet string) map[string]any {
			if facet == col.Field || facet == key.Column.Field {
				return nameSort(key.Order)
			}
			return byFirst(facet)
		}, nil
	}
	return nil, validationError(fmt.Sprintf("cannot ORDER BY %q", key.Column.Field),
		"order by an aggregate such as COUNT(*), a GROUP BY field, or the alias or position of a SELECT column")
}

// applyHaving filters aggregate buckets by a threshold on the first compute value.
func applyHaving(data json.RawMessage, op string, threshold float64) json.RawMessage {
	var resp struct {
		Data struct {
			Buckets []map[string]any `json:"buckets"`
		} `json:"data"`
		Meta json.RawMessage `json:"meta"`
	}
	if json.Unmarshal(data, &resp) != nil || len(resp.Data.Buckets) == 0 {
		return data
	}

	var filtered []map[string]any
	for _, bucket := range resp.Data.Buckets {
		computes, ok := bucket["computes"].(map[string]any)
		if !ok {
			continue
		}
		// Get first compute value (c0)
		val, ok := computes["c0"].(float64)
		if !ok {
			continue
		}
		if matchesHaving(val, op, threshold) {
			filtered = append(filtered, bucket)
		}
	}

	result := map[string]any{
		"data": map[string]any{"buckets": filtered},
		"meta": resp.Meta,
	}
	out, _ := json.Marshal(result)
	return out
}

func dateTruncInterval(unit string) int {
	switch unit {
	case "minute":
		return 60000
	case "hour":
		return 3600000
	case "day":
		return 86400000
	case "week":
		return 604800000
	default:
		return 3600000 // default to hour
	}
}

func matchesHaving(val float64, op string, threshold float64) bool {
	switch op {
	case ">":
		return val > threshold
	case ">=":
		return val >= threshold
	case "<":
		return val < threshold
	case "<=":
		return val <= threshold
	case "=":
		return val == threshold
	case "!=":
		return val != threshold
	}
	return true
}
