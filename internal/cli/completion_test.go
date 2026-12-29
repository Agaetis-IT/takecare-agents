// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agaetis-it/takecare-agents/internal/golden"
)

// noSettings points every source of settings and the kubeconfig at paths
// that do not exist: a command that read one would fail or differ.
func noSettings(t *testing.T) {
	t.Helper()
	missing := filepath.Join(t.TempDir(), "missing")
	t.Setenv("KUBECONFIG", missing)
	t.Setenv("TAKECARE_ENV_FILE", missing)
	t.Setenv("XDG_CONFIG_HOME", missing)
	t.Setenv("HOME", missing)
}

func runCompletion(t *testing.T, a *app, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	a.stdout, a.stderr = &out, &errOut
	code = a.run(t.Context(), append([]string{"completion"}, args...))
	return code, out.String(), errOut.String()
}

// Each shell's script: exit 0, nothing on stderr, its golden, and every
// command and every flag of the table in it.
func TestCompletionScripts(t *testing.T) {
	noSettings(t)
	cmds, err := (&app{}).describeCommands(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, shell := range completionShells {
		t.Run(shell, func(t *testing.T) {
			code, out, errOut := runCompletion(t, &app{}, shell)
			if code != ExitOK || errOut != "" || out == "" {
				t.Fatalf("exit %d, stderr %q, %d bytes", code, errOut, len(out))
			}
			golden.Assert(t, "completion."+shell, []byte(out))
			for _, c := range cmds {
				if !strings.Contains(out, c.name) {
					t.Errorf("command %s missing", c.name)
				}
				for _, l := range leaves([]described{c}) {
					for _, f := range l.flags {
						want := "--" + f.name
						if shell == "fish" {
							want = "-l " + f.name + " "
						}
						if !strings.Contains(out, want) {
							t.Errorf("%s: flag %s missing", l.name, f.name)
						}
					}
				}
			}
		})
	}
}

// The describe mode reads every command of the table, each subcommand
// on its own, with the flags their commands parse.
func TestDescribeCommands(t *testing.T) {
	cmds, err := (&app{}).describeCommands(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(leaves(cmds)))
	for _, c := range leaves(cmds) {
		got = append(got, c.name+": "+flagNames(c, false))
	}
	for _, want := range []string{
		"status: --accessible --context --kubeconfig --namespace --no-color --output",
		"training down: --accessible --env-file --name --no-color --output --yes",
		"training verdict: --accessible --env-file --item --name --no-color --note --output --review --review-note --review-value --value",
		"training maintenance: --accessible --env-file --item --name --no-color --note --output --value --yes",
		"training survey: --accessible --env-file --name --new --no-color --output --yes",
		"training ranger: --accessible --env-file --name --no-color --output",
		"training pisteur: --accessible --env-file --heal --keep --name --no-color --output --plant --yes",
		"config view: --accessible --env-file --no-color --output",
		"completion: ",
		"pause: --accessible --context --for --kubeconfig --namespace --no-color --output --yes",
	} {
		if !strings.Contains(strings.Join(got, "\n")+"\n", want+"\n") {
			t.Errorf("missing %q in:\n%s", want, strings.Join(got, "\n"))
		}
	}
	if len(leaves(cmds)) != len(commandTable())-2+len(trainCommands)+1+2 {
		t.Errorf("%d flag sets", len(leaves(cmds)))
	}
}

// A command added to the table is in every script, with its flags.
func TestCompletionFollowsTheTable(t *testing.T) {
	noSettings(t)
	added := cmd{name: "frobnicate", summary: "a command added later", words: []string{"left", "right"},
		run: func(a *app, _ context.Context, args []string) int {
			var c common
			fs := a.newFlags("frobnicate")
			c.register(fs)
			fs.Bool("wobble", false, "wobble first")
			return a.parse(fs, &c, args)
		}}
	for _, shell := range completionShells {
		_, before, _ := runCompletion(t, &app{}, shell)
		code, after, errOut := runCompletion(t, &app{table: append(commandTable(), added)}, shell)
		if code != ExitOK {
			t.Fatalf("%s: exit %d, stderr %q", shell, code, errOut)
		}
		if before == after || !strings.Contains(after, "frobnicate") || !strings.Contains(after, "wobble") ||
			!strings.Contains(after, "left right") {
			t.Errorf("%s: the added command is not in the script", shell)
		}
	}
}

// A command that never hands its flag set over stops completion: it
// cannot be left out silently.
func TestCompletionRefusesACommandWithoutFlags(t *testing.T) {
	silent := cmd{name: "silent", run: func(*app, context.Context, []string) int { return ExitOK }}
	code, out, errOut := runCompletion(t, &app{table: append(commandTable(), silent)}, "zsh")
	if code != ExitError || out != "" || !strings.Contains(errOut, "silent: no flag set") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestCompletionUsage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stdout bool
	}{
		{"no shell", nil, ExitError, false},
		{"unknown shell", []string{"powershell"}, ExitError, false},
		{"two shells", []string{"zsh", "bash"}, ExitError, false},
		{"a flag", []string{"--output", "json"}, ExitError, false},
		{"help", []string{"-h"}, ExitOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCompletion(t, &app{}, tc.args...)
			usageOn := errOut
			if tc.stdout {
				usageOn = out
			}
			if code != tc.code || !strings.Contains(usageOn, completionUsage) {
				t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
		})
	}
}

// The usage names every command of the table.
func TestUsageNamesEveryCommand(t *testing.T) {
	for _, c := range commandTable() {
		if !strings.Contains(usage, "\n  "+c.name+" ") && !strings.Contains(usage, "\n  "+c.name+"\n") {
			t.Errorf("usage does not name %s", c.name)
		}
	}
}

// Each script parses in its shell, when the shell is installed.
func TestCompletionSyntax(t *testing.T) {
	for _, shell := range completionShells {
		t.Run(shell, func(t *testing.T) {
			bin, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s not installed", shell)
			}
			path := filepath.Join("testdata", "completion."+shell)
			if out, err := exec.CommandContext(t.Context(), bin, "-n", path).CombinedOutput(); err != nil { //nolint:gosec // a shell found on PATH, on our own testdata
				t.Errorf("%s -n: %v\n%s", shell, err, out)
			}
		})
	}
}

// The bash script completes commands, subcommands, words, flags and
// fixed values, when bash is installed.
func TestBashCompletes(t *testing.T) {
	bin, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	script, err := os.ReadFile(filepath.Join("testdata", "completion.bash"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ line, want string }{
		{"takecare st", "status"},
		{"takecare training ", "up incident follow verdict maintenance survey ranger pisteur reset down"},
		{"takecare training pisteur --plant M", "MCP-01 MCP-03"},
		{"takecare training verdict --review-value p", "partly"},
		{"takecare training verdict --va", flagValue},
		{"takecare status --output ", "text json"},
		{"takecare review --verdict p", "partly"},
		{"takecare verdict ", "investigation maintenance peakreview review"},
		{"takecare pause doc x --f", "--for"},
		{"takecare completion ", "zsh bash fish"},
		{"takecare config ", "view"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			words := strings.Fields(tc.line)
			if strings.HasSuffix(tc.line, " ") {
				words = append(words, "")
			}
			prog := string(script) + `
COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); _takecare; echo "${COMPREPLY[*]}"`
			out, err := exec.CommandContext(t.Context(), bin, append([]string{"-c", prog, "bash"}, words...)...).CombinedOutput() //nolint:gosec // bash found on PATH, our own script
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
