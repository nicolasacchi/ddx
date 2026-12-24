package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nicolasacchi/ddx/internal/client"
	"github.com/spf13/cobra"
)

var (
	servicesQuery    string
	servicesDetailed bool
	depsDirection    string
	depsMermaid      bool
)

func init() {
	rootCmd.AddCommand(servicesCmd)
	servicesCmd.AddCommand(servicesListCmd)
	servicesCmd.AddCommand(servicesGetCmd)
	servicesCmd.AddCommand(servicesDepsCmd)
	servicesCmd.AddCommand(servicesTeamCmd)

	servicesListCmd.Flags().StringVar(&servicesQuery, "query", "", "Filter by name or team (e.g., name:web* AND team:backend)")
	servicesListCmd.Flags().BoolVar(&servicesDetailed, "detailed", false, "Not supported")
	removedFlag(servicesListCmd, "detailed", "the output is the complete definition of each service", "drop the flag; the links are under attributes.schema")

	servicesDepsCmd.Flags().StringVar(&depsDirection, "direction", "downstream", "Dependency direction: upstream or downstream")
	servicesDepsCmd.Flags().BoolVar(&depsMermaid, "mermaid", false, "Output as Mermaid diagram")
}

var servicesCmd = &cobra.Command{
	Use:   "services",
	Short: "List services, dependencies, and team ownership",
}

var servicesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List APM services",
	Long: `List the services of the Service Catalog, plus the services that APM saw in the
last 24 hours: --from and --to do not apply.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		allItems, err := serviceDefinitions(cmd, c, servicesQuery)
		if err != nil {
			return err
		}

		// Also fetch APM-discovered services from dependency map and merge
		now := time.Now().Unix()
		dayAgo := now - 86400
		depsParams := url.Values{}
		depsParams.Set("env", "production")
		depsParams.Set("start", fmt.Sprintf("%d", dayAgo))
		depsParams.Set("end", fmt.Sprintf("%d", now))
		apmData, err := c.Get(context.Background(), "api/v1/service_dependencies", depsParams)
		if err == nil {
			var apmServices map[string]any
			if json.Unmarshal(apmData, &apmServices) == nil {
				// Build set of catalog service names
				catalogNames := map[string]bool{}
				for _, item := range allItems {
					var obj map[string]any
					if json.Unmarshal(item, &obj) == nil {
						if attrs, ok := obj["attributes"].(map[string]any); ok {
							if schema, ok := attrs["schema"].(map[string]any); ok {
								if name, ok := schema["dd-service"].(string); ok {
									catalogNames[name] = true
								}
							}
						}
					}
				}
				// Add APM services not in catalog
				for name := range apmServices {
					if !catalogNames[name] {
						entry, _ := json.Marshal(map[string]any{
							"type": "apm-service",
							"id":   name,
							"attributes": map[string]any{
								"schema": map[string]any{"dd-service": name},
								"meta":   map[string]any{"source": "apm"},
							},
						})
						allItems = append(allItems, entry)
					}
				}
			}
		}

		if allItems == nil {
			allItems = []json.RawMessage{}
		}
		if !quietFlag {
			emitf(cmd.ErrOrStderr(), "services: %d total\n", len(allItems))
		}
		out, _ := json.Marshal(allItems)
		return printData("", out)
	},
}

var servicesGetCmd = &cobra.Command{
	Use:   "get <service-name>",
	Short: "Get service details",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		params := url.Values{}
		params.Set("schema_version", "v2.2")

		data, err := c.Get(context.Background(), "api/v2/services/definitions/"+url.PathEscape(args[0]), params)
		if err != nil {
			return err
		}

		return printData("", data)
	},
}

var servicesDepsCmd = &cobra.Command{
	Use:   "deps <service-name>",
	Short: "Show service dependencies (upstream/downstream)",
	Long: `Show upstream or downstream dependencies for a service.

Examples:
  ddx services deps web --direction downstream
  ddx services deps web --direction upstream --mermaid`,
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

		params := url.Values{}
		params.Set("env", "production")
		params.Set("start", fmt.Sprintf("%d", from))
		params.Set("end", fmt.Sprintf("%d", to))

		data, err := c.Get(context.Background(), "api/v1/service_dependencies", params)
		if err != nil {
			return err
		}

		if depsMermaid {
			return printMermaid(args[0], depsDirection, data)
		}

		return printData("", data)
	},
}

var servicesTeamCmd = &cobra.Command{
	Use:   "team <team-name>",
	Short: "List services owned by a team",
	Long: `List the services of the Service Catalog whose definition names the team as an
