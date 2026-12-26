package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/nicolasacchi/ddx/internal/client"
	"github.com/nicolasacchi/ddx/internal/timeparse"
	"github.com/spf13/cobra"
)

var (
	tracesQuery       string
	tracesCustomAttr  string
	tracesService     string
	traceServiceEntry bool
	traceIncludePath  string
)

func init() {
	rootCmd.AddCommand(tracesCmd)
	tracesCmd.AddCommand(tracesSearchCmd)
	tracesCmd.AddCommand(tracesListCmd)
	tracesCmd.AddCommand(tracesscalarWaterfallCmd)

	tracesSearchCmd.Flags().StringVar(&tracesQuery, "query", "", "Span search query (e.g., service:web status:error)")
	tracesSearchCmd.Flags().StringVar(&tracesCustomAttr, "custom-attrs", "", "Comma-separated wildcard patterns over custom attribute keys (dotted paths under attributes.custom, * matches any run), e.g. \"http.*,peer.hostname\" or \"peer\" (whole subtree); keeps only matching custom attributes")
	mustRequireFlag(tracesSearchCmd, "query")

	tracesListCmd.Flags().StringVar(&tracesService, "service", "", "Filter by service name")
}

var tracesCmd = &cobra.Command{
	Use:   "traces",
	Short: "Search and inspect APM traces and spans",
}

var tracesSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search spans across traces",
	Long: `Search spans using Datadog query syntax.

Examples:
  ddx traces search --query "service:web status:error" --from 1h
  ddx traces search --query "@duration:>5000000" --from 4h
  ddx traces search --query "service:(web OR api) status:error" --from 24h`,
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

		body := spanSearchBody(tracesQuery, from, to, pageLimit())
		data, err := c.PostRead(context.Background(), "api/v2/spans/events/search", body)
		if err != nil {
			return err
		}

		if verboseFlag {
			explorerURL := buildExplorerURL(c.AppURL(), "traces", tracesQuery, from, to)
			emitln(cmd.ErrOrStderr(), "Explorer:", explorerURL)
		}

		return printData("", filterSpanCustomAttrs(extractWithMeta(data, "spans"), tracesCustomAttr))
	},
}

// customAttrMatcher compiles comma-separated wildcard patterns ("*" matches
// any run of characters, dots included) into one anchored regexp. Returns nil
// when no pattern is given.
func customAttrMatcher(patterns string) *regexp.Regexp {
	var alts []string
	for _, p := range strings.Split(patterns, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		alts = append(alts, strings.ReplaceAll(regexp.QuoteMeta(p), `\*`, ".*"))
	}
	if len(alts) == 0 {
		return nil
	}
	return regexp.MustCompile("^(?:" + strings.Join(alts, "|") + ")$")
}

// pruneCustomAttrs returns the subtree of m whose dotted paths match re: a
// matching object path ("peer") keeps its whole subtree, otherwise matching
// leaves are kept. Returns an empty map when nothing matches.
func pruneCustomAttrs(m map[string]any, prefix string, re *regexp.Regexp) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		path := prefix + k
		if sub, ok := v.(map[string]any); ok {
			if re.MatchString(path) {
				out[k] = sub
				continue
			}
			if kept := pruneCustomAttrs(sub, path+".", re); len(kept) > 0 {
				out[k] = kept
			}
			continue
		}
		if re.MatchString(path) {
			out[k] = v
		}
	}
	return out
}

// filterSpanCustomAttrs keeps, for every span, only the attributes.custom
// entries whose dotted path matches one of the comma-separated wildcard
// patterns. Empty patterns (or unparsable data) return data unchanged.
func filterSpanCustomAttrs(data json.RawMessage, patterns string) json.RawMessage {
	re := customAttrMatcher(patterns)
	if re == nil {
		return data
	}
	// UseNumber keeps every number's literal (no float64 rounding of large
	// integers) when the spans are re-encoded.
	var items []map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&items) != nil {
		return data
	}
	for _, item := range items {
		attrs, ok := item["attributes"].(map[string]any)
		if !ok {
			continue
		}
		if custom, ok := attrs["custom"].(map[string]any); ok {
			attrs["custom"] = pruneCustomAttrs(custom, "", re)
		}
	}
	out, err := json.Marshal(items)
	if err != nil {
		return data
	}
	return out
}

