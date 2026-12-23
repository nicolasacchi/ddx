package commands

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// missingCommands are names callers try that are not ddx commands, with what to
// use instead. Each one is a hidden command that only fails, so the hint also
// answers "ddx <name> --help" and any subcommand or flag after the name.
var missingCommands = []struct {
	name    string
	aliases []string
	hint    string
}{
	{"api", nil, `ddx has no raw API command: "ddx --help" lists the command groups; for the rest call the Datadog REST API or use the Datadog MCP server`},
	{"spans", []string{"span"}, `to search spans use ddx traces search --query "service:NAME"; for counts and latency per resource, ddx apm stats --service NAME`},
	{"experiments", []string{"experiment"}, "ddx has no experiment commands: use the Datadog MCP server"},
	{"api-keys", []string{"api-key"}, "ddx does not manage the organization's API keys: use the Datadog REST API or web UI (ddx config manages the keys ddx itself uses)"},
}

func init() {
	rootCmd.SetFlagErrorFunc(explainFlagError)
	for _, m := range missingCommands {
		rootCmd.AddCommand(&cobra.Command{
			Use:                m.name,
			Aliases:            m.aliases,
			Short:              m.hint,
			Hidden:             true,
			DisableFlagParsing: true,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return fmt.Errorf("unknown command %q for %q; %s", cmd.CalledAs(), rootCmd.Name(), m.hint)
			},
		})
	}
}

// explainFlagError adds to an "unknown flag" error what the caller most likely
// got wrong. Any other flag error is returned as it is.
func explainFlagError(cmd *cobra.Command, err error) error {
	var unknown *pflag.NotExistError
	if !errors.As(err, &unknown) || unknown.GetSpecifiedShortnames() != "" {
		return err
	}

	// cobra parses the flags of a group before it looks at a wrong subcommand
	// name, and so blames the flag.
	if args := cmd.Flags().Args(); !cmd.Runnable() && len(args) > 0 {
		var names []string
		for _, sub := range cmd.Commands() {
			if sub.IsAvailableCommand() {
				names = append(names, sub.Name())
			}
		}
		return fmt.Errorf("unknown command %q for %q; it has: %s", args[0], cmd.CommandPath(), strings.Join(names, ", "))
	}

	name := unknown.GetSpecifiedName()
	if i := strings.IndexFunc(name, unicode.IsSpace); i > 0 {
		name = name[:i]
		if cmd.Flags().Lookup(name) != nil {
			return fmt.Errorf(`%w; the flag and its value arrived as one word, write --%s=VALUE (zsh does not split ${VAR:+--%s "$VAR"}: use ${VAR:+--%s=$VAR})`, err, name, name, name)
		}
	}

	if cmd.HasParent() {
		for _, sibling := range cmd.Parent().Commands() {
			if sibling == cmd || sibling.Name() != "search" {
				continue
			}
			// A hidden flag is one search only refuses with an explanation.
			if f := sibling.Flags().Lookup(name); f != nil && !f.Hidden {
				return fmt.Errorf("%w; %q has --%s", err, sibling.CommandPath(), name)
			}
		}
	}
	return err
}
