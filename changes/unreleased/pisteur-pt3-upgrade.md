Upgrade note

- `takecare status` now lists the `TakeCarePisteur`s: a reader's ClusterRole written from the how-to before this version needs `list` on `takecarepisteurs` added (`docs/how-to/takecare-command.md`). Until then the command shows the rest and, in place of the Pisteur, the line `TakeCarePisteur: not readable (list on takecarepisteurs is forbidden)` (`pisteurNotReadable` in the JSON output); its exit code does not change. A cluster whose CRDs predate the Pisteur is shown without it.