func spanSearchBody(query string, from, to int64, limit int) map[string]any {
	return map[string]any{
		"data": map[string]any{
			"type": "search_request",
			"attributes": map[string]any{
				"filter": map[string]any{
					"query": query,
					"from":  timeToISO(from),
					"to":    timeToISO(to),
				},
				"sort": "-timestamp",
				"page": map[string]any{
					"limit": limit,
				},
			},
		},
	}
}

var tracesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List recent traces",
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

		q := "*"
		if tracesService != "" {
			q = "service:" + tracesService
		}

		body := spanSearchBody(q, from, to, pageLimit())
		data, err := c.PostRead(context.Background(), "api/v2/spans/events/search", body)
		if err != nil {
			return err
		}

		return printData("", extractWithMeta(data, "spans"))
	},
}

var tracesGetCmd = &cobra.Command{
	Use:   "get <trace-id>",
	Short: "Get a trace by ID with optional hierarchy view",
	Long: `Fetch a trace by its ID. Searches the last 48 hours and returns the 200 newest
spans, with a warning when there may be more: --from and --to do not apply.

--service-entry-only prints the services of the trace and their number of
spans. Datadog counts them, among the spans indexed in the last 48 hours; when
the trace endpoint of "ddx traces waterfall" returns more spans, those are
counted instead. Counts of a very large trace can be approximate.
--include-path key:value keeps the spans with exactly that value, among the
20,000 newest of the last 48 hours. The key is a field of the span (service, env,
status, operation_name, resource_name) or the dotted path of a custom attribute
(http.method); with @ in front it is only a custom attribute. The value is text, a
number or a boolean. A note says when no span matches. With both flags, the
matching spans are counted.

Examples:
  ddx traces get 0123456789abcdef0123456789abcdef
  ddx traces get 0123456789abcdef --service-entry-only
  ddx traces get 0123456789abcdef --include-path "service:web"
  ddx traces get 0123456789abcdef --include-path "@http.method:GET"`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		key, value, isPair := strings.Cut(traceIncludePath, ":")
		if traceIncludePath != "" && (!isPair || strings.TrimPrefix(key, "@") == "") {
			return validationError(fmt.Sprintf("invalid --include-path %q", traceIncludePath), "use key:value, such as service:web")
		}

		from, _ := parseTimeValue("48h")
		to, _ := parseTimeValue("now")

		var spans json.RawMessage
		noSpans := false // nothing was read, not even a span that was filtered out
		if traceServiceEntry && traceIncludePath == "" {
			spans, err = traceServiceCounts(cmd, c, args[0], from, to)
			noSpans = string(spans) == "[]"
		} else {
			pageSize, pages := traceGetSpans, 1
			if traceIncludePath != "" {
				pageSize, pages = maxPage, traceFilterPages
			}
			var more bool
			spans, more, err = searchTraceSpans(c, args[0], from, to, pageSize, pages)
			if err != nil {
				return err
			}
			noSpans = string(spans) == "[]"
			if more {
				warnPartialTrace(cmd, pageSize*pages)
			}
			if traceIncludePath != "" {
				var read, found int
				spans, read, found, err = filterSpansByAttribute(spans, key, value)
				if err != nil {
					return err
				}
				if read > 0 && string(spans) == "[]" && !quietFlag {
					if found == 0 {
						emitf(cmd.ErrOrStderr(), "note: none of the %d spans that were read has a value for the attribute %q\n", read, key)
					} else {
						emitf(cmd.ErrOrStderr(), "note: none of the %d spans that were read has %q as %q; spans with another value: %d\n", read, value, key, found)
					}
				}
			}
			if traceServiceEntry {
				spans = collapseToServiceEntry(spans)
			}
		}
		if err != nil {
			return err
		}

		// Show explorer URL
		if verboseFlag {
			explorerURL := buildExplorerURL(c.AppURL(), "traces", "trace_id:"+args[0], from, to)
			emitln(cmd.ErrOrStderr(), "Explorer:", explorerURL)
		}

		if noSpans && !quietFlag {
			note := "note: no span of this trace is indexed in the last 48 hours"
			if !traceServiceEntry || traceIncludePath != "" { // else the trace endpoint was read too
				note += "; `ddx traces waterfall " + args[0] + "` also reads spans that are not indexed"
			}
			emitln(cmd.ErrOrStderr(), note)
		} else if !quietFlag {
			emitf(cmd.ErrOrStderr(), "tip: for a hierarchical span tree, use `ddx traces waterfall %s`\n", args[0])
		}

		return printData("", spans)
	},
}

