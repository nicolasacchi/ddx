package commands

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(syntheticsCmd)
	syntheticsCmd.AddCommand(syntheticsListCmd)
	syntheticsCmd.AddCommand(syntheticsGetCmd)
}

var syntheticsCmd = &cobra.Command{
	Use:   "synthetics",
	Short: "Manage synthetic tests",
}

var syntheticsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List synthetic tests",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		// Every test: the API returns 100 per call.
		rows, total, err := readList(c, pagedList{
			name: "synthetics", path: "api/v1/synthetics/tests", pageParam: "page_number", sizeParam: "page_size", totalPath: "total",
			rows: func(raw json.RawMessage) ([]json.RawMessage, error) { return rowsAt(raw, "tests") },
		}, 0)
		if err != nil {
			return err
		}
		out, _ := json.Marshal(map[string]any{"tests": rows, "total": max(total, len(rows))})
		return printData("", out)
	},
}

var syntheticsGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get synthetic test details",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v1/synthetics/tests/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}
