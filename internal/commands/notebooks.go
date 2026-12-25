package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var (
	notebooksQuery string
	notebooksSort  string
	nbName         string
	nbCells        string
	nbType         string
	nbTimeSpan     string
	nbAppend       bool
)

func init() {
	rootCmd.AddCommand(notebooksCmd)
	notebooksCmd.AddCommand(notebooksListCmd)
	notebooksCmd.AddCommand(notebooksGetCmd)
	notebooksCmd.AddCommand(notebooksSearchCmd)
	notebooksCmd.AddCommand(notebooksCreateCmd)
	notebooksCmd.AddCommand(notebooksEditCmd)
	notebooksCmd.AddCommand(notebooksDeleteCmd)

	notebooksSearchCmd.Flags().StringVar(&notebooksQuery, "query", "", "Search by name or content")
	notebooksSearchCmd.Flags().StringVar(&notebooksSort, "sort", "modified", "Sort field: modified, created, name")

	notebooksCreateCmd.Flags().StringVar(&nbName, "name", "", "Notebook name (required)")
	notebooksCreateCmd.Flags().StringVar(&nbCells, "cells", "", "JSON cells array, @file.json, or @- for stdin (required)")
	notebooksCreateCmd.Flags().StringVar(&nbType, "type", "investigation", "Type: investigation, postmortem, runbook, documentation, report")
	notebooksCreateCmd.Flags().StringVar(&nbTimeSpan, "time-span", "1h", "Time span: "+strings.Join(notebookTimeSpans, ", "))
	mustRequireFlag(notebooksCreateCmd, "name")
	mustRequireFlag(notebooksCreateCmd, "cells")

	notebooksEditCmd.Flags().StringVar(&nbCells, "cells", "", "JSON cells array, @file.json, or @- for stdin (required)")
	notebooksEditCmd.Flags().BoolVar(&nbAppend, "append", false, "Append cells instead of replacing")
	mustRequireFlag(notebooksEditCmd, "cells")
}

var notebooksCmd = &cobra.Command{
	Use:   "notebooks",
	Short: "Manage Datadog notebooks",
}

var notebooksListCmd = &cobra.Command{
	Use:   "list",
	Short: "List notebooks",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		params := url.Values{}
		params.Set("count", strconv.Itoa(pageLimit()))

		data, err := c.Get(context.Background(), "api/v1/notebooks", params)
		if err != nil {
			return err
		}

		return printData("", extractWithMeta(data, "notebooks"))
	},
}

var notebooksGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get notebook details",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v1/notebooks/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var notebooksSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search notebooks by name or content",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		params := url.Values{}
		if notebooksQuery != "" {
			params.Set("query", notebooksQuery)
		}
		params.Set("sort_field", notebooksSort)
		params.Set("count", strconv.Itoa(pageLimit()))

		data, err := c.Get(context.Background(), "api/v1/notebooks", params)
		if err != nil {
			return err
		}

		return printData("", extractWithMeta(data, "notebooks"))
	},
}

var notebooksCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a notebook with typed cells",
	Long: `Create a notebook with markdown, metric, and log cells.

Cell JSON format:
  [{"type":"markdown","data":"# Title"},
   {"type":"metric","data":"avg:system.cpu.user{*}","title":"CPU"},
   {"type":"logs","data":"service:web status:error","title":"Errors"}]

A metric cell graphs a metric query, a logs cell the number of logs that match a
log search. title is optional, and not for markdown. Another type or key is an
error, and nothing is sent.

Examples:
  ddx notebooks create --name "Investigation" --cells '[{"type":"markdown","data":"# Summary"}]'
  ddx notebooks create --name "Report" --cells @cells.json --type report`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if !slices.Contains(notebookTimeSpans, nbTimeSpan) {
			return validationError(fmt.Sprintf("invalid --time-span %q", nbTimeSpan), "use one of "+strings.Join(notebookTimeSpans, ", "))
		}
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		// Parse cells
		var cells []map[string]any
		cellsJSON, err := nbReadCells(nbCells, cmd.InOrStdin())
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(cellsJSON), &cells); err != nil {
			return fmt.Errorf("invalid --cells JSON: %w", err)
		}

		apiCells, err := notebookCells(cells)
		if err != nil {
			return err
		}

		body := map[string]any{
			"data": map[string]any{
				"type": "notebooks",
				"attributes": map[string]any{
					"name":   nbName,
					"status": "published",
					"time": map[string]any{
						"live_span": nbTimeSpan,
					},
					"cells":    apiCells,
					"metadata": map[string]any{"type": nbType},
				},
			},
		}

		data, err := c.Post(context.Background(), "api/v1/notebooks", body)
		if err != nil {
			return err
		}

		return printData("", data)
	},
}

