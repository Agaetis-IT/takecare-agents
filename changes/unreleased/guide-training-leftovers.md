Fixed

- `takecare training pisteur --plant` deletes only the flaw it planted: one that another terminal planted in its place stays, after a wait that failed and at the `[Y/n]` question too. The command says that the flaw was replaced even when the sweep gave every expected finding. A `takecare training` command that finds another one at work says so, and to run it again; `--plant`, `--heal` and `reset` add that nothing was deleted.
- `takecare guide --ask` stopped with `Ctrl-C` during the pause after a dropped connection says that it stopped waiting, not that the Rope cannot be reached.
- A replica of the operator that lost its lead no longer cancels the Guide's run that the next one already follows for the same turn.
