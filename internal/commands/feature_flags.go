package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nicolasacchi/ddx/internal/client"
	"github.com/nicolasacchi/ddx/internal/output"
	"github.com/spf13/cobra"
)

// flags reads Datadog Feature Flags (api/v2/feature-flags). GET only: turning a
// flag on or off, or changing its rules, is not something ddx does.

const (
	flagsPath         = "api/v2/feature-flags"
	flagsPageSize     = 50 // the API's maximum page[limit]
	flagsMaxPages     = 200
	flagsMaxValueText = 200 // longest previous/new value repeated in a history row
)

var (
	flagsSearch          string
	flagsIncludeArchived bool
)

func init() {
	rootCmd.AddCommand(flagsCmd)
	flagsCmd.AddCommand(flagsListCmd, flagsGetCmd, flagsHistoryCmd)

	flagsListCmd.Flags().StringVar(&flagsSearch, "search", "", "Only flags whose name, key or tag contains this text, ignoring case. Alias: --query")
	aliasFlag(flagsListCmd, "query", "search")
	flagsListCmd.Flags().BoolVar(&flagsIncludeArchived, "include-archived", false, "Include archived flags")
}

var flagsCmd = &cobra.Command{
	Use:     "flags",
	Aliases: []string{"flag", "feature-flags", "feature-flag"},
	Short:   "Read feature flags — state per environment, rules, change history",
}

var flagsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List feature flags with their state in each environment",
	Long: `List feature flags, last updated first: key, type, variants, and for each
environment whether the flag is on. "overrides" names the environments where one
variant is forced on everybody. The rules and splits are in "ddx flags get".

Examples:
  ddx flags list
  ddx flags list --search checkout
  ddx flags list --jq '#.key'`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		params := url.Values{}
		if flagsSearch != "" {
			params.Set("search", flagsSearch)
		}
		if !flagsIncludeArchived {
			params.Set("is_archived", "false")
		}
		flags, err := fetchFlagRows[featureFlag](c, flagsPath, params, "flags")
		if err != nil {
			return err
		}
		rows := make([]flagRow, len(flags))
		for i, f := range flags {
			rows[i] = f.row()
		}
		return printFlagData("flags.list", rows)
	},
}