// notebookTimeSpans are the values of the API's WidgetLiveSpan.
var notebookTimeSpans = []string{"1m", "5m", "10m", "15m", "30m", "1h", "4h", "1d", "2d", "1w", "1mo", "3mo", "6mo", "week_to_date", "month_to_date", "1y", "alert"}

// notebookCells turns the simple cells of notebooks create into the cells of the
// API. A cell that cannot be sent as written is an error: it is never left out.
func notebookCells(cells []map[string]any) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(cells))
	for i, cell := range cells {
		invalid := func(format string, args ...any) error {
			return validationError(fmt.Sprintf("--cells: cell %d: ", i+1)+fmt.Sprintf(format, args...), "nothing was sent")
		}
		for key := range cell {
			if key != "type" && key != "data" && key != "title" {
				return nil, invalid("unknown key %q (use type, data and title)", key)
			}
		}
		data, ok := cell["data"].(string)
		if !ok || data == "" {
			return nil, invalid("data must be a text that is not empty")
		}
		title, hasTitle := cell["title"]
		if _, ok := title.(string); hasTitle && !ok {
			return nil, invalid("title must be a text")
		}

		var definition map[string]any
		attributes := map[string]any{}
		switch cell["type"] {
		case "markdown":
			if hasTitle {
				return nil, invalid("a markdown cell has no title: write it in data, as \"# Title\"")
			}
			definition = map[string]any{"type": "markdown", "text": data}
		case "metric":
			definition = map[string]any{
				"type":     "timeseries",
				"requests": []map[string]any{{"q": data, "display_type": "line"}},
			}
			attributes["graph_size"] = "m"
		case "logs":
			definition = map[string]any{
				"type": "timeseries",
				"requests": []map[string]any{{
					"response_format": "timeseries",
					"queries": []map[string]any{{
						"data_source": "logs",
						"name":        "query0",
						"search":      map[string]any{"query": data},
						"compute":     map[string]any{"aggregation": "count"},
					}},
					"formulas": []map[string]any{{"formula": "query0"}},
				}},
			}
		default:
			return nil, invalid("unknown type %v (use markdown, metric or logs)", cell["type"])
		}
		if hasTitle {
			definition["title"] = title
		}
		attributes["definition"] = definition
		out = append(out, map[string]any{"type": "notebook_cells", "attributes": attributes})
	}
	return out, nil
}

