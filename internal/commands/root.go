package commands

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/nicolasacchi/clicore/cobrahelp"
	cliout "github.com/nicolasacchi/clicore/output"
	"github.com/nicolasacchi/ddx/internal/client"
	"github.com/nicolasacchi/ddx/internal/config"
	"github.com/nicolasacchi/ddx/internal/output"
	"github.com/nicolasacchi/ddx/internal/timeparse"
	"github.com/spf13/cobra"
)

var (
	apiKeyFlag  string
	appKeyFlag  string
	siteFlag    string
	projectFlag string
	jsonFlag    bool
	jqFlag      string
	verboseFlag bool
	quietFlag   bool
	fromFlag    string
	toFlag      string
	limitFlag   int
)

var rootCmd = &cobra.Command{
	Use:   "ddx",
	Short: "ddx — Datadog Explorer CLI",
	Long: `ddx is a CLI for the Datadog API. Query logs, metrics, traces, monitors,
incidents, RUM events, and more — with SQL log analysis and multi-metric formulas.

Usage examples:
  ddx logs search --query "status:error" --from 1h
  ddx logs sql "SELECT service, count(*) FROM logs GROUP BY service" --from 1h
  ddx monitors list
  ddx metrics query --queries "avg:system.cpu.user{*}" --from 4h
  ddx incidents list --query "state:active"
  ddx error-tracking issues search --from 1d`,
	SilenceUsage:  true,
	SilenceErrors: true,
	// Single chokepoint for the global flags every command inherits. No
	// subcommand may define its own PersistentPreRun(E): cobra would then skip
	// this one (TestNoSubcommandOverridesGlobalValidation enforces it).
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		return validateGlobalFlags()
	},
}

// validateGlobalFlags rejects global flag values no API call can make sense
// of, before any request is built: a negative --limit, an unparseable
// --from/--to, and an empty or inverted time window.
func validateGlobalFlags() error {
	if limitFlag < 0 {
		return fmt.Errorf("--limit must be 0 or greater, got %d", limitFlag)
	}
	if fromFlag == "" && toFlag == "" {
		return nil
	}
	from, err := parseFrom()
	if err != nil {
		return fmt.Errorf("--from: %w", err)
	}
	to, err := parseTo()
	if err != nil {
		return fmt.Errorf("--to: %w", err)
	}
	fromS, toS := time.Unix(from, 0).UTC().Format(time.RFC3339), time.Unix(to, 0).UTC().Format(time.RFC3339)
	if from > to {
		return fmt.Errorf("--from is after --to (%s > %s); a bare duration counts back from now, so --from 2h --to 1h is the hour that ended one hour ago", fromS, toS)
	}
	if from == to {
		return fmt.Errorf("--from and --to are the same instant (%s): the time window is empty", fromS)
	}
	return nil
}

func SetVersion(v string) {
	rootCmd.Version = v
}

// StreamedError wraps an error that happened after data was already streamed
// to stdout (e.g. 'pa list' mid-way). main must report it on stderr only: a
// JSON error envelope on stdout would corrupt the already-valid json/jsonl/csv
// stream. Unwrap keeps the underlying error (and its exit code) reachable.
type StreamedError struct{ Err error }

func (e *StreamedError) Error() string { return e.Err.Error() }
func (e *StreamedError) Unwrap() error { return e.Err }

func Execute() error {
	err := cobrahelp.Execute(rootCmd)
	// --dry-run: the client already described the mutation and refused to send
	// it; that is a successful preview, not a failure.
	if errors.Is(err, client.ErrDryRun) {
		return nil
	}
	return err
}

// testBaseURL sends every command to a test server.
var testBaseURL string

