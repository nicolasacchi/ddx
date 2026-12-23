package commands

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"

	"github.com/nicolasacchi/ddx/internal/output"
)

// explicitLimit is the --limit the caller typed, or 0 when there was none (or
// it was 0): no cap.
func explicitLimit() int {
	if !rootCmd.PersistentFlags().Changed("limit") {
		return 0
	}
	return limitFlag
}

// printAllRows prints the rows of a verb whose output gets added up (usage and
// cost records). The first 50 rows of such a list look like a total and are
// not one, so neither the default --limit nor the agent-mode cap applies here.
//
// An explicit --limit does cut the rows, and the note that says so is printed
// even with --quiet. more says that the API has rows that were not read. A
// null list prints as [].
func printAllRows(name string, data json.RawMessage, more bool) error {
	if t := bytes.TrimSpace(data); len(t) == 0 || string(t) == "null" {
		data = json.RawMessage("[]")
	}
	var rows []json.RawMessage
	isList := json.Unmarshal(data, &rows) == nil
	if !more {
		usagecostReportCount(name, len(rows))
	}
	if limit := explicitLimit(); isList && limit > 0 {
		switch {
		case more && len(rows) >= limit:
			emitf(os.Stderr, "%s: --limit %d cut the result to %d rows, more exist; do not add them up as a total\n", name, limit, limit)
		case len(rows) > limit:
			emitf(os.Stderr, "%s: --limit %d cut the result to %d of %d rows; do not add them up as a total\n", name, limit, limit, len(rows))
		}
		if len(rows) > limit {
			cut, err := json.Marshal(rows[:limit])
			if err != nil {
				return err
			}
			data = cut
		}
	}
	return output.PrintData(strings.ReplaceAll(name, " ", "."), data, isJSONMode(), jqFlag)
}
