package commands

import (
	"context"

	"github.com/spf13/cobra"
)

var (
	eventsListQuery   string
	eventsSearchQuery string
	eventsSort        string
)

func init() {
	rootCmd.AddCommand(eventsCmd)
	eventsCmd.AddCommand(eventsListCmd)
	eventsCmd.AddCommand(eventsSearchCmd)

	eventsListCmd.Flags().StringVar(&eventsListQuery, "query", "*", "Event query (source, tags, message)")
	eventsListCmd.Flags().StringVar(&eventsSort, "sort", "-timestamp", "Sort: timestamp or -timestamp")

	eventsSearchCmd.Flags().StringVar(&eventsSearchQuery, "query", "", "Event search query (required)")
	eventsSearchCmd.Flags().StringVar(&eventsSort, "sort", "-timestamp", "Sort order")
	mustRequireFlag(eventsSearchCmd, "query")
}

var eventsCmd = &cobra.Command{
	Use:   "events",
	Short: "Search events (alerts, deployments, custom)",
}

var eventsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List recent events",
	RunE:  runEventsSearch,
}

var eventsSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Search events with query",
	Long: `Search events using Datadog query syntax.

Examples:
  ddx events search --query "source:nagios" --from 24h
  ddx events search --query "env:prod" --from 7d
  ddx events search --query "@monitor_id:123456" --from 30d

Tags and reserved attributes (source, service, status, host) are bare;
other event attributes need the @ prefix (@monitor_id:123456).`,
	RunE: runEventsSearch,
}

func runEventsSearch(cmd *cobra.Command, args []string) error {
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

	// list and search each own a --query variable (list defaults to "*").
	query := eventsSearchQuery
	if cmd.Name() == "list" {
		query = eventsListQuery
	}
	body := eventsSearchBody(query, eventsSort, from, to, pageLimit())

	data, err := c.PostRead(context.Background(), "api/v2/events/search", body)
	if err != nil {
		return err
	}

	return printData("", extractWithMeta(data, "events"))
}

func eventsSearchBody(query, sort string, from, to int64, limit int) map[string]any {
	return map[string]any{
		"filter": map[string]any{
			"query": query,
			"from":  timeToISO(from),
			"to":    timeToISO(to),
		},
		"sort": sort,
		"page": map[string]any{
			"limit": limit,
		},
	}
}