func getClient(cmd *cobra.Command) (*client.Client, error) {
	// A blank one would fall back to another organization's keys or site.
	if err := refuseBlankFlags(cmd, "project", "site"); err != nil {
		return nil, err
	}
	creds, err := config.LoadCredentials(apiKeyFlag, appKeyFlag, siteFlag, projectFlag)
	if err != nil {
		return nil, err
	}
	c := client.New(creds.APIKey, creds.AppKey, creds.Site, verboseFlag)
	if testBaseURL != "" {
		c.SetBaseURL(testBaseURL)
	}
	if dryRunFlag {
		// Single chokepoint: no command can send a state-changing request
		// while --dry-run is set (reads still work).
		c.SetDryRun(os.Stdout)
	}
	return c, nil
}

func isJSONMode() bool {
	return output.IsJSON(jsonFlag, jqFlag)
}

func printData(command string, data []byte) error {
	// Agent-mode row cap: under CLAUDECODE an unbounded list is capped to keep
	// agent context manageable; an explicit --limit always wins. Shape-safe.
	data = capAgentRows(data)
	return output.PrintData(command, data, isJSONMode(), jqFlag)
}

// printEveryRow is printData for --all: the default --limit does not cut the
// rows, an explicit one does.
func printEveryRow(command string, data []byte) error {
	if explicitLimit() > 0 {
		return printData(command, data)
	}
	return output.PrintData(command, data, isJSONMode(), jqFlag)
}

// capAgentRows applies the agent-mode row cap, except when the caller passed
// an explicit --limit 0, which means "all rows". --quiet hides its stderr note;
// the rows are capped all the same.
func capAgentRows(data []byte) []byte {
	if limitFlag == 0 && rootCmd.PersistentFlags().Changed("limit") {
		return data
	}
	return cliout.CapAgentArrayFlagQuiet(data, limitFlag, "limit", quietFlag)
}

func parseFrom() (int64, error) {
	f := fromFlag
	if f == "" {
		f = "1h"
	}
	return timeparse.Parse(f)
}

func parseTo() (int64, error) {
	t := toFlag
	if t == "" {
		t = "now"
	}
	return timeparse.Parse(t)
}

func init() {
	rootCmd.PersistentFlags().StringVar(&apiKeyFlag, "api-key", "", "Datadog API key (overrides DD_API_KEY)")
	rootCmd.PersistentFlags().StringVar(&appKeyFlag, "app-key", "", "Datadog App key (overrides DD_APP_KEY)")
	rootCmd.PersistentFlags().StringVar(&siteFlag, "site", "", "Datadog site (overrides DD_SITE, default: datadoghq.eu)")
	rootCmd.PersistentFlags().StringVar(&projectFlag, "project", "", "Use a named project from config file")
	rootCmd.PersistentFlags().BoolVar(&jsonFlag, "json", false, "Force JSON output (auto-enabled when stdout is not a TTY)")
	rootCmd.PersistentFlags().StringVar(&jqFlag, "jq", "", "Filter the JSON output with a gjson path (not jq syntax)")
	rootCmd.PersistentFlags().BoolVarP(&verboseFlag, "verbose", "v", false, "Print request/response details to stderr")
	rootCmd.PersistentFlags().BoolVarP(&quietFlag, "quiet", "q", false, "Suppress informational notes on stderr (counts, tips, \"more results exist\", row-cap note)")
	rootCmd.PersistentFlags().StringVar(&fromFlag, "from", "", "Time range start: 1h, 7d, now-2h, RFC3339 or a UTC date (default: 1h ago)")
	rootCmd.PersistentFlags().StringVar(&toFlag, "to", "", "Time range end, same forms as --from (default: now)")
	rootCmd.PersistentFlags().IntVar(&limitFlag, "limit", 50, "Max results to return (usage, cost and flags print every row unless this is set)")

	// Subcommand pages get a short "Global Flags" block. All global flags exist
	// here: confirm.go, the other file that defines some, is initialized first.
	cobrahelp.Compact(rootCmd, map[string]string{
		"from":  "<1h, 7d, now-2h, RFC3339 or UTC date; default 1h>",
		"to":    "<as --from; default now>",
		"jq":    "<gjson path, not jq>",
		"json":  "(automatic when piped)",
		"limit": "<N; usage, cost and flags: all rows unless set>",
	}, "api-key", "app-key", "site", "project")
}