var flagsGetCmd = &cobra.Command{
	Use:   "get <key|id>",
	Short: "Show one feature flag: rules and split per environment, last change",
	Long: `Show one feature flag. For each environment, those where it is on first: the
default variant, the override if there is one, and the rules in the order they
are evaluated.

A rule has "when" (its conditions; any of the lines is enough), "split" (percent
per variant) and "exposure_percent" (how many of the matching subjects take part)
or "rollout" (the steps of a progressive rollout). "key" is what SDKs report in
exposure events. The rules of an environment that is off are not in effect, nor
is a rule with status "draft".

Examples:
  ddx flags get new-checkout
  ddx flags get new-checkout --jq 'environments.#(production==true)'`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		id, err := resolveFlagID(c, args[0])
		if err != nil {
			return err
		}
		raw, err := c.Get(context.Background(), flagsPath+"/"+url.PathEscape(id), nil)
		if err != nil {
			return err
		}
		var resp struct {
			Data featureFlag `json:"data"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return fmt.Errorf("parse feature flag: %w", err)
		}
		detail := resp.Data.detail()

		// updated_at says when, the newest change event says what.
		events, _, err := fetchFlagPage[flagEvent](c, flagsPath+"/history", url.Values{"feature_flag_id": {id}}, 0, 1)
		if err != nil {
			emitf(os.Stderr, "warning: could not read the change history (%v); last_change is left out\n", err)
		} else if len(events) > 0 {
			last := events[0].row()
			detail.LastChange = &last
		}
		return printFlagData("flags.get", detail)
	},
}

var flagsHistoryCmd = &cobra.Command{
	Use:   "history [key|id]",
	Short: "Show the changes of one feature flag, or of all of them",
	Long: `Show who changed what and when, newest first: one flag, or every flag of the
organization without an argument. A change of the targeting rules carries the
rules before and after it, in the form "ddx flags get" uses.

The whole history is read unless --from/--to are given (the global default of
one hour does not apply); --limit keeps the newest changes.

Examples:
  ddx flags history new-checkout
  ddx flags history --from 7d
  ddx flags history new-checkout --jq '#(property=="ENVIRONMENT_STATUS")#'`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient(cmd)
		if err != nil {
			return err
		}
		params := url.Values{}
		if fromFlag != "" {
			from, err := parseFrom()
			if err != nil {
				return err
			}
			params.Set("start_date", timeToISO(from))
		}
		if toFlag != "" {
			to, err := parseTo()
			if err != nil {
				return err
			}
			params.Set("end_date", timeToISO(to))
		}
		if len(args) == 1 {
			id, err := resolveFlagID(c, args[0])
			if err != nil {
				return err
			}
			params.Set("feature_flag_id", id)
		}
		events, err := fetchFlagRows[flagEvent](c, flagsPath+"/history", params, "flags history")
		if err != nil {
			return err
		}
		rows := make([]flagChange, len(events))
		for i, e := range events {
			rows[i] = e.row()
		}
		return printFlagData("flags.history", rows)
	},
}

// printFlagData prints without the agent-mode row cap: see fetchFlagRows.
func printFlagData(command string, v any) error {
	out, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return output.PrintData(command, out, isJSONMode(), jqFlag)
}

var flagUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// resolveFlagID returns the id of a flag given by id or by key. The API reads
// a single flag by id only; the key is an exact filter of the list.
func resolveFlagID(c *client.Client, keyOrID string) (string, error) {
	if flagUUIDRe.MatchString(keyOrID) {
		return keyOrID, nil
	}
	flags, _, err := fetchFlagPage[featureFlag](c, flagsPath, url.Values{"key": {keyOrID}}, 0, flagsPageSize)
	if err != nil {
		return "", err
	}
	for _, f := range flags {
		if f.Attributes.Key == keyOrID {
			return f.ID, nil
		}
	}
	return "", &client.APIError{
		StatusCode: http.StatusNotFound,
		Detail:     fmt.Sprintf("no feature flag with key %q", keyOrID),
		Hint:       "keys are case-sensitive; look for it with: ddx flags list --include-archived --search TEXT",
	}
}

// fetchFlagPage reads one page of a feature flag list and its reported total.
func fetchFlagPage[T any](c *client.Client, path string, params url.Values, offset, size int) ([]T, int, error) {
	params.Set("page[offset]", strconv.Itoa(offset))
	params.Set("page[limit]", strconv.Itoa(size))
	raw, err := c.Get(context.Background(), path, params)
	if err != nil {
		return nil, 0, err
	}
	var resp struct {
		Data []T `json:"data"`
		Meta struct {
			Page struct {
				Total int `json:"total"`
			} `json:"page"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, 0, fmt.Errorf("parse %s: %w", path, err)
	}
	return resp.Data, resp.Meta.Page.Total, nil
}

// fetchFlagRows reads every page, or as many as an explicit --limit needs. The
// default --limit does not apply: the first 50 changes look like the whole
// history and are not. A cut is stated on stderr even with --quiet.
func fetchFlagRows[T any](c *client.Client, path string, params url.Values, name string) ([]T, error) {
	limit, size := explicitLimit(), flagsPageSize
	if limit > 0 {
		size = min(size, limit)
	}
	var all []T
	total := 0
	for range flagsMaxPages {
		page, reported, err := fetchFlagPage[T](c, path, params, len(all), size)
		if err != nil {
			return nil, err
		}
		all, total = append(all, page...), reported
		if len(page) < size || len(all) >= total || (limit > 0 && len(all) >= limit) {
			break
		}
	}
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	switch {
	case total <= len(all):
	case limit == 0 || len(all) < limit:
		emitf(os.Stderr, "%s: INCOMPLETE, read %d of %d\n", name, len(all), total)
	default:
		emitf(os.Stderr, "%s: --limit %d cut the result to %d of %d rows\n", name, limit, len(all), total)
	}
	return all, nil
}

// --- What the API answers ---

type featureFlag struct {
	ID         string `json:"id"`
	Attributes struct {
		Key           string            `json:"key"`
		Name          string            `json:"name"`
		Description   string            `json:"description"`
		ValueType     string            `json:"value_type"`
		Tags          []string          `json:"tags"`
		Variants      []flagVariant     `json:"variants"`
		Environments  []flagEnvironment `json:"feature_flag_environments"`
		CreatedAt     string            `json:"created_at"`
		UpdatedAt     string            `json:"updated_at"`
		LastUpdatedBy string            `json:"last_updated_by"`
		ArchivedAt    string            `json:"archived_at"`
		// The top-level staleness_status is a legacy field, always ACTIVE.
		StalenessDetails struct {
			Status string `json:"staleness_status"`
		} `json:"staleness_details"`
	} `json:"attributes"`
}

