package commands

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nicolasacchi/ddx/internal/client"
)

var (
	optionalPart = regexp.MustCompile(`\[-[^\]]*\]`)
	shellWord    = regexp.MustCompile(`"[^"]*"|'[^']*'|\S+`)
	helpExamples = regexp.MustCompile(`(?i)examples?:\n`)
)

// ddxExamples returns the arguments of every line of text that runs ddx, with
// continuation lines joined and comments, pipes and "[--optional]" parts removed.
func ddxExamples(text string) [][]string {
	var out [][]string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\\\n", " "), "\n") {
		line, _, _ = strings.Cut(strings.TrimSpace(line), " #")
		if !strings.HasPrefix(line, "ddx ") {
			continue
		}
		words := shellWord.FindAllString(optionalPart.ReplaceAllString(line, ""), -1)[1:]
		if i := slices.Index(words, "|"); i >= 0 {
			words = words[:i]
		}
		for i, w := range words {
			words[i] = strings.Trim(w, `"'`)
		}
		out = append(out, words)
	}
	return out
}

// parseExample checks the command, its flags and its arguments without running it.
func parseExample(args []string) error {
	cmd, rest, err := rootCmd.Find(args)
	if err != nil {
		return err
	}
	defer resetFlags(rootCmd)
	if err := cmd.ParseFlags(rest); err != nil {
		return err
	}
	return errors.Join(cmd.ValidateRequiredFlags(), cmd.ValidateArgs(cmd.Flags().Args()))
}

// Every example in README.md, CLAUDE.md and the help texts must parse, and must
// confirm the verbs that refuse to run without --yes. The examples run against
// a fake transport, so a verb that gets the gate later is covered too; errors
// other than the refusal are ignored.
func TestExamplesAreComplete(t *testing.T) {
	sources := map[string]string{}
	for _, name := range []string{"README.md", "CLAUDE.md"} {
		raw, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		sources[name] = string(raw)
	}
	var addHelp func(c *cobra.Command)
	addHelp = func(c *cobra.Command) {
		if at := helpExamples.FindStringIndex(c.Long); at != nil {
			sources[c.CommandPath()+" --help"] = c.Long[at[1]:]
		}
		for _, sub := range c.Commands() {
			addHelp(sub)
		}
	}
	addHelp(rootCmd)

	// The files that the examples read before the gate, and write.
	t.Chdir(t.TempDir())
	for name, content := range map[string]string{"rca.md": "cause", "cells.json": "[]"} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for source, text := range sources {
		examples := ddxExamples(text)
		if len(examples) == 0 {
			t.Errorf("%s: no example found", source)
		}
		for _, args := range examples {
			line := source + ": ddx " + strings.Join(args, " ")
			if err := parseExample(args); err != nil {
				t.Errorf("%s: %v", line, err)
				continue
			}
			_, err := runCLI(t, &captureTransport{}, args...)
			var apiErr *client.APIError
			if errors.As(err, &apiErr) && apiErr.Kind == "write_locked" {
				t.Errorf("%s: needs --yes", line)
			}
		}
	}
}
