package commands

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/nicolasacchi/ddx/internal/client"
)

const emptyMetricMaxLookups = 10

// emptyMetricLookupTimeout bounds all the lookups of one command together,
// retries included. A variable so that tests can lower it.
var emptyMetricLookupTimeout = 5 * time.Second

var (
	// queryMetricRe matches a metric name: the word right before a "{". What
	// precedes it (aggregator, function, arithmetic) ends in one of :(,+-*/ or
	// a space.
	queryMetricRe = regexp.MustCompile(`(?:^|[\s:(,+\-*/}])([A-Za-z][A-Za-z0-9_.\-]*)\{`)
	formulaRefRe  = regexp.MustCompile(`\bquery(\d+)\b`)
)

// metricNamesOfQuery returns the distinct metric names of a metric query, in
// order: "sum:a{*}/sum:b{*} by {host}" → a, b.
func metricNamesOfQuery(query string) []string {
	var names []string
	for _, m := range queryMetricRe.FindAllStringSubmatch(query, -1) {
		if m[1] != "by" && !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	return names
}

// metricsWithoutData returns the metrics behind the queries (or, when there
// are formulas, behind the formulas) that came back with no value at all.
func metricsWithoutData(resp json.RawMessage, queries, formulas []string) []string {
	var body struct {
		Data struct {
			Attributes struct {
				Series []struct {
					QueryIndex int `json:"query_index"`
				} `json:"series"`
				Values [][]*float64 `json:"values"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if json.Unmarshal(resp, &body) != nil {
		return nil
	}
	hasData := map[int]bool{}
	for i, s := range body.Data.Attributes.Series {
		if i < len(body.Data.Attributes.Values) &&
			slices.ContainsFunc(body.Data.Attributes.Values[i], func(v *float64) bool { return v != nil }) {
			hasData[s.QueryIndex] = true
		}
	}
	return metricsBehindEmpty(hasData, queries, formulas)
}

// scalarMetricsWithoutData is metricsWithoutData for the flattened rows of a
// scalar query, which name their query ("query0") or repeat their formula.
func scalarMetricsWithoutData(rows []map[string]any, queries, formulas []string) []string {
	names := formulas
	if len(names) == 0 {
		names = make([]string, len(queries))
		for i := range queries {
			names[i] = "query" + strconv.Itoa(i)
		}
	}
	hasData := map[int]bool{}
	for _, row := range rows {
		if row["value"] == nil {
			continue
		}
		known := false
		for i, name := range names {
			if row["name"] == name {
				hasData[i], known = true, true
			}
		}
		if !known {
			return nil // a value of unknown origin: claim nothing
		}
	}
	return metricsBehindEmpty(hasData, queries, formulas)
}

// metricsBehindEmpty returns the metrics of the queries, or with formulas of the
// queries that they refer to, whose index is not in hasData.
func metricsBehindEmpty(hasData map[int]bool, queries, formulas []string) []string {
	var empty []string // the queries to look at
	if len(formulas) == 0 {
		for i, q := range queries {
			if !hasData[i] {
				empty = append(empty, q)
			}
		}
	}
	// With formulas, query_index counts the formulas, not the queries.
	for i, f := range formulas {
		if hasData[i] {
			continue
		}
		for _, ref := range formulaRefRe.FindAllStringSubmatch(f, -1) {
			if n, err := strconv.Atoi(ref[1]); err == nil && n < len(queries) {
				empty = append(empty, queries[n])
			}
		}
	}

	var names []string
	for _, q := range empty {
		for _, name := range metricNamesOfQuery(q) {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// explainEmptyMetrics says on stderr why the metrics in names came back empty: a
// metric that does not exist answers exactly like one without data. The
// metadata endpoint tells them apart (404). A lookup that fails in any other
// way says nothing, and never fails the command.
func explainEmptyMetrics(c *client.Client, names []string) {
	if len(names) > emptyMetricMaxLookups {
		names = names[:emptyMetricMaxLookups]
	}
	ctx, cancel := context.WithTimeout(context.Background(), emptyMetricLookupTimeout)
	defer cancel()
	for _, name := range names {
		_, err := c.Get(ctx, "api/v1/metrics/"+url.PathEscape(name), nil)
		var apiErr *client.APIError
		switch {
		case err == nil:
			if !quietFlag {
				emitf(os.Stderr, "note: no data for %q: the metric exists, so check the filter and --from/--to\n", name)
			}
		case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound:
			emitf(os.Stderr, "warning: Datadog has no metric named %q: the empty result is not a zero; look for the name with \"ddx metrics list --name-filter TEXT\"\n", name)
		}
	}
}
