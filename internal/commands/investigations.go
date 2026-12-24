package commands

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"
)

// api/v2/security_monitoring/investigations -> 404.
// This is Bits AI investigations (x-unstable/preview), not Security Monitoring.
// Repointed to api/v2/bits-ai/investigations below.
var driftInvestigationsMonitorID string

func init() {
	rootCmd.AddCommand(investigationsCmd)
	investigationsCmd.AddCommand(investigationsListCmd)
	investigationsCmd.AddCommand(investigationsGetCmd)

	investigationsListCmd.Flags().StringVar(&driftInvestigationsMonitorID, "monitor-id", "", "Filter investigations by monitor ID (filter[monitor_id])")
}

var investigationsCmd = &cobra.Command{
	Use:   "investigations",
	Short: "Bits AI investigations",
}

var investigationsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List Bits AI investigations",
	Long: `List Bits AI investigations for the organization (GET api/v2/bits-ai/investigations).
This is a preview/x-unstable Datadog API and may change.

--limit drives offset pagination (page[offset]/page[limit], max 100/page):
requesting more than 100 fetches additional pages until --limit is reached
(0 = all) or the API reports no more results.

Examples:
  ddx investigations list
  ddx investigations list --monitor-id 12345678 --limit 10`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		if driftInvestigationsMonitorID != "" {
			if _, err := strconv.ParseInt(driftInvestigationsMonitorID, 10, 64); err != nil {
				return fmt.Errorf("--monitor-id must be an integer, got %q", driftInvestigationsMonitorID)
			}
		}

		params := url.Values{}
		if driftInvestigationsMonitorID != "" {
			params.Set("filter[monitor_id]", driftInvestigationsMonitorID)
		}
		rows, total, err := readList(c, pagedList{
			name: "investigations", path: "api/v2/bits-ai/investigations", params: params,
			pageParam: "page[offset]", sizeParam: "page[limit]", byOffset: true, totalPath: "meta.page.total",
		}, limitFlag)
		if err != nil {
			return err
		}
		if total > 0 && !quietFlag {
			emitf(cmd.ErrOrStderr(), "investigations: %d total\n", total)
		}
		return printData("investigations.list", flattenV2Items(joinRows(rows)))
	},
}

var investigationsGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get a Bits AI investigation by ID (includes conclusions)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v2/bits-ai/investigations/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}
