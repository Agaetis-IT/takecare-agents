// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package cli holds the commands of the takecare command (spec 13): it
// works on files and reads the cluster. Its only writes into a cluster are
// a person's own actions of ADR 0023 (spec 13 §14), through the write
// client of internal/kubeact: a verdict, and a role's pause annotation;
// and, through internal/training, the k3d training cluster it creates
// itself (spec 13 §13), with that cluster's own kubeconfig.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"golang.org/x/term"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/agaetis-it/takecare-agents/internal/kubeview"
	"github.com/agaetis-it/takecare-agents/internal/training"
)

// Exit codes, the same for every command (spec 13 §3).
const (
	// ExitOK: done; for status, everything Ready.
	ExitOK = 0
	// ExitFinding: a finding, such as something not Ready.
	ExitFinding = 1
	// ExitError: the command could not run.
	ExitError = 2
)

const (
	outputText = "text"
	outputJSON = "json"
)

const usage = `takecare: set up and keep a TakeCare install. It reads the cluster; it writes
only your own verdicts and pauses, with your own identity, and its own
training cluster.

Usage:
  takecare <command> [flags]

Commands:
  init      ask factual questions and write the first files of an install, on a local branch
  status    show what the install says about itself (reads the cluster)
  discover  show an Intendant's newest survey and how to start a new one
  review    turn a survey's proposals into Map files, on a local branch;
            review --maintenance <name>: show a Mécano's plan and record your verdict
  validate  check the Map files and question files, offline
  verdict   record your verdict on a run: verdict investigation <name> right|partly|wrong
  pause     pause a role for at most 24h: pause doc|intendant|kine|mecano|coach <name> --for 2h
  resume    end a role's pause now: resume doc|intendant|kine|mecano|coach <name>
  training  the demo on a k3d cluster of your own:
            training up|incident|follow|verdict|maintenance|survey|ranger|pisteur|reset|down
  config    config view: the TAKECARE_ settings and the files they come from, values masked
  guide     guide <guide>: talk with a Guide through its Rope, with your own token
            (a person's conversations are coming)
  completion
            completion zsh|bash|fish: print a shell completion script
  version   print the version, the commit and the Go version

Settings (TAKECARE_*, the model key among them) come from the environment,
then the file --env-file or TAKECARE_ENV_FILE names, then the user's file,
$XDG_CONFIG_HOME/takecare/env (on macOS ~/Library/Application Support/takecare/env);
a .env in the current directory is not read. A file holding the model key
must have mode 0600. "takecare config view" shows where each one comes from.
TAKECARE_GUIDE_TOKEN_COMMAND, for takecare guide, is read from the
environment only, never from a settings file.

Run "takecare <command> -h" for a command's flags.
`

// app is one run: its streams and its clock. terminal tells whether
// stdin is one: without it, no command prompts. cliVersion is this
// takecare's version, compared with the cluster's (skew.go).
type app struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	terminal       bool
	// input reads stdin's lines, for every prompt of a command (lines).
	input      *bufio.Scanner
	now        func() time.Time
	cliVersion string
	// getenv replaces the process's environment in tests.
	getenv func(string) string
	// settings are the settings files, read by the commands that read
	// settings (settings.go).
	settings *settings
	// trainer, when set, changes a training run's trainer (tests).
	trainer func(*training.Trainer)
	// table, when set, replaces the command table (tests).
	table []cmd
	// describe, when set, receives each command's flag set instead of
	// parsing it: the command stops there, before any I/O (completion.go).
	describe func(*flag.FlagSet)
	// newGuideReader, when set, replaces guide's read-only client (tests).
	newGuideReader func(kubeconfig, kubectx string) (getLister, error)
	// guidePoll, when set, replaces the pause between two reads of a
	// Guide's turn (tests).
	guidePoll time.Duration
	// signals, when set, replaces the interrupts a guide conversation
	// follows (tests).
	signals <-chan os.Signal
}

// Run runs the command line args (without the program name) and returns
// the exit code. It reads answers from the process's standard input, when
// that is a terminal.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	quietLogs()
	a := &app{stdin: os.Stdin, stdout: stdout, stderr: stderr, terminal: isTerminal(os.Stdin), now: time.Now,
		cliVersion: buildInfo(debug.ReadBuildInfo).Version}
	return a.run(ctx, args)
}

// isTerminal asks the system whether a person may type on f. The file's
// mode does not tell: /dev/null is a character device too.
func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd())) //nolint:gosec // a file descriptor fits an int
}

// quietLogs gives controller-runtime a logger before any command builds
// a client. Without one, the first client built more than 30 seconds
// after the process started (training up, after creating its cluster)
// makes controller-runtime print "log.SetLogger(...) was never called"
// and a goroutine stack on stderr, which reads like a crash. The command
// speaks to the person through its own output: controller-runtime's logs
// are discarded.
func quietLogs() { ctrllog.SetLogger(logr.Discard()) }

