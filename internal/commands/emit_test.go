package commands

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pipe") }

func TestEmitHelpers(t *testing.T) {
	var buf bytes.Buffer
	emitf(&buf, "%s=%d\n", "a", 1)
	emitln(&buf, "b", 2)
	emit(&buf, "c")
	if got, want := buf.String(), "a=1\nb 2\nc"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A failing writer must not panic: the error is dropped on purpose.
	emitf(failingWriter{}, "x")
	emitln(failingWriter{}, "x")
	emit(failingWriter{}, "x")
}

func TestMustRequireFlag(t *testing.T) {
	cmd := &cobra.Command{Use: "x"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("other", "", "")
	cmd.PersistentFlags().String("app", "", "")

	mustRequireFlag(cmd, "name", "other")
	mustRequirePersistentFlag(cmd, "app")
	for _, name := range []string{"name", "other"} {
		if _, ok := cmd.Flags().Lookup(name).Annotations[cobra.BashCompOneRequiredFlag]; !ok {
			t.Errorf("flag %q was not marked required", name)
		}
	}
	if _, ok := cmd.PersistentFlags().Lookup("app").Annotations[cobra.BashCompOneRequiredFlag]; !ok {
		t.Error("persistent flag app was not marked required")
	}

	// A typo in a flag name must fail loudly at start-up, not silently leave
	// the flag optional.
	for name, fn := range map[string]func(){
		"flag":            func() { mustRequireFlag(cmd, "no-such-flag") },
		"persistent flag": func() { mustRequirePersistentFlag(cmd, "no-such-flag") },
	} {
		func() {
			defer func() {
				r := recover()
				if r == nil {
					t.Errorf("%s: want a panic for an unknown flag name", name)
					return
				}
				if msg, _ := r.(string); !strings.Contains(msg, "x: ") {
					t.Errorf("%s: panic should name the command, got %v", name, r)
				}
			}()
			fn()
		}()
	}
}

// Required flags are enforced by cobra before any request is sent.
func TestRequiredFlagsAreEnforced(t *testing.T) {
	cases := [][]string{
		{"metrics", "submit", "--value", "1", "--yes"},
		{"notebooks", "create", "--name", "n"},
		{"incidents", "create", "--yes"},
		{"rum", "retention-filters", "list"},
		{"on-call", "responders"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			ct := &captureTransport{}
			_, err := runCLI(t, ct, args...)
			if err == nil || !strings.Contains(err.Error(), "required flag") {
				t.Fatalf("want a required-flag error, got %v", err)
			}
			if len(ct.reqs) != 0 {
				t.Fatalf("request sent despite a missing required flag: %+v", ct.reqs)
			}
		})
	}
}

// The config command group, end to end against a temp HOME.
func TestConfigCommands(t *testing.T) {
	home := t.TempDir()
	run := func(args ...string) (string, error) {
		t.Helper()
		t.Setenv("HOME", home)
		t.Setenv("DD_API_KEY", "")
		t.Setenv("DD_APP_KEY", "")
		t.Setenv("DD_SITE", "")
		return runCLIWithEnv(t, &captureTransport{}, args...)
	}

	if _, err := run("config", "list"); err == nil || !strings.Contains(err.Error(), "no config file found") {
		t.Fatalf("list without a config: want 'no config file found', got %v", err)
	}
	if _, err := run("config", "current"); err == nil || !strings.Contains(err.Error(), "no config file found") {
		t.Fatalf("current without a config: want 'no config file found', got %v", err)
	}
	if _, err := run("config", "add", "prod"); err == nil || !strings.Contains(err.Error(), "required flag") {
		t.Fatalf("add without keys: want a required-flag error, got %v", err)
	}

	out, err := run("config", "add", "prod", "--api-key", "0123456789abcdef0123", "--app-key", "abcdef0123456789abcd")
	if err != nil || !strings.Contains(out, `Project "prod" added`) {
		t.Fatalf("add: out=%q err=%v", out, err)
	}
	out, err = run("config", "add", "us", "--api-key", "k2", "--app-key", "a2", "--site", "datadoghq.com")
	if err != nil || !strings.Contains(out, `Project "us" added`) {
		t.Fatalf("add second: out=%q err=%v", out, err)
	}
	out, err = run("config", "current")
	if err != nil || !strings.Contains(out, "Current project: prod") {
		t.Fatalf("current: out=%q err=%v", out, err)
	}
	if _, err = run("config", "list"); err != nil {
		t.Fatalf("list: %v", err)
	}
	out, err = run("config", "use", "us")
	if err != nil || !strings.Contains(out, `Default project set to "us"`) {
		t.Fatalf("use: out=%q err=%v", out, err)
	}
	if _, err = run("config", "use", "nope"); err == nil || !strings.Contains(err.Error(), `project "nope" not found`) {
		t.Fatalf("use unknown: want not found, got %v", err)
	}
	out, err = run("config", "remove", "us")
	if err != nil || !strings.Contains(out, `Project "us" removed`) {
		t.Fatalf("remove: out=%q err=%v", out, err)
	}
	out, err = run("config", "current")
	if err != nil || !strings.Contains(out, "Current project: prod") {
		t.Fatalf("after removing the default, the remaining project must take over: out=%q err=%v", out, err)
	}
	if _, err = run("config", "remove", "nope"); err == nil || !strings.Contains(err.Error(), `project "nope" not found`) {
		t.Fatalf("remove unknown: want not found, got %v", err)
	}
	if _, err = run("config", "remove", "prod"); err != nil {
		t.Fatalf("remove last: %v", err)
	}
	out, err = run("config", "current")
	if err != nil || !strings.Contains(out, "No default project set") {
		t.Fatalf("current with no projects: out=%q err=%v", out, err)
	}
	out, err = run("config", "list")
	if err != nil || !strings.Contains(out, "No projects configured") {
		t.Fatalf("list with no projects: out=%q err=%v", out, err)
	}
}
