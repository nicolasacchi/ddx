package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"

	"github.com/nicolasacchi/ddx/internal/client"
	"github.com/tidwall/gjson"
)

// maxListPages stops an endpoint that never ends.
const maxListPages = 100

// pagedList describes a list endpoint that is read page by page. The zero
// values fit most v2 lists: page[number] from 0, page[size] of at most 100,
// rows in "data".
type pagedList struct {
	name   string // label of the stderr notes, e.g. "teams"
	path   string
	params url.Values // filters, without the paging parameters

	pageParam string // default page[number]
	sizeParam string // default page[size]
	byOffset  bool   // pageParam counts rows, not pages
	firstPage int
	maxSize   int // the largest page the API documents; default 100
	// pageOneRepeats is for a list that may give the same rows for page 0 and
	// page 1, so that a repeated second page is not the end.
	pageOneRepeats bool

	totalPath string                                           // gjson path of the total number of matching rows; "" = the API gives none
	rows      func(json.RawMessage) ([]json.RawMessage, error) // default: the array in "data"
}

// readList reads the pages of a list until it has limit rows (0 = all) and
// returns them with the total the API reports (0 = none). It asks for one row
// more than the limit, so it knows whether others exist.
//
// A note on stderr says when the list is cut: at the limit it is hidden by
// --quiet; a list that was meant to be complete and is not is always reported.
func readList(c *client.Client, l pagedList, limit int) ([]json.RawMessage, int, error) {
	if l.pageParam == "" {
		l.pageParam = "page[number]"
	}
	if l.sizeParam == "" {
		l.sizeParam = "page[size]"
	}
	if l.maxSize == 0 {
		l.maxSize = 100
	}
	if l.rows == nil {
		l.rows = func(raw json.RawMessage) ([]json.RawMessage, error) { return rowsAt(raw, "data") }
	}
	size := l.maxSize
	if limit > 0 && limit < size {
		size = limit + 1
	}

	all := []json.RawMessage{}
	total, next := 0, l.firstPage
	var first json.RawMessage // the first row of the previous page
	for page := 0; ; page++ {
		if page == maxListPages {
			emitf(os.Stderr, "%s: INCOMPLETE: stopped after %d rows, more may exist\n", l.name, len(all))
			return all, total, nil
		}
		params := url.Values{}
		for k, v := range l.params {
			params[k] = v
		}
		params.Set(l.sizeParam, strconv.Itoa(size))
		params.Set(l.pageParam, strconv.Itoa(next))
		raw, err := c.Get(context.Background(), l.path, params)
		if err != nil {
			return nil, 0, err
		}
		rows, err := l.rows(raw)
		if err != nil {
			return nil, 0, fmt.Errorf("%s: %w", l.name, err)
		}
		if l.totalPath != "" {
			// A page past the end may give no total: keep the one known.
			total = max(total, int(gjson.GetBytes(raw, l.totalPath).Int()))
		}
		// An endpoint that does not page answers every request with the same rows.
		repeated := len(rows) > 0 && bytes.Equal(rows[0], first)
		if !repeated {
			all = append(all, rows...)
		}
		if limit > 0 && len(all) > limit {
			noteListCut(l.name, limit, total)
			return all[:limit], total, nil
		}
		switch {
		case repeated && l.pageOneRepeats && page == 1:
			next++
			continue
		case len(rows) == 0 || repeated:
			if total > len(all) {
				emitf(os.Stderr, "%s: INCOMPLETE: read %d of %d\n", l.name, len(all), total)
			}
			return all, total, nil
		case total > 0 && len(all) >= total, total == 0 && len(rows) < size:
			return all, total, nil
		}
		first = rows[0]
		if l.byOffset {
			next += len(rows)
		} else {
			next++
		}
	}
}

// noteListCut says on stderr that --limit cut a list.
func noteListCut(name string, shown, total int) {
	if quietFlag {
		return
	}
	of := ""
	if total > shown {
		of = fmt.Sprintf(" of %d", total)
	}
	emitf(os.Stderr, "%s: showing %d%s, more results exist; raise --limit (0 = all)\n", name, shown, of)
}

// rowsAt returns the array at a key of a response. A missing or null key is an
// empty list.
func rowsAt(raw json.RawMessage, key string) ([]json.RawMessage, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("unexpected response: %w", err)
	}
	if body[key] == nil {
		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(body[key], &rows); err != nil {
		return nil, fmt.Errorf("unexpected response: %w", err)
	}
	return rows, nil
}

// rowsOf reads a response that is itself an array.
func rowsOf(raw json.RawMessage) ([]json.RawMessage, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("unexpected response: %w", err)
	}
	return rows, nil
}

// joinRows turns rows back into one JSON array.
func joinRows(rows []json.RawMessage) json.RawMessage {
	if rows == nil {
		return json.RawMessage("[]")
	}
	out, _ := json.Marshal(rows)
	return out
}
