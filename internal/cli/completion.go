// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/training"
)

// completionShells are the shells completion writes a script for.
var completionShells = []string{"zsh", "bash", "fish"}

const completionUsage = "usage: takecare completion zsh|bash|fish"

// completion runs takecare completion <shell>: it writes the shell's
// completion script on stdout, built from the command table and each
// command's own flag set. It reads no settings, no file and no cluster:
// Homebrew runs it at install time (spec 13 §3.8).
func (a *app) completion(ctx context.Context, args []string) int {
	fs := a.newFlags("completion")
	if a.described(fs) {
		return ExitOK
	}
	if len(args) == 1 && isHelp(args[0]) {
		_, _ = fmt.Fprintln(a.stdout, completionUsage)
		return ExitOK
	}
	if len(args) == 1 && !slices.Contains(completionShells, args[0]) {
		_, _ = fmt.Fprintf(a.stderr, "takecare: completion: unknown shell %q\n", args[0])
	}
	if len(args) != 1 || !slices.Contains(completionShells, args[0]) {
		_, _ = fmt.Fprintln(a.stderr, completionUsage)
		return ExitError
	}
	cmds, err := a.describeCommands(ctx)
	if err != nil {
		return a.fail("completion: %v", err)
	}
	var script string
	switch args[0] {
	case "zsh":
		script = zshScript(cmds)
	case "bash":
		script = bashScript(cmds)
	case "fish":
		script = fishScript(cmds)
	}
	if _, err := io.WriteString(a.stdout, script); err != nil {
		return a.fail("completion: %v", err)
	}
	return ExitOK
}

// command describes one command, or one subcommand, for the scripts.
type described struct {
	name, summary string
	flags         []option
	words         []string
	subs          []described
}

// option is one flag, with the values a shell may offer for it.
type option struct {
	name, usage string
	// value: the flag takes a value; choices are its fixed values, and
	// path tells that the value is a file or a directory.
	value   bool
	choices []string
	path    bool
}

// flagChoices are the fixed values of the flags that have them.
func flagChoices() map[string][]string {
	verdicts := []string{"right", "partly", "wrong"}
	return map[string][]string{
		"output":       {outputText, outputJSON},
		"value":        verdicts,
		"review-value": verdicts,
		"verdict":      verdicts,
		"scenario":     training.Scenarios(),
		"plant":        training.Plantable(),
	}
}

// pathFlags take a file or a directory.
var pathFlags = []string{"answers", "dir", "env-file", "equipment", "equipment-file", "kubeconfig", "map-dir", "questions", "resources-dir", "state-dir"}

// describeCommands runs each command of the table in describe mode, on a
// copy of the app with no streams, no environment and a canceled
// context: the command hands its flag set over and stops before any I/O.
// A command that never hands one over is an error, so that a command
// cannot be left out of the scripts.
func (a *app) describeCommands(ctx context.Context) ([]described, error) {
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	var out []described
	for _, c := range a.commandList() {
		d := described{name: c.name, summary: c.summary, words: c.words}
		if len(c.subs) == 0 {
			flags, err := a.flagsOf(ctx, c, nil)
			if err != nil {
				return nil, err
			}
			d.flags = flags
		}
		for _, sub := range c.subs {
			flags, err := a.flagsOf(ctx, c, []string{sub})
			if err != nil {
				return nil, err
			}
			d.subs = append(d.subs, described{name: sub, flags: flags})
		}
		out = append(out, d)
	}
	return out, nil
}

// flagsOf runs c with args in describe mode and returns its flags.
func (a *app) flagsOf(ctx context.Context, c cmd, args []string) ([]option, error) {
	var fs *flag.FlagSet
	d := &app{
		stdin: strings.NewReader(""), stdout: io.Discard, stderr: io.Discard, now: a.now,
		getenv: func(string) string { return "" }, table: a.table,
		describe: func(f *flag.FlagSet) { fs = f },
	}
	c.run(d, ctx, args)
	if fs == nil {
		return nil, fmt.Errorf("%s: no flag set to describe", strings.TrimSpace(c.name+" "+strings.Join(args, " ")))
	}
	choices := flagChoices()
	var out []option
	fs.VisitAll(func(f *flag.Flag) {
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		o := option{name: f.Name, usage: f.Usage, value: !ok || !b.IsBoolFlag()}
		if o.value {
			o.choices = choices[f.Name]
			o.path = slices.Contains(pathFlags, f.Name)
		}
		out = append(out, o)
	})
	return out, nil
}