func init() {
	tracesCmd.AddCommand(tracesGetCmd)
	tracesGetCmd.Flags().BoolVar(&traceServiceEntry, "service-entry-only", false, "Print the services of the trace and their number of spans")
	tracesGetCmd.Flags().StringVar(&traceIncludePath, "include-path", "", "Keep the spans with this attribute, as key:value (e.g., service:web, @http.method:GET)")
}

const (
	traceGetSpans = 200 // spans that traces get prints
	// traceFilterPages pages of maxPage spans are read for --include-path.
	traceFilterPages = 4
	// traceEndpointMax: on larger traces GetTraceByID takes seconds to minutes,
	// and has left out thousands of spans.
	traceEndpointMax = 10000

	partialCounts = "warning: the counts can be partial: %s\n"
)

// warnPartialTrace says that the trace may have more spans than those read.
func warnPartialTrace(cmd *cobra.Command, read int) {
	if !quietFlag {
		emitf(cmd.ErrOrStderr(), "warning: only the %d newest spans of this trace were read and there may be more, so this result can be partial; --service-entry-only counts them without this limit\n", read)
	}
}

// searchTraceSpans returns the indexed spans of a trace, newest first, from at
// most pages pages of the span search. more says that the last page was full and
// had a cursor: other spans may exist.
func searchTraceSpans(c *client.Client, traceID string, from, to int64, pageSize, pages int) (spans json.RawMessage, more bool, err error) {
	body := spanSearchBody("trace_id:"+traceID, from, to, pageSize)
	page := body["data"].(map[string]any)["attributes"].(map[string]any)["page"].(map[string]any)
	all := []json.RawMessage{}
	for range pages {
		raw, err := c.PostRead(context.Background(), "api/v2/spans/events/search", body)
		if err != nil {
			return nil, false, err
		}
		var resp struct {
			Data []json.RawMessage `json:"data"`
			Meta struct {
				Page struct {
					After string `json:"after"`
				} `json:"page"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, false, fmt.Errorf("parse spans: %w", err)
		}
		all = append(all, resp.Data...)
		more = len(resp.Data) >= pageSize && resp.Meta.Page.After != ""
		if !more {
			break
		}
		page["cursor"] = resp.Meta.Page.After
	}
	spans, err = json.Marshal(all)
	return spans, more, err
}

// serviceCount is one row of traces get --service-entry-only.
type serviceCount struct {
	Service   string `json:"service"`
	SpanCount int    `json:"span_count"`
}

func totalSpans(rows []serviceCount) (n int) {
	for _, r := range rows {
		n += r.SpanCount
	}
	return n
}

// traceServiceCounts counts the spans of each service of a trace. Neither source
// is complete on its own: the trace endpoint returns only part of a large trace,
// without is_truncated, and the aggregation sees indexed spans only. So both are
// read and the one with more spans is used, except that the trace endpoint is not
// asked for a trace over traceEndpointMax: it can take minutes, and leave spans out.
func traceServiceCounts(cmd *cobra.Command, c *client.Client, traceID string, from, to int64) (json.RawMessage, error) {
	indexed, partial, aggErr := aggregateTraceServices(c, traceID, from, to)
	if aggErr == nil && totalSpans(indexed) > traceEndpointMax {
		if partial != "" && !quietFlag {
			emitf(cmd.ErrOrStderr(), partialCounts, partial)
		}
		return json.Marshal(indexed)
	}
	trace, traceErr := fetchTrace(c, traceID)
	if aggErr != nil && traceErr != nil {
		return nil, aggErr
	}
	var whole []serviceCount
	if traceErr == nil {
		services := make([]string, len(trace.Data.Attributes.Spans))
		for i, span := range trace.Data.Attributes.Spans {
			services[i] = span.Service
		}
		whole = countServices(services)
	}
	rows, fromTrace := indexed, aggErr != nil || totalSpans(whole) > totalSpans(indexed)
	if fromTrace {
		rows = whole
	}
	if !quietFlag {
		switch {
		case aggErr != nil:
			emitf(cmd.ErrOrStderr(), "warning: the indexed spans could not be counted (%v): the counts are those of the trace endpoint, which can leave out spans of a large trace\n", aggErr)
		case fromTrace && trace.Data.Attributes.IsTruncated:
			emitln(cmd.ErrOrStderr(), "warning: Datadog truncated the trace: the counts are partial")
		case !fromTrace && partial != "":
			emitf(cmd.ErrOrStderr(), partialCounts, partial)
		case traceErr != nil:
			emitf(cmd.ErrOrStderr(), "warning: the trace endpoint could not be read (%v): the counts are those of the spans indexed in the last 48 hours\n", traceErr)
		}
	}
	return json.Marshal(rows)
}

// aggregateTraceServices counts the indexed spans of a trace by service with the
// aggregation endpoint. partial says why the answer may not have every span.
func aggregateTraceServices(c *client.Client, traceID string, from, to int64) (rows []serviceCount, partial string, err error) {
	const noService = "unknown"
	body := spanAggregateBody("trace_id:"+traceID, from, to, "service", fullPage)
	groups := body["data"].(map[string]any)["attributes"].(map[string]any)["group_by"].([]map[string]any)
	groups[0]["missing"] = noService // spans without a service are left out otherwise
	raw, err := c.PostRead(context.Background(), "api/v2/spans/analytics/aggregate", body)
	if err != nil {
		return nil, "", err
	}
	var resp struct {
		Data []struct {
			Attributes struct {
				By      map[string]any     `json:"by"`
				Compute map[string]float64 `json:"compute"`
			} `json:"attributes"`
		} `json:"data"`
		Meta struct {
			Status   string `json:"status"`
			Warnings []struct {
				Title  string `json:"title"`
				Detail string `json:"detail"`
			} `json:"warnings"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, "", fmt.Errorf("parse span counts: %w", err)
	}
	rows = make([]serviceCount, 0, len(resp.Data))
	for _, bucket := range resp.Data {
		service, _ := bucket.Attributes.By["service"].(string)
		n, ok := bucket.Attributes.Compute["c0"]
		if !ok {
			return nil, "", fmt.Errorf("parse span counts: a group has no count")
		}
		if service == "" {
			service = noService
		}
		rows = append(rows, serviceCount{service, int(n)})
	}
	sortServices(rows)
	switch {
	case resp.Meta.Status == "timeout":
		partial = "the query timed out"
	case len(resp.Meta.Warnings) > 0:
		w := resp.Meta.Warnings[0]
		partial = strings.TrimSpace(w.Title + " " + w.Detail)
	case len(rows) >= fullPage:
		partial = fmt.Sprintf("only the %d services with most spans are listed", fullPage)
	}
	return rows, partial, nil
}

// collapseToServiceEntry counts the spans of each service in a search answer.
func collapseToServiceEntry(data json.RawMessage) json.RawMessage {
	var items []struct {
		Attributes struct {
			Service string `json:"service"`
		} `json:"attributes"`
	}
	if json.Unmarshal(data, &items) != nil {
		return data
	}
	services := make([]string, len(items))
	for i, item := range items {
		services[i] = item.Attributes.Service
	}
	out, _ := json.Marshal(countServices(services))
	return out
}

// countServices counts how many times each service appears.
func countServices(services []string) []serviceCount {
	counts := map[string]int{}
	for _, s := range services {
		if s == "" {
			s = "unknown"
		}
		counts[s]++
	}
	rows := make([]serviceCount, 0, len(counts))
	for s, n := range counts {
		rows = append(rows, serviceCount{s, n})
	}
	sortServices(rows)
	return rows
}

// sortServices puts the largest count first.
func sortServices(rows []serviceCount) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].SpanCount != rows[j].SpanCount {
			return rows[i].SpanCount > rows[j].SpanCount
		}
		return rows[i].Service < rows[j].Service
	})
}

