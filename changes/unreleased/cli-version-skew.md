Added

- `takecare verdict`, `pause` and `resume` warn on a version skew with the cluster as `status`, `discover` and `review` do: more than one minor version apart, or another major version, one line on stderr (a `versionSkew` field with `--output json`), checked once the action is done and never changing the exit code. A dev build, or a person who cannot list `takecareplatforms`, gets no warning. The how-to states the supported skew: one minor version older or newer, kubectl-style.