var notebooksEditCmd = &cobra.Command{
	Use:   "edit <id>",
	Short: "Edit a notebook's cells (without --append: replaces all cells, needs --yes)",
	Long: `Replace the cells of a notebook, or add cells with --append. The cells are in the
format of the API ("type":"notebook_cells"), as "ddx notebooks get" prints them.

The API takes the whole notebook, so ddx reads it first and sends back its name,
time, status, metadata and template variables as they are. When it cannot be
read, nothing is changed.

The API has no field to send the tags and the dropdown templates of a notebook.
If they are gone after the change, a warning prints the values they had.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		cellsJSON, err := nbReadCells(nbCells, cmd.InOrStdin())
		if err != nil {
			return err
		}
		var cells []json.RawMessage
		if err := json.Unmarshal([]byte(cellsJSON), &cells); err != nil {
			return fmt.Errorf("invalid --cells JSON: it must be an array of cells: %w", err)
		}
		if cells == nil { // null
			return validationError("invalid --cells JSON: it must be an array of cells", "")
		}

		if !nbAppend {
			// Without --append the cells REPLACE everything in the notebook.
			if dryRun() {
				emitf(cmd.OutOrStdout(), "--dry-run: would replace all cells of notebook %s, no changes made\n", args[0])
				return nil
			}
			if err := requireConfirm(fmt.Sprintf("replacing all cells of notebook %s (use --append to keep existing cells)", args[0])); err != nil {
				return err
			}
		}

		path := "api/v1/notebooks/" + url.PathEscape(args[0])
		existing, err := c.Get(context.Background(), path, nil)
		if err != nil {
			return fmt.Errorf("fetch existing notebook: %w", err)
		}
		attributes, err := notebookUpdate(existing, cells, nbAppend)
		if err != nil {
			return fmt.Errorf("notebook %s was not changed: %w", args[0], err)
		}

		body := map[string]any{
			"data": map[string]any{
				"type":       "notebooks",
				"attributes": attributes,
			},
		}
		data, err := c.Put(context.Background(), path, body)
		if err != nil {
			return err
		}
		if lost := lostNotebookAttributes(existing, data); len(lost) > 0 {
			emitf(cmd.ErrOrStderr(), "warning: the notebook had %s before this change and has none in the answer: the API has no field to send them, so put them back in Datadog\n", strings.Join(lost, " and "))
		}

		return printData("", data)
	},
}

// lostNotebookAttributes returns, as "name value", the attributes that a notebook
// has but its PUT does not take, when they are set before and empty after.
func lostNotebookAttributes(before, after json.RawMessage) (lost []string) {
	read := func(data json.RawMessage, key string) string {
		var nb struct {
			Data struct {
				Attributes map[string]json.RawMessage `json:"attributes"`
			} `json:"data"`
		}
		var list []json.RawMessage
		if json.Unmarshal(data, &nb) != nil || json.Unmarshal(nb.Data.Attributes[key], &list) != nil {
			return ""
		}
		if len(list) == 0 {
			return ""
		}
		value, _ := json.Marshal(list)
		return string(value)
	}
	for _, key := range []string{"tags", "dropdown_templates"} {
		if value := read(before, key); value != "" && read(after, key) == "" {
			lost = append(lost, key+" "+value)
		}
	}
	return lost
}

// notebookUpdate builds the attributes of the notebook PUT: the new cells, after
// the current ones with keep, and every other attribute as it was read. The API
// requires name and time; without them the answer was not a notebook.
func notebookUpdate(existing json.RawMessage, cells []json.RawMessage, keep bool) (map[string]json.RawMessage, error) {
	var nb struct {
		Data struct {
			Attributes map[string]json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(existing, &nb); err != nil {
		return nil, fmt.Errorf("parse notebook: %w", err)
	}
	current := nb.Data.Attributes
	for _, required := range []string{"name", "time", "cells"} {
		v, ok := current[required]
		if !ok || (string(v) == "null" && required != "time") { // the API allows a null time
			return nil, fmt.Errorf("the notebook that was read has no %s", required)
		}
	}
	attributes := map[string]json.RawMessage{}
	for _, key := range []string{"name", "time", "status", "metadata", "template_variables"} {
		if v, ok := current[key]; ok {
			attributes[key] = v
		}
	}
	added, err := json.Marshal(cells)
	if err != nil {
		return nil, fmt.Errorf("encode cells: %w", err)
	}
	if keep {
		if added, err = mergeNotebookCells(current["cells"], added); err != nil {
			return nil, err
		}
	}
	attributes["cells"] = added
	return attributes, nil
}

// nbReadCells resolves a --cells value: inline JSON is returned as is,
// "@path" reads the JSON from a file and "@-" from stdin.
func nbReadCells(value string, stdin io.Reader) (string, error) {
	if !strings.HasPrefix(value, "@") {
		return value, nil
	}
	path := value[1:]
	var (
		data []byte
		err  error
	)
	switch path {
	case "":
		return "", fmt.Errorf("--cells @: missing file name (use @cells.json, or @- for stdin)")
	case "-":
		data, err = io.ReadAll(stdin)
	default:
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read --cells %s: %w", value, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return "", fmt.Errorf("--cells %s is empty", value)
	}
	return string(data), nil
}

// mergeNotebookCells returns existing + added as one JSON array. Any parse
// error is returned: silently treating a malformed side as empty would make the
// PUT overwrite the notebook's real cells.
func mergeNotebookCells(existing, added json.RawMessage) (json.RawMessage, error) {
	var existingCells, newCells []json.RawMessage
	if len(existing) > 0 && string(existing) != "null" {
		if err := json.Unmarshal(existing, &existingCells); err != nil {
			return nil, fmt.Errorf("parse existing notebook cells: %w", err)
		}
	}
	if err := json.Unmarshal(added, &newCells); err != nil {
		return nil, fmt.Errorf("--cells must be a JSON array of cells: %w", err)
	}
	merged, err := json.Marshal(append(existingCells, newCells...))
	if err != nil {
		return nil, fmt.Errorf("encode merged cells: %w", err)
	}
	return merged, nil
}

var notebooksDeleteCmd = &cobra.Command{
	Use:   "delete <id>",
	Short: "Delete a notebook",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		if dryRun() {
			emitf(cmd.OutOrStdout(), "--dry-run: would delete notebook %s, no changes made\n", args[0])
			return nil
		}
		if err := requireConfirm(fmt.Sprintf("deleting notebook %s", args[0])); err != nil {
			return err
		}
		if err := c.Delete(context.Background(), "api/v1/notebooks/"+url.PathEscape(args[0])); err != nil {
			return err
		}
		if !quietFlag {
			emitf(cmd.OutOrStdout(), "Notebook %s deleted\n", args[0])
		}
		return nil
	},
}