// filterSpansByAttribute keeps the spans whose attribute key has this value.
// found counts the spans that have the attribute, with any value.
func filterSpansByAttribute(data json.RawMessage, key, value string) (kept json.RawMessage, read, found int, err error) {
	var items []json.RawMessage
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, 0, 0, fmt.Errorf("parse spans: %w", err)
	}
	matching := []json.RawMessage{}
	for _, item := range items {
		var span struct {
			Attributes map[string]any `json:"attributes"`
		}
		dec := json.NewDecoder(bytes.NewReader(item))
		dec.UseNumber() // compare a number as it is written
		if err := dec.Decode(&span); err != nil {
			return nil, 0, 0, fmt.Errorf("parse span: %w", err)
		}
		if v, ok := spanAttribute(span.Attributes, key); ok {
			found++
			if v == value {
				matching = append(matching, item)
			}
		}
	}
	kept, err = json.Marshal(matching)
	return kept, len(items), found, err
}

// spanAttribute returns an attribute of a span as text: a field of the span, such
// as service, or else a custom attribute. A key with @ is only a custom one.
func spanAttribute(attributes map[string]any, key string) (string, bool) {
	custom, _ := attributes["custom"].(map[string]any)
	if name, ok := strings.CutPrefix(key, "@"); ok {
		return attributeText(custom, name)
	}
	if v, ok := attributeText(attributes, key); ok {
		return v, true
	}
	return attributeText(custom, key)
}