type flagVariant struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Name  string `json:"name"`
	Value any    `json:"value"`
}

type flagEnvironment struct {
	ID                string           `json:"environment_id"`
	Name              string           `json:"environment_name"`
	Status            string           `json:"status"`
	IsProduction      bool             `json:"is_production"`
	DefaultVariantID  string           `json:"default_variant_id"`
	OverrideVariantID string           `json:"override_variant_id"`
	Allocations       []flagAllocation `json:"allocations"` // only in the answer for a single flag
}

// flagAllocation is what the web UI calls a targeting rule.
type flagAllocation struct {
	Name           string `json:"name"`
	Key            string `json:"key"`
	Status         string `json:"status"` // published or draft
	ExperimentID   string `json:"experiment_id"`
	Order          int    `json:"order_position"`
	TargetingRules []struct {
		Conditions []flagCondition `json:"conditions"`
	} `json:"targeting_rules"`
	VariantWeights []struct {
		Value     float64      `json:"value"`
		VariantID string       `json:"variant_id"`
		Variant   *flagVariant `json:"variant"`
	} `json:"variant_weights"`
	Schedule *struct {
		StartedAt       string `json:"absolute_start_time"`
		ScheduledStart  string `json:"scheduled_start_time"`
		GuardrailAction string `json:"guardrail_triggered_action"`
		Options         struct {
			Strategy string `json:"strategy"`
		} `json:"rollout_options"`
		Steps []flagRolloutStep `json:"rollout_steps"`
	} `json:"exposure_schedule"`
}

type flagCondition struct {
	Operator      string `json:"operator"`
	Attribute     string `json:"attribute"`
	Value         []any  `json:"value"`
	SavedFilterID string `json:"saved_filter_id"`
}

type flagRolloutStep struct {
	Order         int     `json:"order_position"`
	ExposureRatio float64 `json:"exposure_ratio"`
	IntervalMs    int64   `json:"interval_ms"`
	IsPause       bool    `json:"is_pause_record"`
}

type flagEvent struct {
	Attributes struct {
		Action      string `json:"action"`
		Property    string `json:"property"`
		Description string `json:"description"`
		Timestamp   string `json:"timestamp"`
		UserID      string `json:"user_id"`
		Source      string `json:"creation_source"`
		Version     int    `json:"version_number"`
		Previous    string `json:"previous_value"`
		New         string `json:"new_value"`
		Environment struct {
			Name string `json:"name"`
		} `json:"environment"`
		Flag struct {
			Key string `json:"key"`
		} `json:"feature_flag"`
	} `json:"attributes"`
}

// --- What ddx prints ---

type flagHead struct {
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	ID          string           `json:"id"`
	Description string           `json:"description,omitempty"`
	Type        string           `json:"type"`
	Tags        []string         `json:"tags,omitempty"`
	Staleness   string           `json:"staleness,omitempty"` // unless ACTIVE
	ArchivedAt  string           `json:"archived_at,omitempty"`
	Variants    []flagVariantOut `json:"variants"`
}

type flagVariantOut struct {
	Key   string `json:"key"`
	Name  string `json:"name,omitempty"`
	Value any    `json:"value"`
}

type flagRow struct {
	flagHead
	Environments map[string]string `json:"environments"`
	Overrides    map[string]string `json:"overrides,omitempty"`
	UpdatedAt    string            `json:"updated_at"`
	UpdatedBy    string            `json:"updated_by,omitempty"`
}

type flagDetail struct {
	flagHead
	Environments []flagEnvironmentOut `json:"environments"`
	CreatedAt    string               `json:"created_at"`
	UpdatedAt    string               `json:"updated_at"`
	UpdatedBy    string               `json:"updated_by,omitempty"`
	LastChange   *flagChange          `json:"last_change,omitempty"`
}

