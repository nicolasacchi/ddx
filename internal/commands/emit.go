package commands

import (
	"fmt"
	"io"
	"slices"
	"strings"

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

// refuseBlankFlags fails when one of the named flags was given a blank value, or
// a list flag with a blank element: "" here means "no filter" to the API or to
// ddx, so an unset shell variable would make a write cover more than was asked.
func refuseBlankFlags(cmd *cobra.Command, names ...string) error {
	for _, name := range names {
		f := cmd.Flag(name)
		if !f.Changed {
			continue
		}
		values := []string{f.Value.String()}
		if list, ok := f.Value.(pflag.SliceValue); ok {
			values = list.GetSlice()
		}
		if len(values) == 0 || slices.ContainsFunc(values, func(v string) bool { return strings.TrimSpace(v) == "" }) {
			return validationError("--"+name+" has a blank value", "is a shell variable unset? Give a value or leave the flag out")
		}
	}
	return nil
}

// refuseBlankLists is refuseBlankFlags for string flags that hold a comma list.
func refuseBlankLists(cmd *cobra.Command, names ...string) error {
	if err := refuseBlankFlags(cmd, names...); err != nil {
		return err
	}
	for _, name := range names {
		f := cmd.Flag(name)
		if f.Changed && len(splitComma(f.Value.String())) != strings.Count(f.Value.String(), ",")+1 {
			return validationError("--"+name+" has a blank element", "is a shell variable unset? Remove the extra comma")
		}
	}
	return nil
}

// removedFlag keeps a flag that never had an effect out of --help and makes
// using it a validation error (exit 3) with a hint, instead of ignoring it.
func removedFlag(cmd *cobra.Command, name, why, hint string) {
	mustHideFlag(cmd, name)
	next := cmd.PreRunE
	cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed(name) {
			return validationError("--"+name+" is not supported: "+why, hint)
		}
		if next != nil {
			return next(cmd, args)
		}
		return nil
	}
}
