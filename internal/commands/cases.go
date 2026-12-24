package commands

import (
	"context"
	"net/url"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(casesCmd)
	casesCmd.AddCommand(casesListCmd)
	casesCmd.AddCommand(casesGetCmd)
}

var casesCmd = &cobra.Command{
	Use:   "cases",
	Short: "Case management",
}

var casesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List cases",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		// Pages start at 1: the API answers 400 for page 0, although its
		// documentation gives 0 as the default. meta.page.total is a number of
		// pages, not of rows.
		rows, _, err := readList(c, pagedList{name: "cases", path: "api/v2/cases", firstPage: 1}, limitFlag)
		if err != nil {
			return err
		}
		return printData("", joinRows(rows))
	},
}

var casesGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Get case details",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v2/cases/"+url.PathEscape(args[0]), nil)
		if err != nil {
			return err
		}
		return printData("", data)
	},
}
