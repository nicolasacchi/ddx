package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nicolasacchi/ddx/internal/client"
)

const (
	metricsListPageSize = 10000 // the API's maximum page[size]
	metricsListMaxPages = 100   // safety cap against a cursor that never ends

	// window[seconds]: without it the API lists only the metrics that reported
	// in the last hour, and those of cloud integrations arrive later than that.
	metricsListWindow    = 24 * 60 * 60
	metricsListMaxWindow = 60 * 24 * 60 * 60 // the API's maximum
)

// metricsListWindowSeconds turns --from into the API's look-back window, which
// always ends now.
func metricsListWindowSeconds() (int64, error) {
	now := time.Now().Unix()
	if toFlag != "" {
		to, err := parseTo()
		if err != nil {
			return 0, err
		}
		if to < now {
			emitln(os.Stderr, "warning: --to is ignored: Datadog lists the metrics that reported from --from until now")
		}
	}
	if fromFlag == "" {
		return metricsListWindow, nil
	}
	from, err := parseFrom()
	if err != nil {
		return 0, err
	}
	switch window := now - from; {
	case window > metricsListMaxWindow:
		return 0, validationError("--from is more than 60 days ago", "Datadog lists the metrics of the last 60 days at most")
	case window <= 0:
		return 0, validationError("--from is not in the past", "Datadog lists the metrics that reported from --from until now")
	default:
		return window, nil
	}
}

// fetchMetricsList returns the metrics of GET /api/v2/metrics that reported in
// the last window seconds and whose name matches nameFilter ("" = all), and
// the number of matches. It follows
// meta.pagination.next_cursor to the end when a name filter is set or limit is
// 0, so the filter sees every metric before the limit cuts the list; otherwise
// it stops as soon as limit metrics are in, and more says that others were left
// out (their number is then unknown).
func fetchMetricsList(c *client.Client, nameFilter, tagFilter string, window int64, limit int) (list json.RawMessage, total int, more bool, err error) {
	wantAll := nameFilter != "" || limit == 0
	pageSize := metricsListPageSize
	if !wantAll && limit < pageSize {
		pageSize = limit
	}

	matched := []json.RawMessage{}
	cursor := ""
	for page := 0; ; page++ {
		if page == metricsListMaxPages {
			return nil, 0, false, fmt.Errorf("metrics list: stopped after %d pages of %d metrics; narrow the list with --tag-filter", metricsListMaxPages, pageSize)
		}
		params := url.Values{}
		if tagFilter != "" {
			params.Set("filter[tags]", tagFilter)
		}
		params.Set("window[seconds]", strconv.FormatInt(window, 10))
		params.Set("page[size]", strconv.Itoa(pageSize))
		if cursor != "" {
			params.Set("page[cursor]", cursor)
		}
		raw, err := c.Get(context.Background(), "api/v2/metrics", params)
		if err != nil {
			return nil, 0, false, err
		}
		var resp struct {
			Data []json.RawMessage `json:"data"`
			Meta struct {
				Pagination struct {
					NextCursor string `json:"next_cursor"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, 0, false, fmt.Errorf("parse metrics list: %w", err)
		}
		for _, item := range resp.Data {
			var m struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(item, &m); err != nil {
				return nil, 0, false, fmt.Errorf("parse metrics list: %w", err)
			}
			if matchesMetricName(m.ID, nameFilter) {
				matched = append(matched, item)
			}
		}
		cursor = resp.Meta.Pagination.NextCursor
		if cursor == "" || (!wantAll && len(matched) >= limit) {
			break
		}
	}

	total = len(matched)
	more = cursor != "" || (limit > 0 && total > limit)
	if limit > 0 && total > limit {
		matched = matched[:limit]
	}
	out, err := json.Marshal(matched)
	return out, total, more, err
}

// matchesMetricName reports whether name matches filter, ignoring case. A
// filter without "*" matches any name that contains it; with "*" (any run of
// characters) the pattern must match the whole name.
func matchesMetricName(name, filter string) bool {
	name, filter = strings.ToLower(name), strings.ToLower(strings.TrimSpace(filter))
	parts := strings.Split(filter, "*")
	if len(parts) == 1 {
		return strings.Contains(name, filter)
	}
	first, last := parts[0], parts[len(parts)-1]
	if !strings.HasPrefix(name, first) {
		return false
	}
	name = name[len(first):]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(name, part)
		if i < 0 {
			return false
		}
		name = name[i+len(part):]
	}
	return strings.HasSuffix(name, last)
}
