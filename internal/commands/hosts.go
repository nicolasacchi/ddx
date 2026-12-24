package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/nicolasacchi/ddx/internal/client"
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
	hostsListCmd.Flags().BoolVar(&irHostsListAll, "all", false, "Fetch every page (loops start/count pagination until total_matching is reached, capped at 20 pages), sorted by name")

	hostsQueryCmd.Flags().StringVar(&hostsTag, "tag", "", "Filter by tag (e.g., env:production, cluster_name:my-cluster)")
	hostsQueryCmd.Flags().StringArrayVar(&hostsGroupBy, "group-by", nil, "Count hosts by field(s): comma list, repeatable (e.g., instance-type or \"os,instance-type\")")
	hostsQueryCmd.Flags().StringVar(&hostsSortBy, "sort", "", "Sort by name, aws_id, aws_name, up, apps, cpu, iowait or load; a leading - reverses the order (e.g., -cpu). Default name. No effect with --group-by")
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
			params := url.Values{}
			if hostsFilter != "" {
				params.Set("filter", hostsFilter)
			}
			items, err := readHosts(c, params, "hosts.list")
			if err != nil {
				return err
			}
			return printEveryRow("", joinRows(items))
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

// readHosts reads every host that matches params, up to 20 pages of 1,000, by
// name unless params has a sort_field.
func readHosts(c *client.Client, params url.Values, name string) ([]json.RawMessage, error) {
	const pageSize = 1000 // v1 hosts "count" max, per spec
	params.Set("include_muted_hosts_data", "true")
	if !params.Has("sort_field") {
		// The default order follows the CPU load, which moves between two pages:
		// a host could be listed twice or not at all.
		params.Set("sort_field", "name")
		params.Set("sort_dir", "asc")
	}
	items, total, err := paginateOffset(func(offset, size int) ([]json.RawMessage, int, error) {
		params.Set("start", strconv.Itoa(offset))
		params.Set("count", strconv.Itoa(size))
		data, err := c.Get(context.Background(), "api/v1/hosts", params)
		if err != nil {
			return nil, 0, err
		}
		return irParseHostsPage(data)
	}, pageSize, 20)
	if err != nil {
		return nil, err
	}
	if total > len(items) {
		emitf(os.Stderr, "%s: INCOMPLETE: read %d of %d\n", name, len(items), total)
	}
	return items, nil
}

// hostSortFields are the sort_field values of the hosts API. It silently sorts
// by cpu for any other.
var hostSortFields = []string{"name", "aws_id", "aws_name", "up", "apps", "cpu", "iowait", "load"}

// setHostSort adds a --sort such as "name" or "-cpu" to the request.
func setHostSort(params url.Values, sort string) error {
	if sort == "" {
		return nil
	}
	field, desc := strings.CutPrefix(sort, "-")
	if !slices.Contains(hostSortFields, field) {
		return validationError(fmt.Sprintf("invalid --sort %q", sort), "use one of: "+strings.Join(hostSortFields, ", ")+", with a leading - for descending order")
	}
	params.Set("sort_field", field)
	params.Set("sort_dir", "asc")
	if desc {
		params.Set("sort_dir", "desc")
	}
	return nil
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
  ddx hosts query --tag "cluster_name:my-cluster" --group-by instance-type
  ddx hosts query --tag "env:production" --group-by os
  ddx hosts query --group-by "os,instance-type"   # keys are "<os>,<instance-type>"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		groupBy, err := splitGroupBy(hostsGroupBy)
		if err != nil {
			return err
		}
		params := url.Values{}
		if hostsTag != "" {
			params.Set("filter", hostsTag)
		}
		if err := setHostSort(params, hostsSortBy); err != nil {
			return err
		}
		if len(groupBy) > 0 {
			// The order does not change the counts, but one that moves between two
			// pages does: ignore --sort.
			params.Del("sort_field")
			params.Del("sort_dir")
		}
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		items, err := readHosts(c, params, "hosts.query")
		if err != nil {
			return err
		}
		hosts := []map[string]any{}
		if err := json.Unmarshal(joinRows(items), &hosts); err != nil {
			return fmt.Errorf("parse hosts response: %w", err)
		}

		// Filter by tag if the API filter wasn't precise enough
		if hostsTag != "" && strings.Contains(hostsTag, ":") {
			hosts = filterHostsByTag(hosts, hostsTag)
		}

		// Group by field if requested
		if len(groupBy) > 0 {
			groups := groupHostsBy(hosts, groupBy)
			out, _ := json.Marshal(groups)
			return printData("", out)
		}

		out, _ := json.Marshal(hosts)
		return printData("", out)
	},
}

func filterHostsByTag(hosts []map[string]any, tag string) []map[string]any {
	result := []map[string]any{}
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