owner (upper and lower case count as equal). A team that no definition names
gives an empty list and a note with the teams that exist.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}

		// The endpoint has no team filter: it ignores filter[team].
		definitions, err := serviceDefinitions(cmd, c, "")
		if err != nil {
			return err
		}
		owned := []json.RawMessage{}
		teams := map[string]bool{}
		for _, definition := range definitions {
			match := false
			for _, team := range serviceTeams(definition) {
				teams[team] = true
				match = match || strings.EqualFold(team, args[0])
			}
			if match {
				owned = append(owned, definition)
			}
		}
		if len(owned) == 0 && !quietFlag {
			names := "none names a team"
			if len(teams) > 0 {
				names = "their teams: " + strings.Join(slices.Sorted(maps.Keys(teams)), ", ")
			}
			emitf(cmd.ErrOrStderr(), "note: none of the %d service definitions names team %q (%s)\n", len(definitions), args[0], names)
		}
		out, _ := json.Marshal(owned)
		return printData("", out)
	},
}

// serviceDefinitions reads every page of the service definitions.
func serviceDefinitions(cmd *cobra.Command, c *client.Client, filter string) ([]json.RawMessage, error) {
	const pageSize, maxPages = 100, 21 // maxPages stops an endpoint that never ends
	var all []json.RawMessage
	for page := 0; page < maxPages; page++ {
		params := url.Values{}
		if filter != "" {
			params.Set("filter", filter)
		}
		params.Set("page[size]", fmt.Sprintf("%d", pageSize))
		params.Set("page[number]", fmt.Sprintf("%d", page))

		data, err := c.Get(context.Background(), "api/v2/services/definitions", params)
		if err != nil {
			return nil, err
		}
		var batch []json.RawMessage
		if json.Unmarshal(extractData(data), &batch) != nil {
			return all, nil
		}
		all = append(all, batch...)
		if len(batch) < pageSize {
			return all, nil
		}
	}
	if !quietFlag {
		emitf(cmd.ErrOrStderr(), "note: stopped after %d service definitions, there may be more\n", len(all))
	}
	return all, nil
}

// serviceTeams returns the teams that a service definition names as owners:
// "team" in schema v2, "org.team" in v1, the metadata owners in v3.
func serviceTeams(definition json.RawMessage) []string {
	var d struct {
		Attributes struct {
			Schema struct {
				Team string `json:"team"`
				Org  struct {
					Team string `json:"team"`
				} `json:"org"`
				Metadata struct {
					Owner            string `json:"owner"`
					AdditionalOwners []struct {
						Name string `json:"name"`
					} `json:"additionalOwners"`
				} `json:"metadata"`
			} `json:"schema"`
		} `json:"attributes"`
	}
	if json.Unmarshal(definition, &d) != nil {
		return nil
	}
	schema := d.Attributes.Schema
	names := []string{schema.Team, schema.Org.Team, schema.Metadata.Owner}
	for _, owner := range schema.Metadata.AdditionalOwners {
		names = append(names, owner.Name)
	}
	return slices.DeleteFunc(names, func(name string) bool { return name == "" })
}

func printMermaid(service, direction string, data json.RawMessage) error {
	// Parse dependency data and output Mermaid graph
	var deps map[string][]string
	if json.Unmarshal(data, &deps) != nil {
		// Try alternate format
		var wrapper map[string]json.RawMessage
		if json.Unmarshal(data, &wrapper) == nil {
			for _, v := range wrapper {
				// Best effort: an unrecognised shape leaves deps empty.
				_ = json.Unmarshal(v, &deps)
				break
			}
		}
	}

	mermaid := "graph " + mermaidDirection(direction) + "\n"
	if deps != nil {
		for svc, targets := range deps {
			for _, target := range targets {
				if direction == "upstream" {
					mermaid += "    " + target + " --> " + svc + "\n"
				} else {
					mermaid += "    " + svc + " --> " + target + "\n"
				}
			}
		}
	} else {
		mermaid += "    " + service + "\n"
	}

	fmt.Print(mermaid)
	return nil
}

func mermaidDirection(dir string) string {
	if dir == "upstream" {
		return "BT"
	}
	return "TD"
}