func (a *app) run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(a.stderr, usage)
		return ExitError
	}
	for _, c := range a.commandList() {
		if c.name == args[0] {
			return c.run(a, ctx, args[1:])
		}
	}
	if isHelp(args[0]) {
		_, _ = fmt.Fprint(a.stdout, usage)
		return ExitOK
	}
	_, _ = fmt.Fprintf(a.stderr, "takecare: unknown command %q\n\n%s", args[0], usage)
	return ExitError
}

// cmd is one command of the table that both dispatches a command line
// and writes the shell completion scripts (completion.go): a command
// missing here neither runs nor completes.
type cmd struct {
	name, summary string
	run           func(a *app, ctx context.Context, args []string) int
	// words are completed as the first argument.
	words []string
	// subs are subcommands with flags of their own: each is the first
	// argument.
	subs []string
}

// commandList is the table the app runs: commandTable, unless a test
// changed it.
func (a *app) commandList() []cmd {
	if a.table != nil {
		return a.table
	}
	return commandTable()
}

// commandTable lists the commands, in the usage's order.
func commandTable() []cmd {
	roles := []string{"doc", "intendant", "kine", "mecano", "coach"}
	return []cmd{
		{name: "init", summary: "write the first files of an install, on a local branch", run: (*app).init},
		{name: "status", summary: "show what the install says about itself", run: (*app).status},
		{name: "discover", summary: "show an Intendant's newest survey", run: (*app).discover},
		{name: cmdReview, summary: "turn a survey's proposals into Map files, or review a Mécano's plan", run: (*app).review},
		{name: "validate", summary: "check the Map files, question files and the equipment list, offline",
			run: func(a *app, ctx context.Context, args []string) int { return a.validate(ctx, args) }},
		{name: cmdVerdict, summary: "record your verdict on a run", run: (*app).verdict, words: targetWords()},
		{name: "pause", summary: "pause a role for at most 24h", run: (*app).pause, words: roles},
		{name: "resume", summary: "end a role's pause now", run: (*app).resume, words: roles},
		{name: "training", summary: "the demo on a k3d cluster of your own", run: (*app).training, subs: trainCommands},
		{name: "guide", summary: "talk with a Guide through its Rope, with your own token", run: (*app).guide},
		{name: "config", summary: "show the TAKECARE_ settings, values masked",
			run: func(a *app, _ context.Context, args []string) int { return a.config(args) }, subs: []string{"view"}},
		{name: "completion", summary: "print a shell completion script",
			run: (*app).completion, words: completionShells},
		{name: "version", summary: "print the version, the commit and the Go version",
			run: func(a *app, _ context.Context, args []string) int { return a.version(args) }},
	}
}

// isHelp tells whether arg asks for a command's usage.
func isHelp(arg string) bool { return arg == "help" || arg == "-h" || arg == "--help" }

// common are the flags every command takes. Only init's forms draw a full
// screen or print color: --no-color turns their colors off, --accessible
// turns them into line prompts. The other commands print no color, and
// review asks with line prompts; they accept both flags so that a script
// can pass them to every command.
type common struct {
	output     string
	noColor    bool
	accessible bool
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.output, "output", outputText, "output format: text or json")
	fs.BoolVar(&c.noColor, "no-color", false, "print no color")
	fs.BoolVar(&c.accessible, "accessible", false, "line prompts instead of full screens")
}

// newFlags returns a command's flag set, writing its usage to stderr.
func (a *app) newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("takecare "+name, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	return fs
}

// parse parses args and checks the common flags. It returns the exit code
// to stop with, or -1 to go on.
func (a *app) parse(fs *flag.FlagSet, c *common, args []string) int {
	if a.described(fs) {
		return ExitOK
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitError
	}
	if fs.NArg() > 0 {
		return a.fail("%s: unexpected argument %q", command(fs), fs.Arg(0))
	}
	if c.output != outputText && c.output != outputJSON {
		return a.fail("%s: --output must be text or json, got %q", command(fs), c.output)
	}
	return -1
}

// described hands fs to the describe hook, when set, and tells whether
// the command must stop.
func (a *app) described(fs *flag.FlagSet) bool {
	if a.describe == nil {
		return false
	}
	a.describe(fs)
	return true
}

// command is the name of the command fs parses.
func command(fs *flag.FlagSet) string { return strings.TrimPrefix(fs.Name(), "takecare ") }

// fail prints the reason the command could not run and returns ExitError.
// An error may quote what the cluster answered: it reaches the terminal
// without its control sequences.
func (a *app) fail(format string, args ...any) int {
	_, _ = io.WriteString(a.stderr, kubeview.Printable(fmt.Sprintf("takecare: "+format, args...))+"\n")
	return ExitError
}

// warn prints one line on stderr for the command name, which goes on.
func (a *app) warn(name, format string, args ...any) {
	_, _ = io.WriteString(a.stderr, kubeview.Line("takecare: "+name+": "+fmt.Sprintf(format, args...))+"\n")
}

// printJSON prints v, indented, on stdout.
func (a *app) printJSON(v any) error {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
