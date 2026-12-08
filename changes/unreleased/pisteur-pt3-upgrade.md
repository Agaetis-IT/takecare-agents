Upgrade note

- `takecare status` now lists the `TakeCarePisteur`s: a reader's ClusterRole written from the how-to before this version needs `list` on `takecarepisteurs` added (`docs/how-to/takecare-command.md`), or the command stops with `list takecarepisteurs in the cluster: forbidden`. A cluster whose CRDs predate the Pisteur is shown without it.
