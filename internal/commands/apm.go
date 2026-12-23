package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"

	"github.com/spf13/cobra"
)

var (
	apmService  string
	apmEnv      string
	apmAllSpans bool
)

func init() {
	rootCmd.AddCommand(apmCmd)
	apmCmd.AddCommand(apmEndpointsCmd)
	apmCmd.AddCommand(apmErrorsCmd)
	apmCmd.AddCommand(apmDependenciesCmd)
	apmCmd.AddCommand(apmStatsCmd)

	apmStatsCmd.Flags().StringVar(&apmService, "service", "", "Service name (required)")
	apmStatsCmd.Flags().StringVar(&apmEnv, "env", "production", "Environment")
	mustRequireFlag(apmStatsCmd, "service")

	apmEndpointsCmd.Flags().StringVar(&apmService, "service", "", "Service name (required)")
	apmEndpointsCmd.Flags().StringVar(&apmEnv, "env", "production", "Environment")
	apmEndpointsCmd.Flags().BoolVar(&apmAllSpans, "all-spans", false, "Count every span of the service, not only received requests: outgoing calls, cache, queries, jobs")
	mustRequireFlag(apmEndpointsCmd, "service")

	apmErrorsCmd.Flags().StringVar(&apmService, "service", "", "Service name (required)")
	apmErrorsCmd.Flags().StringVar(&apmEnv, "env", "production", "Environment")
	mustRequireFlag(apmErrorsCmd, "service")

	apmDependenciesCmd.Flags().StringVar(&apmService, "service", "", "Service name (omit for the dependency map of all services)")
	apmDependenciesCmd.Flags().StringVar(&apmEnv, "env", "production", "Environment")
}

var apmCmd = &cobra.Command{
	Use:   "apm",
	Short: "APM service-level metrics — endpoints, errors, dependencies",
}

var apmEndpointsCmd = &cobra.Command{
	Use:   "endpoints",
	Short: "List the endpoints of a service that receive requests, with count and latency",
	Long: `List the endpoints that receive requests, with request count and latency:
the server spans of the service (@span.kind:server), grouped by resource_name.
Most requests first, so --limit 10 is the top 10; --limit 0 is all.

Each group's compute has c0 = count, c1 = average, c2 = p50, c3 = p75 and
c4 = p99 duration, in nanoseconds.

Only indexed spans count, and Datadog's default sample of them favors slow
requests, errors and rare endpoints: counts are lower than the real traffic, and
order and latency can differ from it. For the real number of requests use the
trace.<operation>.hits metric (last example, with the operation name of your
framework). For errors see "ddx apm errors".

--all-spans counts every span of the service instead, including outgoing HTTP
calls, cache, database queries and jobs.

Examples:
  ddx apm endpoints --service web
  ddx apm endpoints --service web --all-spans
  ddx apm endpoints --service web --env staging
  ddx metrics scalar --reducer sum --queries "top(sum:trace.rack.request.hits{service:web,env:production} by {resource_name}.as_count(), 10, 'sum', 'desc')"`,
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

		query := fmt.Sprintf("service:%s env:%s", apmService, apmEnv)
		if !apmAllSpans {
			query += " " + serverSpans
		}
		body := spanAggregateBody(query, from, to, "resource_name", limitFlag, latencyComputes()...)

		data, err := c.PostRead(context.Background(), "api/v2/spans/analytics/aggregate", body)
		if err != nil {
			return err
		}
		noteGroupsAtLimit(data, []paGroup{{"resource_name", limitFlag}}, "--limit")
		noteEndpoints(data, query, apmAllSpans)

		return printData("", data)
	},
}

// serverSpans selects the spans that handle a request received by the service.
// Not @_top_level:1: that also holds on outgoing calls and jobs, and is missing
// on a server span whose parent (such as a proxy span) is in the same service.
// Not type:web: a framework's controller span has it too, so requests count twice.
const serverSpans = "@span.kind:server"

// noteEndpoints says on stderr that the counts of "apm endpoints" come from a
// sample, or explains an empty answer.
func noteEndpoints(data json.RawMessage, query string, allSpans bool) {
	if quietFlag {
		return
	}
	if len(aggregateGroups(data)) > 0 {
		emitln(os.Stderr, "note: counts and latency cover indexed spans only, a sample of the traffic: see --help for the real number of requests")
		return
	}
	hint := "check --service, --env and --from"
	if !allSpans {
		hint += ", or use --all-spans if the service receives no requests or its tracer does not set span.kind"
	}
	emitf(os.Stderr, "note: no indexed spans match %q: %s\n", query, hint)
}

