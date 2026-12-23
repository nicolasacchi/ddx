package commands

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// emitf, emitln and emit write user-facing text to a command's stdout/stderr
// writer. A failed write to the terminal or a closed pipe has no useful
// recovery (the data commands print through printData, which does report
// errors), so the error is dropped here, in one place, on purpose.
func emitf(w io.Writer, format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }

func emitln(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }

func emit(w io.Writer, a ...any) { _, _ = fmt.Fprint(w, a...) }

// mustRequireFlag marks flags as required. MarkFlagRequired only fails when
// the flag does not exist, i.e. a typo in an init(): panic at start-up rather
// than ship a "required" flag that silently is not.
func mustRequireFlag(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(fmt.Sprintf("%s: %v", cmd.CommandPath(), err))
		}
	}
}

// mustRequirePersistentFlag is mustRequireFlag for persistent flags.
func mustRequirePersistentFlag(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		if err := cmd.MarkPersistentFlagRequired(name); err != nil {
			panic(fmt.Sprintf("%s: %v", cmd.CommandPath(), err))
		}
	}
}

// mustHideFlag keeps a flag out of --help; it panics on a flag-name typo, like
// mustRequireFlag.
func mustHideFlag(cmd *cobra.Command, name string) {
	if err := cmd.Flags().MarkHidden(name); err != nil {
		panic(fmt.Sprintf("%s: %v", cmd.CommandPath(), err))
	}
}

// aliasFlag makes --alias another spelling of the command's --name flag. Both
// spellings are one flag, so repeatable values accumulate across them.
func aliasFlag(cmd *cobra.Command, alias, name string) {
	if cmd.Flags().Lookup(name) == nil {
		panic(fmt.Sprintf("%s: alias for an unknown flag --%s", cmd.CommandPath(), name))
	}
	cmd.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, n string) pflag.NormalizedName {
		if n == alias {
			n = name
		}
		return pflag.NormalizedName(n)
	})
}