// leaves are a command's flag sets with their key: the command, or
// "command sub" for each subcommand.
func leaves(cmds []described) []described {
	var out []described
	for _, c := range cmds {
		if len(c.subs) == 0 {
			out = append(out, c)
			continue
		}
		out = append(out, described{name: c.name, words: subNames(c)})
		for _, s := range c.subs {
			out = append(out, described{name: c.name + " " + s.name, flags: s.flags})
		}
	}
	return out
}

func subNames(c described) []string {
	out := make([]string, 0, len(c.subs))
	for _, s := range c.subs {
		out = append(out, s.name)
	}
	return out
}

func names(cmds []described) []string {
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, c.name)
	}
	return out
}

// flagNames lists the flags as --name, those taking a value only when
// valued is set.
func flagNames(c described, valued bool) string {
	var out []string
	for _, f := range c.flags {
		if !valued || f.value {
			out = append(out, "--"+f.name)
		}
	}
	return strings.Join(out, " ")
}

// sq quotes s for sh, bash and zsh: in single quotes, a single quote
// written as '\”.
func sq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// zshText makes s fit a description of zsh's _arguments or _describe:
// a colon is escaped, and brackets, which close a description, become
// parentheses.
func zshText(s string) string {
	return strings.NewReplacer(`\`, `\\`, ":", `\:`, "[", "(", "]", ")").Replace(s)
}

// bashScript writes the bash script: one function for complete -F, with
// readline's file names (-o default) when it offers nothing.
func bashScript(cmds []described) string {
	var b strings.Builder
	b.WriteString(`# bash completion for takecare, written by "takecare completion bash".
# Load it with: source <(takecare completion bash)

_takecare() {
  local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]}
  local key flags='' valued='' words=''
  COMPREPLY=()
  if [[ $COMP_CWORD -eq 1 ]]; then
`)
	fmt.Fprintf(&b, "    COMPREPLY=($(compgen -W %s -- \"$cur\"))\n    return 0\n  fi\n", sq(strings.Join(names(cmds), " ")))
	b.WriteString("  key=${COMP_WORDS[1]}\n")
	var withSubs []string
	for _, c := range cmds {
		if len(c.subs) > 0 {
			withSubs = append(withSubs, c.name)
		}
	}
	if len(withSubs) > 0 {
		fmt.Fprintf(&b, "  case $key in\n    %s) [[ $COMP_CWORD -ge 3 ]] && key=\"$key ${COMP_WORDS[2]}\" ;;\n  esac\n",
			strings.Join(withSubs, "|"))
	}
	b.WriteString("  case $key in\n")
	for _, c := range leaves(cmds) {
		fmt.Fprintf(&b, "    %s)", sq(c.name))
		if fl := flagNames(c, false); fl != "" {
			fmt.Fprintf(&b, " flags=%s;", sq(fl))
		}
		if v := flagNames(c, true); v != "" {
			fmt.Fprintf(&b, " valued=%s;", sq(v))
		}
		if len(c.words) > 0 {
			fmt.Fprintf(&b, " words=%s;", sq(strings.Join(c.words, " ")))
		}
		b.WriteString(" ;;\n")
	}
	b.WriteString(`  esac
  if [[ " $valued " == *" $prev "* ]]; then
    case $prev in
`)
	choices := flagChoices()
	for _, name := range sortedKeys(choices) {
		fmt.Fprintf(&b, "      --%s) COMPREPLY=($(compgen -W %s -- \"$cur\")) ;;\n", name, sq(strings.Join(choices[name], " ")))
	}
	b.WriteString(`    esac
    return 0
  fi
  if [[ $cur == -* ]]; then
    COMPREPLY=($(compgen -W "$flags" -- "$cur"))
  elif [[ $COMP_CWORD -eq 2 && -n $words ]]; then
    COMPREPLY=($(compgen -W "$words" -- "$cur"))
  fi
  return 0
}

complete -o default -F _takecare takecare
`)
	return b.String()
}

// zshScript writes the zsh script: a #compdef file for a directory of
// $fpath, which also works when sourced after compinit.
func zshScript(cmds []described) string {
	var b strings.Builder
	b.WriteString(`#compdef takecare
# zsh completion for takecare, written by "takecare completion zsh".
# Install it as _takecare in a directory of $fpath, before compinit runs.

_takecare() {
  local curcontext="$curcontext" state line
  typeset -A opt_args
  _arguments -C '1:command:->command' '*::argument:->argument'
  case $state in
    command)
      local -a commands
      commands=(
`)
	for _, c := range cmds {
		fmt.Fprintf(&b, "        %s\n", sq(c.name+":"+zshText(c.summary)))
	}
	b.WriteString(`      )
      _describe -t commands 'takecare command' commands
      ;;
    argument)
      case $line[1] in