var apmErrorsCmd = &cobra.Command{
	Use:   "errors",
	Short: "List the resources of a service with most error spans",
	Long: `Count the error spans of a service by resource_name. Every kind of span counts:
received requests, outgoing calls, database queries, jobs.
Most errors first, so --limit 10 is the top 10; --limit 0 is all.

Examples:
  ddx apm errors --service web
  ddx apm errors --service web --from 24h`,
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

		body := spanAggregateBody(
			fmt.Sprintf("service:%s env:%s status:error", apmService, apmEnv),
			from, to, "resource_name", limitFlag,
		)

		data, err := c.PostRead(context.Background(), "api/v2/spans/analytics/aggregate", body)
		if err != nil {
			return err
		}
		noteGroupsAtLimit(data, []paGroup{{"resource_name", limitFlag}}, "--limit")

		return printData("", data)
	},
}

var apmDependenciesCmd = &cobra.Command{
	Use:   "dependencies",
	Short: "List upstream and downstream dependencies for a service",
	Long: `List a service's immediate upstream and downstream services
(GET api/v1/service_dependencies/{service}). Omit --service to get the
dependency map of every service in --env.

Examples:
  ddx apm dependencies --service web
  ddx apm dependencies --env staging --from 24h`,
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

		path, params := apmDependenciesRequest(apmService, apmEnv, from, to)
		data, err := c.Get(context.Background(), path, params)
		if err != nil {
			return err
		}

		return printData("", data)
	},
}

// apmDependenciesRequest picks the per-service endpoint when service is set,
// the global map otherwise. env is required and start/end optional per
// https://docs.datadoghq.com/api/latest/service-dependencies/get-one-apm-services-dependencies
func apmDependenciesRequest(service, env string, from, to int64) (string, url.Values) {
	params := url.Values{}
	params.Set("env", env)
	params.Set("start", fmt.Sprintf("%d", from))
	params.Set("end", fmt.Sprintf("%d", to))
	if service == "" {
		return "api/v1/service_dependencies", params
	}
	return "api/v1/service_dependencies/" + url.PathEscape(service), params
}

var apmStatsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Span count and latency percentiles (p50/p75/p99) per resource",
	Long: `Count the spans of a service by resource_name, with their latency. Every kind of
span counts: received requests, outgoing calls, database queries, jobs. For
received requests only, use "ddx apm endpoints", whose help also explains why
counts and latency come from a sample of the traffic.

Each group's compute has c0 = count, c1 = average, c2 = p50, c3 = p75 and
c4 = p99 duration, in nanoseconds.
Most spans first, so --limit 10 is the top 10; --limit 0 is all.

Examples:
  ddx apm stats --service web
  ddx apm stats --service web --from 4h`,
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

		body := spanAggregateBody(
			fmt.Sprintf("service:%s env:%s", apmService, apmEnv),
			from, to, "resource_name", limitFlag, latencyComputes()...,
		)

		data, err := c.PostRead(context.Background(), "api/v2/spans/analytics/aggregate", body)
		if err != nil {
			return err
		}
		noteGroupsAtLimit(data, []paGroup{{"resource_name", limitFlag}}, "--limit")

		return printData("", data)
	},
}

// latencyComputes are the average, p50, p75 and p99 duration: c1 to c4 of an
// answer to spanAggregateBody.
func latencyComputes() []map[string]any {
	var computes []map[string]any
	for _, agg := range []string{"avg", "pc50", "pc75", "pc99"} {
		computes = append(computes, map[string]any{"type": "total", "aggregation": agg, "metric": "@duration"})
	}
	return computes
}

// spanAggregateBody counts spans (c0) by a facet, most first; extra computes
// follow as c1, c2...
func spanAggregateBody(query string, from, to int64, groupByFacet string, limit int, extra ...map[string]any) map[string]any {
	return map[string]any{
		"data": map[string]any{
			"type": "aggregate_request",
			"attributes": map[string]any{
				"filter": map[string]any{
					"query": query,
					"from":  timeToISO(from),
					"to":    timeToISO(to),
				},
				"compute": append([]map[string]any{{"type": "total", "aggregation": "count"}}, extra...),
				"group_by": []map[string]any{
					{
						"facet": groupByFacet,
						"limit": limit,
						"sort":  measureSort(aggregateCompute("count"), "desc"),
					},
				},
			},
		},
	}
}
