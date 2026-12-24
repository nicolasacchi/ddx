package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
)

// flattenV2Items takes a v2 API data array of {"id":"...", "attributes":{...}}
// and merges id into attributes for a cleaner output.
func flattenV2Items(data json.RawMessage) json.RawMessage {
	var items []json.RawMessage
	if json.Unmarshal(data, &items) != nil {
		return data
	}

	var result []map[string]any
	for _, item := range items {
		var obj struct {
			ID         string          `json:"id"`
			Type       string          `json:"type"`
			Attributes json.RawMessage `json:"attributes"`
		}
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		if obj.Attributes == nil {
			// Not a v2 format — return original
			return data
		}
		var attrs map[string]any
		if json.Unmarshal(obj.Attributes, &attrs) != nil {
			continue
		}
		attrs["id"] = obj.ID
		result = append(result, attrs)
	}

	if result == nil {
		return data
	}
	out, _ := json.Marshal(result)
	return out
}

// extractWithMeta unwraps {"data": [...], "meta": {...}} and reports on stderr:
// the total count when the API gives one, and a truncation hint when the page
// is full and meta.page.after says more results exist.
//
// --quiet hides both lines, so that stderr can be merged into a pipe that
// expects JSON. Warnings, and the notes that say a multi-request result is
// incomplete, still print with --quiet.
func extractWithMeta(raw json.RawMessage, cmd string) json.RawMessage {
	return extractWithMetaTo(os.Stderr, raw, cmd, pageLimit(), quietFlag)
}

const (
	// fullPage is the page --limit 0 asks for: every list endpoint accepts it.
	fullPage = 1000
	// maxPage is the most rows the event searches (logs, spans, RUM, events,
	// audit) return in one call; they refuse a higher limit.
	maxPage = 5000
)

// pageLimit is --limit for a command that reads one page. A 0 is never sent as
// it is: most endpoints answer it with an empty list, which reads as "nothing
// found", and others with an error or a short page.
func pageLimit() int {
	if limitFlag == 0 {
		return fullPage
	}
	return limitFlag
}

// maxPageOf has the labels of the searches that return fewer rows per call than
// maxPage.
var maxPageOf = map[string]int{"cicd pipelines": 1000, "cicd tests": 1000}

// hasAggregateCmd lists the extractWithMeta labels that have a sibling
// "<label> aggregate" command to suggest in the truncation hint.
var hasAggregateCmd = map[string]bool{"logs": true, "rum": true}

func extractWithMetaTo(w io.Writer, raw json.RawMessage, cmd string, limit int, quiet bool) json.RawMessage {
	var wrapper struct {
		Data json.RawMessage `json:"data"`
		Meta struct {
			Page struct {
				TotalCount    int    `json:"total_count"`
				TotalFiltered int    `json:"total_filtered_count"`
				After         string `json:"after"`
			} `json:"page"`
		} `json:"meta"`
	}
	if json.Unmarshal(raw, &wrapper) == nil && wrapper.Data != nil {
		total := wrapper.Meta.Page.TotalCount
		if total == 0 {
			total = wrapper.Meta.Page.TotalFiltered
		}
		if total > 0 && !quiet {
			emitf(w, "%s: %d total results\n", cmd, total)
		}
		if wrapper.Meta.Page.After != "" && limit > 0 && !quiet {
			var rows []json.RawMessage
			most := maxPage
			if m, ok := maxPageOf[cmd]; ok {
				most = m
			}
			if json.Unmarshal(wrapper.Data, &rows) == nil && len(rows) >= min(limit, most) {
				if len(rows) >= most {
					emitf(w, "%s: showing %d, more results exist; that is the most one call returns: narrow the search or the time range (--from, --to)\n", cmd, len(rows))
				} else if hasAggregateCmd[cmd] {
					emitf(w, "%s: showing %d, more results exist; raise --limit or use \"%s aggregate\" for counts\n", cmd, len(rows), cmd)
				} else {
					emitf(w, "%s: showing %d, more results exist; raise --limit\n", cmd, len(rows))
				}
			}
		}
		return wrapper.Data
	}
	return raw
}

// buildExplorerURL constructs a deep link to the Datadog UI. base is the web
// UI root for the resolved site (client.AppURL), so links follow --site, the
// project's site and DD_SITE alike.
func buildExplorerURL(base, explorer, query string, from, to int64) string {
	q := url.QueryEscape(query)
	fromMs := fmt.Sprintf("%d", from*1000)
	toMs := fmt.Sprintf("%d", to*1000)

	switch explorer {
	case "logs":
		return base + "/logs?query=" + q + "&from_ts=" + fromMs + "&to_ts=" + toMs
	case "rum":
		return base + "/rum/explorer?query=" + q + "&from_ts=" + fromMs + "&to_ts=" + toMs
	case "traces":
		return base + "/apm/traces?query=" + q + "&start=" + fromMs + "&end=" + toMs
	default:
		return base
	}
}