`)
	for _, c := range cmds {
		fmt.Fprintf(&b, "        (%s)\n", c.name)
		if len(c.subs) == 0 {
			zshArguments(&b, c, "          ")
			b.WriteString("          ;;\n")
			continue
		}
		fmt.Fprintf(&b, "          _takecare_%s\n          ;;\n", c.name)
	}
	b.WriteString("      esac\n      ;;\n  esac\n}\n")
	for _, c := range cmds {
		if len(c.subs) == 0 {
			continue
		}
		fmt.Fprintf(&b, `
_takecare_%s() {
  local curcontext="$curcontext" state line
  typeset -A opt_args
  _arguments -C %s '*::argument:->argument'
  case $state in
    argument)
      case $line[1] in
`, c.name, sq("1:command:("+strings.Join(subNames(c), " ")+")"))
		for _, s := range c.subs {
			fmt.Fprintf(&b, "        (%s)\n", s.name)
			zshArguments(&b, s, "          ")
			b.WriteString("          ;;\n")
		}
		b.WriteString("      esac\n      ;;\n  esac\n}\n")
	}
	b.WriteString(`
if [ "$funcstack[1]" = "_takecare" ]; then
  _takecare "$@"
else
  compdef _takecare takecare
fi
`)
	return b.String()
}

// zshArguments writes one _arguments call for c's flags and first word.
func zshArguments(b *strings.Builder, c described, indent string) {
	specs := make([]string, 0, len(c.flags)+1)
	for _, f := range c.flags {
		spec := "--" + f.name
		if f.value {
			spec += "="
		}
		spec += "[" + zshText(f.usage) + "]"
		switch {
		case len(f.choices) > 0:
			spec += ":" + f.name + ":(" + strings.Join(f.choices, " ") + ")"
		case f.path:
			spec += ":" + f.name + ":_files"
		case f.value:
			spec += ":" + f.name + ": "
		}
		specs = append(specs, sq(spec))
	}
	if len(c.words) > 0 {
		specs = append(specs, sq("1:argument:("+strings.Join(c.words, " ")+")"))
	}
	if len(specs) == 0 {
		b.WriteString(indent + "_message 'no more arguments'\n")
		return
	}
	b.WriteString(indent + "_arguments \\\n")
	for i, s := range specs {
		b.WriteString(indent + "  " + s)
		if i < len(specs)-1 {
			b.WriteString(" \\")
		}
		b.WriteString("\n")
	}
}

// fq quotes s for fish: in single quotes, where only \ and ' are escaped.
func fq(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(s) + "'"
}

// fishScript writes the fish script: complete calls conditioned on the
// words already typed, read by helper functions.
func fishScript(cmds []described) string {
	var b strings.Builder
	b.WriteString(`# fish completion for takecare, written by "takecare completion fish".
# Load it with: takecare completion fish | source

# The words before the cursor: commandline -x since fish 4.0, -o before.
function __takecare_words
    commandline -xpc 2>/dev/null; or commandline -opc
end

function __takecare_needs_command
    test (count (__takecare_words)) -eq 1
end

# __takecare_is COMMAND [SUB]: the command (and its subcommand) typed.
function __takecare_is
    set -l w (__takecare_words)
    test (count $w) -gt (count $argv); or return 1
    for i in (seq (count $argv))
        set -l j (math $i + 1)
        test "$w[$j]" = "$argv[$i]"; or return 1
    end
end

# __takecare_first COMMAND: the word being completed is COMMAND's first.
function __takecare_first
    set -l w (__takecare_words)
    test (count $w) -eq 2; and test "$w[2]" = "$argv[1]"
end

complete -c takecare -f
`)
	for _, c := range cmds {
		fmt.Fprintf(&b, "complete -c takecare -n __takecare_needs_command -a %s -d %s\n", c.name, fq(c.summary))
	}
	for _, c := range leaves(cmds) {
		b.WriteString("\n")
		if len(c.words) > 0 {
			fmt.Fprintf(&b, "complete -c takecare -n %s -a %s\n", fq("__takecare_first "+c.name), fq(strings.Join(c.words, " ")))
		}
		cond := fq("__takecare_is " + c.name)
		for _, f := range c.flags {
			fmt.Fprintf(&b, "complete -c takecare -n %s -l %s", cond, f.name)
			switch {
			case len(f.choices) > 0:
				fmt.Fprintf(&b, " -x -a %s", fq(strings.Join(f.choices, " ")))
			case f.path:
				b.WriteString(" -r -F")
			case f.value:
				b.WriteString(" -x")
			}
			fmt.Fprintf(&b, " -d %s\n", fq(f.usage))
		}
	}
	return b.String()
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
