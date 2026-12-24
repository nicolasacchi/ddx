package commands

import (
	"context"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"
)

var cicdQuery string

func init() {
	rootCmd.AddCommand(cicdCmd)
	cicdCmd.AddCommand(cicdPipelinesCmd)
	cicdCmd.AddCommand(cicdTestsCmd)

	cicdPipelinesCmd.Flags().StringVar(&cicdQuery, "query", "*", "Pipeline query")
	cicdTestsCmd.Flags().StringVar(&cicdQuery, "query", "*", "Test query")
}

// cicdParams builds the query for the CI pipeline/test event list endpoints:
// the search query plus the global --from/--to window and --limit. Without
// them the API applies its own defaults (page[limit] is 10), whatever the
// flags said.
func cicdParams(query string) (url.Values, error) {
	from, err := parseFrom()
	if err != nil {
		return nil, err
	}
	to, err := parseTo()
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	if query != "" && query != "*" {
		params.Set("filter[query]", query)
	}
	params.Set("filter[from]", timeToISO(from))
	params.Set("filter[to]", timeToISO(to))
	params.Set("page[limit]", strconv.Itoa(pageLimit()))
	return params, nil
}

var cicdCmd = &cobra.Command{
	Use:   "cicd",
	Short: "CI/CD pipeline and test insights",
}

var cicdPipelinesCmd = &cobra.Command{
	Use:   "pipelines",
	Short: "List CI pipelines",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		params, err := cicdParams(cicdQuery)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v2/ci/pipelines/events", params)
		if err != nil {
			return err
		}
		return printData("", extractWithMeta(data, "cicd pipelines"))
	},
}

var cicdTestsCmd = &cobra.Command{
	Use:   "tests",
	Short: "List CI test events",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		params, err := cicdParams(cicdQuery)
		if err != nil {
			return err
		}
		data, err := c.Get(context.Background(), "api/v2/ci/tests/events", params)
		if err != nil {
			return err
		}
		return printData("", extractWithMeta(data, "cicd tests"))
	},
}