// attributeText returns the text, number or boolean at a dotted path. A key of m
// can have dots itself.
func attributeText(m map[string]any, path string) (string, bool) {
	switch v := m[path].(type) {
	case string:
		return v, true
	case json.Number, bool:
		return fmt.Sprint(v), true
	}
	for i := range path {
		if path[i] != '.' {
			continue
		}
		if sub, ok := m[path[:i]].(map[string]any); ok {
			if v, ok := attributeText(sub, path[i+1:]); ok {
				return v, true
			}
		}
	}
	return "", false
}

func parseTimeValue(s string) (int64, error) {
	return timeparse.Parse(s)
}

// tracesscalarWaterfallCmd — GET api/v2/trace/{trace_id} (operationId
// GetTraceByID, verified against openapi-v2.yaml: 60 req/min, x-unstable,
// no pagination — `is_truncated` signals server-side payload overflow
// instead). Reconstructs the span tree client-side and renders it as a
// waterfall — the last high-value MCP fallback for trace inspection.
var tracesscalarWaterfallCmd = &cobra.Command{
	Use:   "waterfall <trace-id>",
	Short: "Render a trace as an indented span-tree waterfall",
	Long: `Fetch the trace with GetTraceByID and reconstruct the parent/child span tree
client-side, rendered as a waterfall. Datadog can leave out spans of a very
large trace without saying so: "ddx traces get <trace-id> --service-entry-only"
counts the indexed ones.

Default output (TTY/human) is indented text: one line per span with
service, resource (operation name), and duration in ms — marked [ERROR]
when the span carries an error flag. Pass --json (or pipe the output) for
a nested JSON tree instead: {"span": {...}, "children": [...]}.

--limit caps the number of spans rendered (pre-order across the whole
tree, root's children first); truncation is noted on stderr
unless --quiet is given. Spans whose parent isn't in the trace (orphans) and true
trace-roots both attach under a synthetic root, so nothing is dropped from
the render even when Datadog returns a partial/re-parented set.

Examples:
  ddx traces waterfall 0000000000000000abc1230000000000
  ddx traces waterfall 0000000000000000abc1230000000000 --json
  ddx traces waterfall 0000000000000000abc1230000000000 --limit 20`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		resp, err := fetchTrace(c, args[0])
		if err != nil {
			return err
		}

		if resp.Data.Attributes.IsTruncated {
			emitln(cmd.ErrOrStderr(), "traces waterfall: response truncated by Datadog (payload exceeded max size) — some spans may be missing")
		}

		totalSpans := len(resp.Data.Attributes.Spans)
		root := tracesscalarBuildSpanTree(resp.Data.Attributes.Spans)

		if isJSONMode() {
			count := 0
			tree := tracesscalarNodeToJSON(root, limitFlag, &count)
			if limitFlag > 0 && count < totalSpans && !quietFlag {
				emitf(cmd.ErrOrStderr(), "traces waterfall: rendered %d of %d spans (--limit %d)\n", count, totalSpans, limitFlag)
			}
			out, err := json.Marshal(tree)
			if err != nil {
				return err
			}
			return printData("", out)
		}

		text, rendered, truncated := tracesscalarRenderWaterfallText(root, limitFlag)
		if truncated && !quietFlag {
			emitf(cmd.ErrOrStderr(), "traces waterfall: rendered %d of %d spans (--limit %d)\n", rendered, totalSpans, limitFlag)
		}
		emit(cmd.OutOrStdout(), text)
		return nil
	},
}

