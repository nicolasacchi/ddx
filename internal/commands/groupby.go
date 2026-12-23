package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/nicolasacchi/ddx/internal/client"
)

// maxAggregateGroups is the API's ceiling on the groups one aggregate call may
// generate: the product of the limits of all its group_by entries.
const maxAggregateGroups = 10000

// validationError is a client-side "bad arguments" error (exit 3), raised
// before any request is sent.
func validationError(detail, hint string) error {
	return &client.APIError{Kind: "validation", Detail: detail, Hint: hint}
}

// splitGroupBy turns the values of a repeatable --group-by flag, each of which
// may also be a comma list, into one entry per facet. An empty value means no
// grouping; an empty entry inside a list is an error, not silently dropped.
func splitGroupBy(vals []string) ([]string, error) {
	var out []string
	for _, v := range vals {
		if strings.TrimSpace(v) == "" {
			continue
		}
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				return nil, validationError(fmt.Sprintf("invalid --group-by %q: empty field in the list", v), "")
			}
			out = append(out, part)
		}
	}
	return out, nil
}

// aggregateGroupBy builds the group_by entries of the logs and RUM aggregate
// APIs, one per facet. The limit applies to each facet: with two facets, up to
// limit values of the first and, for each of them, up to limit of the second.
// sort decides which values are kept, for every facet: see aggregateSort.
//
// The API rejects a request whose limits multiply to more than
// maxAggregateGroups. With several facets, an explicit limit over that ceiling
// is a validation error; a default limit, or 0 ("all"), is lowered to the
// largest value that fits, and note (when not empty) says so.
func aggregateGroupBy(facets []string, limit int, explicit bool, sort map[string]any) (groupBy []map[string]any, note string, err error) {
	if n := len(facets); n > 1 {
		most := maxLimitPerFacet(n)
		if limit > most && explicit {
			return nil, "", validationError(
				fmt.Sprintf("--limit %d is too high for %d --group-by fields: it applies to each field and the API allows %d groups in total", limit, n, maxAggregateGroups),
				fmt.Sprintf("use --limit %d or lower", most))
		}
		if limit == 0 || limit > most {
			limit = most
			note = fmt.Sprintf("--limit set to %d per field: the API allows %d groups in total across %d --group-by fields", most, maxAggregateGroups, n)
		}
	}
	for _, f := range facets {
		groupBy = append(groupBy, map[string]any{
			"facet": f,
			"limit": limit,
			"sort":  sort,
		})
	}
	return groupBy, note, nil
}

// aggregateSortUsage is the help of --sort on logs aggregate and rum aggregate.
const aggregateSortUsage = "Which groups come first, and are kept by --limit: -value (highest --compute value), value (lowest), name (A to Z), -name (Z to A)"

// aggregateCompute parses a --compute value, "count" or "avg(@field)", into a
// compute entry of the aggregate APIs.
func aggregateCompute(spec string) map[string]any {
	if idx := strings.IndexByte(spec, '('); idx > 0 && strings.HasSuffix(spec, ")") {
		return map[string]any{"aggregation": spec[:idx], "metric": spec[idx+1 : len(spec)-1]}
	}
	return map[string]any{"aggregation": spec}
}

// measureSort sorts groups by a computed value, the one compute describes.
// The type is required: without it the API sorts by name.
func measureSort(compute map[string]any, order string) map[string]any {
	sort := map[string]any{"type": "measure", "aggregation": compute["aggregation"], "order": order}
	if metric, ok := compute["metric"]; ok {
		sort["metric"] = metric
	}
	return sort
}

// nameSort sorts groups by the value of their facet.
func nameSort(order string) map[string]any {
	return map[string]any{"type": "alphabetical", "order": order}
}

// aggregateSort turns a --sort value into the sort of a group_by entry.
func aggregateSort(by, compute string) (map[string]any, error) {
	switch by {
	case "-value":
		return measureSort(aggregateCompute(compute), "desc"), nil
	case "value":
		return measureSort(aggregateCompute(compute), "asc"), nil
	case "-name":
		return nameSort("desc"), nil
	case "name":
		return nameSort("asc"), nil
	}
	return nil, validationError(fmt.Sprintf("invalid --sort %q", by), "use -value, value, name or -name")
}

// aggregateGroupByFromFlags is aggregateGroupBy for a command's --group-by,
// --sort and --compute values and the global --limit.
func aggregateGroupByFromFlags(vals []string, sortBy, compute string) ([]map[string]any, error) {
	sort, err := aggregateSort(sortBy, compute)
	if err != nil {
		return nil, err
	}
	facets, err := splitGroupBy(vals)
	if err != nil {
		return nil, err
	}
	groupBy, note, err := aggregateGroupBy(facets, limitFlag, rootCmd.PersistentFlags().Changed("limit"), sort)
	if err != nil {
		return nil, err
	}
	if note != "" && !quietFlag {
		emitln(os.Stderr, note)
	}
	return groupBy, nil
}

// defaultGroupLimit is the API's limit for a group_by entry that has none.
const defaultGroupLimit = 10

// groupLimits returns the facet and limit of each group_by entry of a logs or
// RUM aggregate request.
func groupLimits(groupBy []map[string]any) []paGroup {
	var groups []paGroup
	for _, g := range groupBy {
		facet, _ := g["facet"].(string)
		limit, ok := g["limit"].(int)
		if !ok {
			limit = defaultGroupLimit
		}
		groups = append(groups, paGroup{facet, limit})
	}
	return groups
}

// noteGroupsAtLimit says on stderr when an aggregate answer holds as many
// groups as asked for, because the API does not tell whether it dropped others.
// limitName is how the user sets the limit: --limit or LIMIT.
func noteGroupsAtLimit(data json.RawMessage, groups []paGroup, limitName string) {
	if quietFlag {
		return
	}
	full := groupsAtLimit(aggregateGroups(data), groups)
	if len(full) == 0 {
		return
	}
	facets := make([]string, len(full))
	for i, g := range full {
		facets[i] = g.Facet
	}
	emitf(os.Stderr, "note: more groups may exist: %s reached %s %d\n", strings.Join(facets, ", "), limitName, full[0].Limit)
}

// aggregateGroups returns the facet values ("by") of each group in an
// aggregate answer: data.buckets[] for logs and RUM, data[].attributes for spans.
func aggregateGroups(data json.RawMessage) []map[string]any {
	type bucket struct {
		By map[string]any `json:"by"`
	}
	var logs struct {
		Data struct {
			Buckets []bucket `json:"buckets"`
		} `json:"data"`
	}
	var spans struct {
		Data []struct {
			Attributes bucket `json:"attributes"`
		} `json:"data"`
	}
	var rows []map[string]any
	if json.Unmarshal(data, &logs) == nil {
		for _, b := range logs.Data.Buckets {
			rows = append(rows, b.By)
		}
	} else if json.Unmarshal(data, &spans) == nil {
		for _, d := range spans.Data {
			rows = append(rows, d.Attributes.By)
		}
	}
	return rows
}

// maxLimitPerFacet is the largest limit whose n-th power stays within
// maxAggregateGroups.
func maxLimitPerFacet(n int) int {
	for limit := 2; ; limit++ {
		product := 1
		for i := 0; i < n && product <= maxAggregateGroups; i++ {
			product *= limit
		}
		if product > maxAggregateGroups {
			return limit - 1
		}
	}
}
