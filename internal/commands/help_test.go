package commands

import (
	"strings"
	"testing"
	"time"
)

func globalFlagsBlock(t *testing.T, path ...string) string {
	t.Helper()
	cmd, _, err := rootCmd.Find(path)
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(cmd.UsageString(), "\nGlobal Flags:\n")
	if !ok {
		t.Fatalf("no Global Flags block on %v", path)
	}
	return block
}

// Subcommand pages name every global flag in a few lines; the root page has the
// descriptions.
func TestHelp_GlobalFlags(t *testing.T) {
	want := `  --dry-run, --from <1h, 7d, now-2h, RFC3339 or UTC date; default 1h>, --jq <gjson path, not jq>,
  --json (automatic when piped), --limit <N; usage, cost and flags: all rows unless set> (50),
  -q/--quiet, --to <as --from; default now>, -v/--verbose, --yes (=--confirm);
  credentials (--api-key, --app-key, --project, --site) and details: ddx --help
`
	if got := globalFlagsBlock(t, "logs", "search"); got != want {
		t.Errorf("global block:\n%s\nwant:\n%s", got, want)
	}
	if root := rootCmd.UsageString(); !strings.Contains(root, "Datadog App key (overrides DD_APP_KEY)") {
		t.Errorf("root help lost the descriptions:\n%s", root)
	}
}

// The root help does not list the flags of a group, so they keep their full line.
func TestHelp_GroupFlagsKeepTheirDescription(t *testing.T) {
	block := globalFlagsBlock(t, "pa", "list")
	for _, name := range []string{"data-source", "query", "cache-bust", "min-interval"} {
		usage := paCmd.PersistentFlags().Lookup(name).Usage
		if first, _, _ := strings.Cut(usage, "\n"); !strings.Contains(block, first) {
			t.Errorf("--%s lost its description:\n%s", name, block)
		}
	}
}

// The help states the default window, so it must be the one the code uses.
func TestHelp_FromDefaultIsTrue(t *testing.T) {
	old := fromFlag
	fromFlag = ""
	t.Cleanup(func() { fromFlag = old })
	got, err := parseFrom()
	if err != nil {
		t.Fatal(err)
	}
	if ago := time.Since(time.Unix(got, 0)); ago < 59*time.Minute || ago > 61*time.Minute {
		t.Errorf("parseFrom() without --from is %s ago, want 1h", ago)
	}
	if usage := rootCmd.PersistentFlags().Lookup("from").Usage; !strings.Contains(usage, "(default: 1h ago)") {
		t.Errorf("--from does not state its default: %s", usage)
	}
}
