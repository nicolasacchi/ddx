package commands

import (
	"context"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(slosCmd)
	slosCmd.AddCommand(slosListCmd)
	slosCmd.AddCommand(slosGetCmd)
	slosCmd.AddCommand(slosHistoryCmd)
}

var slosCmd = &cobra.Command{
	Use:     "slos",
	Aliases: []string{"slo"},
	Short:   "Manage Service Level Objectives",
}

var slosListCmd = &cobra.Command{
	Use:   "list",
	Short: "List SLOs",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		// Every SLO: the API returns 1,000 per call. total_filtered_count is only
		// the size of the page, whatever the documentation says.
		rows, _, err := readList(c, pagedList{
			name: "slos", path: "api/v1/slo",
			pageParam: "offset", sizeParam: "limit", byOffset: true, maxSize: 1000, totalPath: "metadata.page.total_count",
		}, 0)
		if err != nil {
			return err
		}
		return printData("", joinRows(rows))
	},
}

var slosGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get SLO details",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v1/slo/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

var slosHistoryCmd = &cobra.Command{
	Use:   "history <id>",
	Short: "Get SLO history",
	Long: `Get an SLO's history (SLI, error budget) over the --from/--to window.

Examples:
  ddx slos history <id> --from 7d
  ddx slos history <id> --from 30d --jq data.overall.sli_value

Without --from the window is the global default (1h).`,
	Args: cobra.ExactArgs(1),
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

		params := buildSLOHistoryParams(from, to)

		data, err := c.Get(context.Background(), "api/v1/slo/"+url.PathEscape(args[0])+"/history", params)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}

// buildSLOHistoryParams builds the query for GET /api/v1/slo/{id}/history,
// which requires from_ts/to_ts as int64 epoch seconds (not RFC3339).
func buildSLOHistoryParams(from, to int64) url.Values {
	params := url.Values{}
	params.Set("from_ts", strconv.FormatInt(from, 10))
	params.Set("to_ts", strconv.FormatInt(to, 10))
	return params
}