type flagEnvironmentOut struct {
	Name       string     `json:"name"`
	Production bool       `json:"production"`
	On         bool       `json:"on"`
	Default    string     `json:"default,omitempty"`
	Override   string     `json:"override,omitempty"`
	Rules      []flagRule `json:"rules,omitempty"`
}

type flagRule struct {
	Name            string             `json:"name"`
	Key             string             `json:"key"`
	Status          string             `json:"status,omitempty"`
	When            []string           `json:"when"`
	Split           map[string]float64 `json:"split"`
	ExposurePercent *float64           `json:"exposure_percent,omitempty"`
	Rollout         *flagRollout       `json:"rollout,omitempty"`
	StartedAt       string             `json:"started_at,omitempty"`
	ScheduledStart  string             `json:"scheduled_start,omitempty"`
	GuardrailAction string             `json:"guardrail_action,omitempty"`
	ExperimentID    string             `json:"experiment_id,omitempty"`
}

type flagRollout struct {
	Strategy string   `json:"strategy"`
	Steps    []string `json:"steps"`
}

type flagChange struct {
	At          string      `json:"at"`
	Flag        string      `json:"flag"`
	Action      string      `json:"action"`
	Property    string      `json:"property"`
	Environment string      `json:"environment,omitempty"`
	Description string      `json:"description"`
	From        string      `json:"from,omitempty"`
	To          string      `json:"to,omitempty"`
	RulesBefore *[]flagRule `json:"rules_before,omitempty"`
	RulesAfter  *[]flagRule `json:"rules_after,omitempty"`
	By          string      `json:"by,omitempty"`
	Source      string      `json:"source,omitempty"`
	Version     int         `json:"version"`
}

func (f featureFlag) head() flagHead {
	a := f.Attributes
	h := flagHead{Key: a.Key, Name: a.Name, ID: f.ID, Type: a.ValueType, Tags: a.Tags, ArchivedAt: a.ArchivedAt, Variants: []flagVariantOut{}}
	if s := a.StalenessDetails.Status; s != "ACTIVE" {
		h.Staleness = s
	}
	for _, v := range a.Variants {
		out := flagVariantOut{Key: v.Key, Value: v.Value}
		if v.Name != v.Key {
			out.Name = v.Name
		}
		h.Variants = append(h.Variants, out)
	}
	return h
}

func (f featureFlag) row() flagRow {
	r := flagRow{flagHead: f.head(), Environments: map[string]string{}, UpdatedAt: f.Attributes.UpdatedAt, UpdatedBy: f.Attributes.LastUpdatedBy}
	names := f.variantKeys()
	for _, e := range f.Attributes.Environments {
		state := "off"
		if e.on() {
			state = "on"
		}
		r.Environments[e.label()] = state
		if e.OverrideVariantID != "" {
			if r.Overrides == nil {
				r.Overrides = map[string]string{}
			}
			r.Overrides[e.label()] = names.of(e.OverrideVariantID)
		}
	}
	return r
}

func (f featureFlag) detail() flagDetail {
	a := f.Attributes
	d := flagDetail{flagHead: f.head(), Environments: []flagEnvironmentOut{}, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, UpdatedBy: a.LastUpdatedBy}
	d.Description = a.Description
	names := f.variantKeys()
	for _, e := range a.Environments {
		d.Environments = append(d.Environments, flagEnvironmentOut{
			Name: e.label(), Production: e.IsProduction, On: e.on(),
			Default: names.of(e.DefaultVariantID), Override: names.of(e.OverrideVariantID),
			Rules: flagRules(e.Allocations, names),
		})
	}
	// Where it is on first, production first among those.
	rank := func(e flagEnvironmentOut) int {
		n := 0
		if !e.On {
			n += 2
		}
		if !e.Production {
			n++
		}
		return n
	}
	slices.SortStableFunc(d.Environments, func(x, y flagEnvironmentOut) int { return cmp.Compare(rank(x), rank(y)) })
	return d
}

// variantKeys maps variant ids to keys; of returns the id itself for a variant
// that is not (or no longer) there.
type variantKeys map[string]string

func (f featureFlag) variantKeys() variantKeys {
	m := variantKeys{}
	for _, v := range f.Attributes.Variants {
		m[v.ID] = v.Key
	}
	return m
}

func (m variantKeys) of(id string) string {
	if key, ok := m[id]; ok {
		return key
	}
	return id
}

