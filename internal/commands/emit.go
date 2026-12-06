package commands

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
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
