package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var (
	hostsFilter  string
	hostsTag     string
	hostsGroupBy []string
	hostsSortBy  string

	irHostsListAll bool
)

func init() {
	rootCmd.AddCommand(hostsCmd)
	hostsCmd.AddCommand(hostsListCmd)
	hostsCmd.AddCommand(hostsQueryCmd)

	hostsListCmd.Flags().StringVar(&hostsFilter, "filter", "", "Filter hosts by name (substring match)")
	hostsListCmd.Flags().BoolVar(&irHostsListAll, "all", false, "Fetch every page (loops start/count pagination until total_matching is reached, capped at 20 pages)")

	hostsQueryCmd.Flags().StringVar(&hostsTag, "tag", "", "Filter by tag (e.g., env:production, cluster_name:my-cluster)")
	hostsQueryCmd.Flags().StringArrayVar(&hostsGroupBy, "group-by", nil, "Count hosts by field(s): comma list, repeatable (e.g., instance_type or \"os,instance_type\")")
	hostsQueryCmd.Flags().StringVar(&hostsSortBy, "sort", "", "Sort by field (e.g., name, apps)")
}

var hostsCmd = &cobra.Command{
	Use:   "hosts",
	Short: "List and query infrastructure hosts",
}

var hostsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List monitored hosts",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		if irHostsListAll || limitFlag == 0 {
			const pageSize = 1000 // v1 hosts "count" max, per spec
			fetch := func(offset, size int) ([]json.RawMessage, int, error) {
				params := url.Values{}
				if hostsFilter != "" {
					params.Set("filter", hostsFilter)
				}
				params.Set("start", strconv.Itoa(offset))
				params.Set("count", strconv.Itoa(size))
				params.Set("include_muted_hosts_data", "true")
				data, err := c.Get(context.Background(), "api/v1/hosts", params)
				if err != nil {
					return nil, 0, err
				}
				return irParseHostsPage(data)
			}
			items, total, err := paginateOffset(fetch, pageSize, 20)
			if err != nil {
				return err
			}
			if total > len(items) {
				fmt.Fprintf(os.Stderr, "hosts.list: INCOMPLETE: read %d of %d\n", len(items), total)
			}
			out, _ := json.Marshal(items)
			return printData("", out)
		}

		params := url.Values{}
		if hostsFilter != "" {
			params.Set("filter", hostsFilter)
		}
		params.Set("count", strconv.Itoa(limitFlag))
		params.Set("include_muted_hosts_data", "true")

		data, err := c.Get(context.Background(), "api/v1/hosts", params)
		if err != nil {
			return err
		}

		hostList, total, perr := irParseHostsPage(data)
		if perr != nil || hostList == nil {
			return printData("", data)
		}
		if total > len(hostList) && !quietFlag {
			fmt.Fprintf(os.Stderr, "hosts.list: showing %d of %d (use --all to fetch every page)\n", len(hostList), total)
		}
		out, _ := json.Marshal(hostList)
		return printData("", out)
	},
}

// irParseHostsPage parses one page of a GET /api/v1/hosts response into the
// host_list array plus total_matching (the "total items matching this
// filter" count — separate from total_returned, which is just len(host_list)
// for this page). Pure — no network — so it's directly unit-testable.
func irParseHostsPage(raw json.RawMessage) ([]json.RawMessage, int, error) {
	var resp struct {
		HostList      []json.RawMessage `json:"host_list"`
		TotalMatching int               `json:"total_matching"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, 0, fmt.Errorf("parse hosts response: %w", err)
	}
	return resp.HostList, resp.TotalMatching, nil
}

var hostsQueryCmd = &cobra.Command{
	Use:   "query",
	Short: "Query hosts with tag filtering and grouping",
	Long: `Query hosts with tag-based filtering and optional grouping.

Examples:
  ddx hosts query --tag "env:production"
  ddx hosts query --tag "cluster_name:my-cluster" --group-by instance_type
  ddx hosts query --tag "env:production" --group-by os
  ddx hosts query --group-by "os,instance_type"   # keys are "<os>,<instance_type>"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		groupBy, err := splitGroupBy(hostsGroupBy)
		if err != nil {
			return err
		}
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		params := url.Values{}
		if hostsTag != "" {
			params.Set("filter", hostsTag)
		}
		params.Set("count", "1000") // fetch all for grouping
		params.Set("include_muted_hosts_data", "true")

		data, err := c.Get(context.Background(), "api/v1/hosts", params)
		if err != nil {
			return err
		}

		var resp struct {
			HostList []map[string]any `json:"host_list"`
			Total    int              `json:"total_matching"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return printData("", data)
		}

		// Filter by tag if the API filter wasn't precise enough
		if hostsTag != "" && strings.Contains(hostsTag, ":") {
			filtered := filterHostsByTag(resp.HostList, hostsTag)
			resp.HostList = filtered
		}

		// Group by field if requested
		if len(groupBy) > 0 {
			groups := groupHostsBy(resp.HostList, groupBy)
			out, _ := json.Marshal(groups)
			return printData("", out)
		}

		out, _ := json.Marshal(resp.HostList)
		return printData("", out)
	},
}

func filterHostsByTag(hosts []map[string]any, tag string) []map[string]any {
	var result []map[string]any
	for _, h := range hosts {
		if hostHasTag(h, tag) {
			result = append(result, h)
		}
	}
	return result
}

func hostHasTag(host map[string]any, tag string) bool {
	// Check tags_by_source — each source has an array of tag strings
	if tbs, ok := host["tags_by_source"].(map[string]any); ok {
		for _, tags := range tbs {
			if tagArr, ok := tags.([]any); ok {
				for _, t := range tagArr {
					if s, ok := t.(string); ok && s == tag {
						return true
					}
				}
			}
		}
	}
	return false
}

// groupHostsBy counts hosts per value of fields. With several fields the key is
// their values joined by commas, in the order given.
func groupHostsBy(hosts []map[string]any, fields []string) map[string]int {
	groups := map[string]int{}
	for _, h := range hosts {
		vals := make([]string, len(fields))
		for i, f := range fields {
			vals[i] = extractHostField(h, f)
		}
		groups[strings.Join(vals, ",")]++
	}
	return groups
}

func extractHostField(host map[string]any, field string) string {
	// Direct field lookup
	if v, ok := host[field]; ok {
		return fmt.Sprintf("%v", v)
	}
	// Check meta (e.g., meta.instance_type for some hosts)
	if meta, ok := host["meta"].(map[string]any); ok {
		if v, ok := meta[field]; ok {
			return fmt.Sprintf("%v", v)
		}
		// Check meta.gohai — it's a JSON string containing platform.instance_type
		if gohaiStr, ok := meta["gohai"].(string); ok && gohaiStr != "" {
			var gohai map[string]any
			if json.Unmarshal([]byte(gohaiStr), &gohai) == nil {
				if platform, ok := gohai["platform"].(map[string]any); ok {
					if v, ok := platform[field]; ok {
						return fmt.Sprintf("%v", v)
					}
				}
			}
		}
	}
	// Check tags for key:value
	if tbs, ok := host["tags_by_source"].(map[string]any); ok {
		for _, tags := range tbs {
			if tagArr, ok := tags.([]any); ok {
				for _, t := range tagArr {
					if s, ok := t.(string); ok && strings.HasPrefix(s, field+":") {
						return s[len(field)+1:]
					}
				}
			}
		}
	}
	return "unknown"
}