// tracesscalarSpan is one entry of TraceDataAttributes.spans
// (components.schemas.APMTraceSpan in openapi-v2.yaml). Required fields
// per the spec: service, name, resource, traceID, spanID, parentID.
// SpanID/ParentID/TraceID are uint64, not int64: the spec's own example
// value (9876543210987654321) exceeds math.MaxInt64, and an int64 field
// hard-fails json.Unmarshal on such a span instead of just misreading it.
type tracesscalarSpan struct {
	SpanID      uint64             `json:"spanID"`
	ParentID    uint64             `json:"parentID"`
	TraceID     uint64             `json:"traceID"`
	TraceIDFull string             `json:"traceIDFull"`
	Name        string             `json:"name"`
	Resource    string             `json:"resource"`
	Service     string             `json:"service"`
	Type        string             `json:"type"`
	StartTime   int64              `json:"startTime"`
	EndTime     int64              `json:"endTime"`
	Duration    int64              `json:"duration"`
	Error       int                `json:"error"`
	Meta        map[string]string  `json:"meta,omitempty"`
	Metrics     map[string]float64 `json:"metrics,omitempty"`
}

// tracesscalarTraceResponseRaw models the GetTraceByID response
// (components.schemas.TraceResponse / TraceData / TraceDataAttributes).
type tracesscalarTraceResponseRaw struct {
	Data struct {
		ID         string `json:"id"`
		Attributes struct {
			IsTruncated bool               `json:"is_truncated"`
			Spans       []tracesscalarSpan `json:"spans"`
		} `json:"attributes"`
	} `json:"data"`
}

// fetchTrace reads a trace with GetTraceByID. A large trace can come back without
// some of its spans and without is_truncated.
func fetchTrace(c *client.Client, traceID string) (*tracesscalarTraceResponseRaw, error) {
	data, err := c.Get(context.Background(), "api/v2/trace/"+url.PathEscape(traceID), nil)
	if err != nil {
		return nil, err
	}
	var resp tracesscalarTraceResponseRaw
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parse trace response: %w", err)
	}
	return &resp, nil
}

// tracesscalarSpanNode is one node of the client-side reconstructed span
// tree. IsRoot marks the synthetic root that trace-roots (parentID == 0)
// and orphans (parentID pointing at a span not present in the payload)
// both attach under — it carries no real span data of its own.
type tracesscalarSpanNode struct {
	Span     tracesscalarSpan
	Children []*tracesscalarSpanNode
	IsRoot   bool
}

