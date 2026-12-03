Added

- `takecare completion zsh|bash|fish` prints a shell completion script for the commands, their subcommands and flags, and the fixed values of a flag (`--output text|json`, a verdict's `right|partly|wrong`, `--scenario`). It is built from the command's own command table, reads nothing and writes only to standard output. The Homebrew formula installs the completions for the three shells; `docs/how-to/takecare-command.md` shows where they land and how to load the script without Homebrew.