func (e flagEnvironment) on() bool { return e.Status == "ENABLED" }

func (e flagEnvironment) label() string { return cmp.Or(e.Name, e.ID) }

// flagRules renders allocations in evaluation order.
func flagRules(allocations []flagAllocation, names variantKeys) []flagRule {
	sorted := slices.Clone(allocations)
	slices.SortStableFunc(sorted, func(x, y flagAllocation) int { return cmp.Compare(x.Order, y.Order) })
	rules := []flagRule{}
	for _, a := range sorted {
		r := flagRule{Name: a.Name, Key: a.Key, Status: a.Status, ExperimentID: a.ExperimentID, Split: map[string]float64{}}
		for _, t := range a.TargetingRules {
			parts := make([]string, len(t.Conditions))
			for i, c := range t.Conditions {
				parts[i] = c.String()
			}
			if len(parts) > 0 {
				r.When = append(r.When, strings.Join(parts, " AND "))
			}
		}
		if len(r.When) == 0 {
			r.When = []string{"all subjects"}
		}
		for _, w := range a.VariantWeights {
			key := names.of(w.VariantID)
			if w.Variant != nil && w.Variant.Key != "" {
				key = w.Variant.Key
			}
			r.Split[key] += w.Value
		}
		if s := a.Schedule; s != nil {
			r.StartedAt, r.ScheduledStart, r.GuardrailAction = s.StartedAt, s.ScheduledStart, s.GuardrailAction
			if len(s.Steps) == 1 && !s.Steps[0].IsPause {
				percent := ratioPercent(s.Steps[0].ExposureRatio)
				r.ExposurePercent = &percent
			} else if len(s.Steps) > 0 {
				r.Rollout = &flagRollout{Strategy: s.Options.Strategy, Steps: rolloutSteps(s.Steps)}
			}
		}
		rules = append(rules, r)
	}
	return rules
}

func (c flagCondition) String() string {
	if c.SavedFilterID != "" {
		return "saved filter " + c.SavedFilterID
	}
	if len(c.Value) == 0 {
		return c.Attribute + " " + c.Operator
	}
	values := make([]string, len(c.Value))
	for i, v := range c.Value {
		values[i] = fmt.Sprint(v)
	}
	return fmt.Sprintf("%s %s [%s]", c.Attribute, c.Operator, strings.Join(values, ", "))
}

// ratioPercent turns 0.07 into 7, not 7.000000000000001.
func ratioPercent(ratio float64) float64 { return math.Round(ratio*1e6) / 1e4 }

func rolloutSteps(steps []flagRolloutStep) []string {
	sorted := slices.Clone(steps)
	slices.SortStableFunc(sorted, func(x, y flagRolloutStep) int { return cmp.Compare(x.Order, y.Order) })
	out := make([]string, len(sorted))
	for i, s := range sorted {
		out[i] = strconv.FormatFloat(ratioPercent(s.ExposureRatio), 'f', -1, 64) + "%"
		if s.IsPause {
			out[i] = "pause at " + out[i]
		}
		if s.IntervalMs > 0 {
			out[i] += " for " + (time.Duration(s.IntervalMs) * time.Millisecond).String()
		}
	}
	return out
}

func (e flagEvent) row() flagChange {
	a := e.Attributes
	r := flagChange{
		At: a.Timestamp, Flag: a.Flag.Key, Action: a.Action, Property: a.Property, Environment: a.Environment.Name,
		Description: a.Description, By: a.UserID, Source: a.Source, Version: a.Version,
	}
	if a.Property == "ALLOCATIONS" {
		r.RulesBefore, r.RulesAfter = rulesOfValue(a.Previous), rulesOfValue(a.New)
		return r
	}
	// Longer values (a JSON schema, a JSON variant) would drown the row.
	if len(a.Previous) <= flagsMaxValueText {
		r.From = a.Previous
	}
	if len(a.New) <= flagsMaxValueText {
		r.To = a.New
	}
	return r
}

// rulesOfValue renders the allocation list a change event stores as a JSON
// string; nil when there is none or it is something else.
func rulesOfValue(value string) *[]flagRule {
	var allocations []flagAllocation
	if value == "" || json.Unmarshal([]byte(value), &allocations) != nil {
		return nil
	}
	rules := flagRules(allocations, nil)
	return &rules
}
