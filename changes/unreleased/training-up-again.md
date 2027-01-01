Fixed

- `takecare training up`, run again, keeps the scenario the demo is on. It put the demo back to `proxy-timeout`, even during the incident of another scenario, whose diagnosis `takecare training verdict` then scored against the wrong one.
- Every `takecare training` command a message tells to run carries `--name` on a training ground that is not the default one. Without it, a copied `takecare training reset` acted on the default ground.