// tracesscalarBuildSpanTree indexes spans by span_id and attaches children
// via parent_id; spans whose parent_id is 0, self-referential, or does not
// resolve to another span in the set (orphans) attach under a synthetic
// root instead of being dropped. Children of every node are sorted by
// start time. Pure — no I/O — unit-tested against a fabricated span set
// (root, nested children, orphan).
func tracesscalarBuildSpanTree(spans []tracesscalarSpan) *tracesscalarSpanNode {
	byID := make(map[uint64]*tracesscalarSpanNode, len(spans))
	for i := range spans {
		byID[spans[i].SpanID] = &tracesscalarSpanNode{Span: spans[i]}
	}

	root := &tracesscalarSpanNode{IsRoot: true}
	for _, sp := range spans {
		node := byID[sp.SpanID]
		parent, ok := byID[sp.ParentID]
		if sp.ParentID == 0 || !ok || sp.ParentID == sp.SpanID {
			root.Children = append(root.Children, node)
			continue
		}
		parent.Children = append(parent.Children, node)
	}

	tracesscalarSortSpanChildren(root)
	return root
}

// tracesscalarSortSpanChildren recursively sorts every node's children by
// start time, stably (so same-timestamp spans keep their original order).
func tracesscalarSortSpanChildren(n *tracesscalarSpanNode) {
	sort.SliceStable(n.Children, func(i, j int) bool {
		return n.Children[i].Span.StartTime < n.Children[j].Span.StartTime
	})
	for _, c := range n.Children {
		tracesscalarSortSpanChildren(c)
	}
}

// tracesscalarRenderWaterfallText renders the tree as indented text: one
// line per span, "<indent>service resource (name) duration_ms[ERROR]".
// limit <= 0 means unlimited; otherwise rendering stops in pre-order once
// "limit" spans have been printed. Returns the rendered text, how many
// spans were actually rendered, and whether the render was cut short.
func tracesscalarRenderWaterfallText(root *tracesscalarSpanNode, limit int) (text string, rendered int, truncated bool) {
	var b strings.Builder
	count := 0
	cut := false

	var walk func(n *tracesscalarSpanNode, depth int)
	walk = func(n *tracesscalarSpanNode, depth int) {
		for _, c := range n.Children {
			if cut {
				return
			}
			if limit > 0 && count >= limit {
				cut = true
				return
			}
			count++
			errMark := ""
			if c.Span.Error != 0 {
				errMark = " [ERROR]"
			}
			durMs := float64(c.Span.Duration) / 1e6
			fmt.Fprintf(&b, "%s%s %s (%s) %.2fms%s\n", strings.Repeat("  ", depth), c.Span.Service, c.Span.Resource, c.Span.Name, durMs, errMark)
			walk(c, depth+1)
		}
	}
	walk(root, 0)

	return b.String(), count, cut
}

// tracesscalarNodeToJSON renders the tree as nested JSON:
// {"span": {...} | null, "children": [...]}. The synthetic root's "span" is
// JSON null. limit <= 0 means unlimited; count is threaded through the
// recursion (pre-order, root's children first) so the cap applies across
// the whole tree rather than per-branch.
func tracesscalarNodeToJSON(n *tracesscalarSpanNode, limit int, count *int) map[string]any {
	out := map[string]any{}
	if n.IsRoot {
		out["span"] = nil
	} else {
		out["span"] = tracesscalarSpanToMap(n.Span)
	}

	children := []map[string]any{}
	for _, c := range n.Children {
		if limit > 0 && *count >= limit {
			break
		}
		*count++
		children = append(children, tracesscalarNodeToJSON(c, limit, count))
	}
	out["children"] = children
	return out
}

// tracesscalarSpanToMap converts a span to a plain map for JSON output,
// including a convenience duration_ms field alongside the raw nanosecond
// duration.
func tracesscalarSpanToMap(sp tracesscalarSpan) map[string]any {
	return map[string]any{
		"spanID":      sp.SpanID,
		"parentID":    sp.ParentID,
		"traceID":     sp.TraceID,
		"traceIDFull": sp.TraceIDFull,
		"service":     sp.Service,
		"name":        sp.Name,
		"resource":    sp.Resource,
		"type":        sp.Type,
		"startTime":   sp.StartTime,
		"endTime":     sp.EndTime,
		"duration":    sp.Duration,
		"duration_ms": float64(sp.Duration) / 1e6,
		"error":       sp.Error,
		"meta":        sp.Meta,
		"metrics":     sp.Metrics,
	}
}
