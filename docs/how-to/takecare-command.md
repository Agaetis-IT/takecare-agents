# The `takecare` command

`takecare` is the command-line tool for the people who set up and keep a TakeCare install ([spec 13](../specs/13-tui.md)). It reads the cluster and works on files in your Git working copy. **Into a cluster it writes only your own actions** ([ADR 0023](../adr/0023-human-actions.md), spec 13 §14): a verdict on a run, and a role's pause, with your own identity. It has no other create, update, patch or delete call, no watch, no exec and no port-forward, and it never changes your kubeconfig. The one exception is `takecare training`, which writes into the k3d cluster it creates itself, and nowhere else (spec 13 §13).

This page covers the commands shipped so far: `init`, `status`, `discover`, `review`, `validate`, `verdict`, `pause`, `resume`, `training`, `config view`, `completion`, `guide` and `version`.

## Install

On macOS, Homebrew is the way to install it, from the Agaetis tap, from 0.6.2 on:

```bash
brew install agaetis-it/tap/takecare
brew upgrade takecare   # later: each final release updates the formula
```

The formula (`Formula/takecare.rb` in [Agaetis-IT/homebrew-tap](https://github.com/Agaetis-IT/homebrew-tap)) installs the release's own binary for Apple silicon or Intel, with `LICENSE`, `NOTICE` and the third-party license texts, and checks the archive against the SHA-256 of the release's checksums file. The release workflow writes it at each final release, once the checksums file's signature has verified (`docs/release.md`); release candidates are not in the tap. `brew test takecare` runs `takecare version`.

Naming the formula in full, `agaetis-it/tap/takecare`, is what trusts it: Homebrew 6 loads a formula from a tap that is not Homebrew's own only once it is trusted ([Tap Trust](https://docs.brew.sh/Tap-Trust)), and installing it by its full name trusts that formula alone, not the rest of the tap. The trust is kept, so `brew upgrade takecare` needs nothing more.

### Shell completion

Homebrew installs the completions for zsh, bash and fish itself, from `takecare completion` (from 0.7.0 on), into its own directories: `$(brew --prefix)/share/zsh/site-functions/_takecare`, `$(brew --prefix)/etc/bash_completion.d/takecare` and `$(brew --prefix)/share/fish/vendor_completions.d/takecare.fish`. Each shell still has to look there ([Homebrew Shell Completion](https://docs.brew.sh/Shell-Completion)):

- **zsh**: `eval "$(brew shellenv)"` puts Homebrew's directory on `FPATH`; it must run before `compinit`. If your `~/.zshrc` does not call `compinit` yet (Oh My Zsh calls it for you), add, after the `brew shellenv` line:

  ```zsh
  autoload -Uz compinit
  compinit
  ```

  On a warning about insecure directories, `compaudit` lists them: remove the group and world write access from those only.
- **bash**: install the `bash-completion@2` formula and source it from `~/.bash_profile`, as `brew info bash-completion@2` shows.
- **fish**: Homebrew's fish finds them by itself.

Without Homebrew (a release archive, `go install`, Linux), load the script the command prints, `takecare completion zsh|bash|fish`. It reads nothing, no settings, file or cluster, and writes only the script, to standard output:

```bash
# zsh: a directory of your fpath, before compinit runs in ~/.zshrc
mkdir -p ~/.zfunc && takecare completion zsh > ~/.zfunc/_takecare   # and fpath=(~/.zfunc $fpath) in ~/.zshrc
# bash: the bash-completion package loads it on demand
mkdir -p ~/.local/share/bash-completion/completions && takecare completion bash > ~/.local/share/bash-completion/completions/takecare
# fish
mkdir -p ~/.config/fish/completions && takecare completion fish > ~/.config/fish/completions/takecare.fish
```

Or, for the current shell only: `source <(takecare completion zsh)` (after `compinit`), `source <(takecare completion bash)`, `takecare completion fish | source`. Write the script again after an upgrade, so that new commands and flags complete.

On Linux and Windows, each release attaches the command on `amd64` and `arm64`: one archive per platform, `takecare-x.y.z-<os>-<arch>.tar.gz` (`.zip` for Windows), holding the binary, `LICENSE`, `NOTICE` and the third-party license texts under `licenses/`, with one SBOM per binary (`takecare-x.y.z-<os>-<arch>.spdx.json`, SPDX 2.3) and `takecare-x.y.z-checksums.txt`. The macOS archives (`darwin`) are attached too, for the formula. Check the archive against the checksums file before you unpack it, for example on Linux amd64:

```bash
gh release download vx.y.z --repo Agaetis-IT/takecare-agents -p 'takecare-x.y.z-linux-amd64.tar.gz' -p 'takecare-x.y.z-checksums.txt'
sha256sum -c --ignore-missing takecare-x.y.z-checksums.txt
tar -xzf takecare-x.y.z-linux-amd64.tar.gz
takecare-x.y.z-linux-amd64/takecare version
```

`gh release verify-asset vx.y.z <archive>` also checks that the archive is the one the release attests.

On any system, Go builds it from source (the version `go.mod` names, or later; `GOTOOLCHAIN=auto` fetches it), `<version>` being the tag, for example `v0.6.0`:

```bash
go install github.com/agaetis-it/takecare-agents/cmd/takecare@<version>
```

From a checkout of this repository: `go install ./cmd/takecare`.

## Settings and the model key

The command's settings are the variables named `TAKECARE_*`: the model key of `takecare training` (`TAKECARE_MODEL_API_KEY`) and `TAKECARE_ACCESSIBLE`. It finds them the way `kubectl` finds its kubeconfig ([spec 13 §3.7](../specs/13-tui.md)). Highest precedence first:

1. the environment, which always wins;
2. the file `--env-file <path>` names, else the one `TAKECARE_ENV_FILE` names (as `--kubeconfig` and `KUBECONFIG`); a named file that does not exist is an error;
3. your user file, as `~/.kube/config` is kubectl's:

   | System | Path |
   |---|---|
   | Linux | `$XDG_CONFIG_HOME/takecare/env`, else `~/.config/takecare/env` |
   | macOS | `$XDG_CONFIG_HOME/takecare/env` when set, else `~/Library/Application Support/takecare/env` |
   | Windows | `%AppData%\takecare\env` (`$XDG_CONFIG_HOME\takecare\env` when set) |

A `.env` in the current directory is **not** read: put your settings in your user file, or name a file with `--env-file`. An empty value counts as unset. `init`, `training` and `config view` read settings and take `--env-file`; the other commands read no settings file.

A file is plain `KEY=value` lines: `#` comments, blank lines and an `export` prefix are fine, and a value may be quoted with `"` or `'` (taken as written, no escape). Only the `TAKECARE_` lines are read; every other line is ignored. Nothing is expanded or run: `$HOME` stays `$HOME`.

**A file holding the model key must have mode `0600` or narrower.** A wider one stops the command with exit code 2, naming the file and the fix; a file without the key that is too open only gets a warning. For example:

```bash
mkdir -p ~/.config/takecare              # on macOS: ~/Library/Application Support/takecare
touch ~/.config/takecare/env && chmod 600 ~/.config/takecare/env   # the mode first, then the key
${EDITOR:-vi} ~/.config/takecare/env     # one line: TAKECARE_MODEL_API_KEY=<your key>
takecare config view
```

`takecare config view` lists the files it looked for and, for each setting, its value, where it comes from and what it overrides (`--output json` for a script). It shows a value only for a setting known to hold no secret: `TAKECARE_ACCESSIBLE` and the Slack channels, `TAKECARE_SLACK_ONCALL_CHANNEL` and `TAKECARE_SLACK_REVIEW_CHANNEL`. It masks the value of any setting whose name ends in `_KEY`, `_TOKEN`, `_SECRET` or `_PASSWORD`, such as the model key and `TAKECARE_SLACK_BOT_TOKEN`, and of any `TAKECARE_` setting it does not know. The command reads these files and never writes them; it never prints, logs or writes a secret's value, and never passes a value from a file to the binaries it runs.

## Reading the cluster

`takecare` finds the cluster the way `kubectl` does: `--kubeconfig`, then the `KUBECONFIG` variable, then `~/.kube/config`. `--context` picks a context of that file for this run only; the file's current context is not changed.

It reads with your own rights. The charts ship no role for it: give the people who run it a Role or ClusterRole of your own.

| Command | Rights |
|---|---|
| `status` | `get`, `list` on `takecareplatforms`, `takecaredocs`, `takecareintendants`, `takecarerangers`, `takecarepisteurs`, `takecareconnectors`, `takecaresurveys`, `takecareinvestigations` (`takecare.agaetis.fr`) |
| `discover` | `get`, `list` on `takecareintendants`, `takecaresurveys`, `takecareconnectors` (`takecare.agaetis.fr`) |
| `review` | `get`, `list` on `takecareintendants`, `takecaresurveys` (`takecare.agaetis.fr`); `get` on `configmaps` in the operator's namespace, for the survey's full set of proposals, the Map's and the equipment's |
| reading the equipment list | `get`, `list`, `watch` on `takecareequipmentlists` (`takecare.agaetis.fr`), so that a team sees why a role is not equipped |
| `review --maintenance` | `get` on `takecaremaintenances` and `takecaremecanos`; for a verdict, the chart's `takecare-verdict` ClusterRole (or `takecare-actions`), bound in the operator's namespace |
| `verdict` | the chart's `takecare-verdict` ClusterRole (or `takecare-actions`), bound in the operator's namespace; `get` on the investigation, review, maintenance or peak review to show it when you give no value |
| `pause`, `resume` | the chart's `takecare-pause` ClusterRole (or `takecare-actions`), bound in the operator's namespace |
| `guide` | without `--url`: `get` on `takecareguides`, for the Guide's `status.rope.url` (spec 16 §6.1); `list` on `takecareplatforms` for the version skew warning only, which is skipped without it |
| `init`, `validate`, `completion`, `version` | none |

Kubernetes' built-in `view` ClusterRole does not cover the TakeCare kinds. For example:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: takecare-reader }
rules:
  - apiGroups: [takecare.agaetis.fr]
    resources: [takecareplatforms, takecaredocs, takecareintendants, takecarerangers,
                takecarepisteurs, takecareconnectors, takecaresurveys, takecareinvestigations]
    verbs: [get, list]
  - apiGroups: [takecare.agaetis.fr]
    resources: [takecareequipmentlists]
    verbs: [get, list, watch]
```

The equipment list holds no secret. `watch` on it is for your own tools, such as a GitOps view; `takecare` never watches. Bind it to a group with a `ClusterRoleBinding`. The platform and the Ranger are cluster-scoped, which is why the example is a ClusterRole.

**Version skew.** A `takecare` works with a cluster whose TakeCare is at most one minor version older or newer than itself, in the same major version, as `kubectl` does with its API server: `takecare` 0.6 works with TakeCare 0.5, 0.6 and 0.7. The commands that reach a cluster (`status`, `discover`, `review`, `verdict`, `pause`, `resume`, and `guide` when it reads the Guide's address) read the version the chart wrote on the `TakeCarePlatform`, its `app.kubernetes.io/version` label. Beyond that skew, they print one warning line on stderr (with `--output json`, a `versionSkew` field in the JSON instead, and nothing on stderr) and go on: the warning never changes the exit code, and `verdict`, `pause` and `resume` check only once their action is done. Install the `takecare` of the cluster's version. A dev build checks nothing. Without the right to list `takecareplatforms`, which only `status` needs otherwise, the commands skip the check and say nothing. The check calls nothing outside the cluster, and `takecare` never updates itself.

## `takecare init`

Asks factual questions about your ground and writes the first files of an install into a Git working copy: the Map's first entries, the values for the `takecare` chart, the Doc and the Intendant at level Apprentice, and a connector to a runbook source served over MCP when you name one.

```bash
takecare init                                        # asks, on a terminal
takecare init --answers answers.yaml --no-commit     # no question: every answer from the file
takecare init --accessible                           # line prompts, for a screen reader (also TAKECARE_ACCESSIBLE=1)
```

The built-in questions ask what is there, where, and who owns it: the cluster's name, the operator's namespace, the application namespaces and their teams, the alert source, the Prometheus service, where results are posted, the model, the Map's repository, a runbook source, and where each credential lives. Each shows why it is asked. A question about a credential asks for the name of a Kubernetes Secret, not its content, in three fields: the Secret's namespace, its name and the key in it; an answer shaped like a credential is refused without being echoed. Three questions come prefilled with the usual answer, for you to confirm or change: the operator's namespace (`takecare-system`), the alert source (Prometheus Alertmanager) and the Prometheus service (`monitoring/kube-prometheus-stack-prometheus`, the kube-prometheus-stack chart's service for a release named after the chart; with another release name, the service is named after it). With `--accessible`, an empty line keeps the prefilled answer and `-` gives an empty one. Every question accepts "I don't know" (`?`, or the last choice; `?` as the Secret's namespace): the files then hold a `TODO` comment where the answer goes, never a guessed value.

It writes, by default:

| Path | What |
|---|---|
| `map/README.md`, `map/environment/<namespace>.yaml`, `map/team/<team>.yaml`, `map/observability/<name>.yaml` | the Map's first entries, `provenance: declared`, `status: proposed`, for a person to validate; a named cluster gives `environment/<cluster>` and `environment/<cluster>.<namespace>` |
| `takecare/values.yaml` | the chart's values: the platform's model and the four add-ons (kubernetes, prometheus, report, map) |
| `takecare/roles/doc.yaml`, `takecare/roles/intendant.yaml` | the Doc and the Intendant, level Apprentice |
| `takecare/connectors/knowledge.yaml` | the runbook source's connector, which the chart does not render |
| `.takecare/answers.yaml` | the answers, the ids answered "I don't know", and the question set's version; no secret value |

Read every `TODO` before installing: init does not ask for kagent's database, the Prometheus pods' labels or the Service's port, and the chart refuses to render until kagent's database is set.

Run again, it loads `.takecare/answers.yaml` and asks only the questions without an answer and those whose condition changed. It shows the diff of every file it changes. A file a person edited since the last run is kept when init has nothing new for it; otherwise init shows its diff and asks, and without a terminal it stops with exit code 2 unless `--overwrite` is given. It never deletes a file.

| Flag | Meaning |
|---|---|
| `--answers <file>` | the answers, in the format of `.takecare/answers.yaml`; nothing is asked, a prefilled answer is never used, and a missing answer is an error naming it |
| `--questions <dir>` | extra question files (spec 13 §4.2), checked whole before anything is asked; repeatable |
| `--dir` | the repository directory, `.` by default |
| `--map-dir`, `--resources-dir`, `--state-dir` | the directories, inside the repository: `map`, `takecare`, `.takecare` by default |
| `--overwrite` | replace the files a person edited |
| `--branch`, `--no-commit` | the branch to create and commit on (`takecare/init-<date>` by default; it must not exist yet), or no branch and no commit |

Every file is rendered and checked before the first is written: the YAML parses, the Map passes the Map server's checks with the files already there, and each TakeCare object passes its kind's schema. One fault stops the run, and nothing is written.

## `takecare status`

Shows what the install says about itself, for the operator's namespace (`--namespace`, `takecare-system` by default):

- the `TakeCarePlatform` and its conditions;
- each role (`TakeCareDoc`, `TakeCareIntendant`, `TakeCareRanger`): its level, its `Ready` condition, its other conditions that report a problem (not `True`, or `Degraded` set to `True`), and its blind spots;
- the Pisteur (`TakeCarePisteur`), as a role, with one more line: when it last swept, how that sweep ended, and its open findings by severity. What each finding means and how to close it is in [The Pisteur's findings](pisteur-findings.md). A reader whose role lacks `list` on `takecarepisteurs` sees the rest and the line `TakeCarePisteur: not readable (list on takecarepisteurs is forbidden)` instead;
- each `TakeCareConnector`: `Ready`, its tools counted by class (`read`, `propose`, `act`), the number marked `content`, and the Map revision a `map` connector serves;
- the five newest surveys and investigations: phase, trigger (the alert, for an investigation), age, and the reason of one that did not complete.

It prints what the API returned and computes no readiness of its own.

```bash
takecare status
takecare status --output json   # a stable shape, versioned by schemaVersion
```

A script can wait for an install with the exit code:

```bash
until takecare status >/dev/null; do sleep 10; done
```

## `takecare discover`

Shows the newest survey of an Intendant (`--intendant`, required when the namespace holds several; the only one by default), whatever its phase:

- its name, phase, trigger and age, and the reason of one that did not complete;
- the Map revision it surveyed against and the one the Intendant's map connector serves now; when they differ, it says that the survey predates the served Map;
- its proposals counted by action (add, update, remove, over the full set) and by source (import, agent, over the proposals the survey's status holds; the rest are in its ConfigMap, which `discover` does not read);
- each layer's seen, matched and proposed counts, with what it could not read and why;
- its blind spots.

It then prints the command that creates a new survey, with the Intendant's name and namespace filled in, for you to run with your own rights:

```bash
kubectl -n takecare-system create -f - <<'EOF'
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareSurvey
metadata: { generateName: intendant-by-hand-, namespace: takecare-system }
spec: { intendantRef: { kind: TakeCareIntendant, name: intendant } }
EOF
```

`discover` creates nothing: running the command is your act, with your rights. Once the new survey is `Completed`, `takecare review` turns its proposals into Map files.

```bash
takecare discover
takecare discover --intendant intendant --output json   # a stable shape, versioned by schemaVersion
```

## `takecare review`

Turns a survey's proposals into Map files, on a local branch of your Map's repository. [Reviewing the Intendant's proposals](review-proposals.md) walks through it.

```bash
takecare review                                   # the newest Completed survey, one screen per proposal
takecare review --survey intendant-q6w6z --accept 7ea96a023f5377bf --skip c99d0a2b8b21007e
takecare review --accept all --no-commit --map-dir /tmp/map
```

| Flag | Meaning |
|---|---|
| `--survey` | the survey; by default the newest `Completed` survey of the Intendant |
| `--intendant` | the Intendant, required when the namespace holds several |
| `--map-dir` | the Map directory, `map` by default |
| `--state-dir` | where the review record is kept, `.takecare` by default |
| `--accept <ids>\|all`, `--skip <ids>` | the decisions, without a terminal; a proposal neither accepted nor skipped is left for later |
| `--mark-validated` | mark every accepted Add and Update `validated`, today |
| `--all` | show the proposals already decided too |
| `--branch`, `--no-commit` | the branch to create and commit on (`takecare/review-<survey>` by default; it must not exist yet), or no branch and no commit |
| `--equipment-file` | the equipment list's file, `base-camp/equipment.yaml` by default |

After the Map's proposals, `review` shows the survey's **equipment proposals** (spec 18 §6): an `McpServer` or `Instructions` entry to add, a digest to append or drop, an entry to remove, each with its evidence (tool names and digests) and the diff of the equipment file. `--accept` and `--skip` take their ids like the Map's. It writes the resulting list only if it validates as `takecare validate --equipment` checks it, keeps the file's comments, creates a missing file with `enforcement: Audit`, and never changes `enforcement`. A proposal marked `entryFull` (an entry whose four digests are all in use) cannot be accepted: free a digest by hand first. The file joins the same local branch and commit; `review` never pushes. [The equipment list](equipment-list.md) walks through it.

With `--output json`, every run prints one object: the ids accepted, validated and skipped, the files written and deleted, the branch, and the faults when the resulting Map does not validate (`equipmentFaults` for the equipment list, with `equipmentFile`). An empty list prints as `[]`.

### A Mécano's maintenance: `takecare review --maintenance`

Shows one of the Mécano's maintenances as a person reads it, and records your verdict on its plan ([ADR 0023](../adr/0023-human-actions.md), spec 12 §19): the findings, `Now` first, with their evidence; at `Practitioner`, the plan's steps in order with their action class and the findings each answers, whether the plan was tested on a copy (with the copy's evidence) or **not tested on a copy**, and the pull requests opened; and the blind spots, what the maintenance could not read. A maintenance at `Apprentice` has no plan, and says so.

```bash
takecare review --maintenance mecano-2c9r1                         # show it; on a terminal, ask each step, then the plan
takecare review --maintenance mecano-2c9r1 --verdict partly --item upgrade-postgres=wrong --item migrate-ingress=right
takecare review --maintenance mecano-2c9r1 --output json           # show it, write nothing
```

Your verdict is one `TakeCareVerdict` on the maintenance, written as `takecare verdict maintenance` writes it (same write client, same rights, your username as its actor): `--verdict` on the plan as a whole (on the findings, without a plan), and `--item <step id>=right|partly|wrong` on each step you judge; a step left out is not judged. On a terminal and without `--verdict`, it asks each step (`s` skips one) and then the plan; `q` stops with nothing written. An item naming no step of the plan, or a verdict on a maintenance that has not ended, is refused before anything is written. Without `--verdict` and without a terminal, or with `--output json` and no `--verdict`, it only shows: nothing is written, and `--note` or `--item` alone is refused. `--note` is checked as `verdict`'s. `--maintenance` takes none of a survey's flags.

## `takecare validate`

Checks a Map directory offline, with the Map server's own checks: every file against `api/map/entry.schema.json`, the key against the file's place, every relation's target and types, the dates. It reports every fault at once, each with its file, and exits with 1 when there is one.

```bash
takecare validate --map-dir map
takecare validate --output json
```

With `--questions <dir>`, it also checks the question files of a directory (its `.yaml` and `.yml` files, in name order; the format is spec 13 §4.2) without asking anything or rendering any output. Every fault of every file is reported at once, each with its file: an unknown field or kind, an id defined twice, a `when` naming an unknown question or part of a cycle, a pattern or a template that does not parse, an output path that is absolute, leaves the directory, sits under `.git/` or `.takecare/`, or is not a `.yaml`, `.yml` or `.md` file, and more than 200 outputs. A template may use the predefined functions of Go's `text/template` and `quote`, `toYaml`, `lower`, `join` and `default`; `call` always fails, and a key the answers do not hold stops the rendering, through `index` as well (`{{ index .report "typo" }}` fails instead of printing `<no value>`). A directory without a question file is a fault.

```bash
takecare validate --map-dir map --questions questions
```

With `--equipment <file>`, it checks an equipment list (spec 18): the file against the `TakeCareEquipmentList` CRD's schema and CEL rules, embedded in the command, and the operator's own checks (a digest's form, a duplicate `addon` or `url`). With `--equipment` alone, the Map is not checked; add `--map-dir` to check both.

```bash
takecare validate --equipment base-camp/equipment.yaml
takecare validate --equipment base-camp/equipment.yaml --map-dir map
```

## `takecare verdict`

Records your verdict on a Doc's investigation, a Kiné's review, a Mécano's maintenance or a Coach's peak review: a `TakeCareVerdict` in the operator's namespace, whose `actor` is the username the API answers for you (a `SelfSubjectReview`, what `kubectl auth whoami` reads), never a name you type. The cluster's admission policy checks it, and refuses a verdict from a ServiceAccount.

```bash
takecare verdict investigation doc-7k2p9 wrong --note "the database failover was the cause"
takecare verdict review/kine-4x8q2 partly --item a1=right --item a3=wrong
takecare verdict maintenance mecano-2c9r1 --value right
takecare verdict peakreview peak-0a1b2c3d4e partly --item c-1=wrong
```

The target is `<kind> <name>` or `<kind>/<name>`, the kind being `investigation`, `review`, `maintenance` or `peakreview`; the value is `right`, `partly` or `wrong`, as the argument after the name or with `--value`. `--item <id>=<value>` judges one action of a review, one step of a plan or one change of a peak review (at most 20, none on an investigation). `--note` takes at most 1,024 characters on one line; a note shaped like a credential is refused, and not echoed. On a terminal and without a value, `verdict` shows the run's result (the diagnosis, the review's actions, the plan's steps or the peak review's changes, with their ids) and asks. A verdict is never changed: to change your mind, create a new one; the newest of yours on a run is the one that counts. The operator records it once the run has ended (condition `Recorded`).

## `takecare pause` and `takecare resume`

`pause` stops a role from starting new runs for a while, during an incident: it sets the role's `takecare.agaetis.fr/paused-until` annotation to now plus `--for`, in UTC, and nothing else. A run already started ends as usual, and the role runs again by itself at the end.

```bash
takecare pause doc doc --for 2h
takecare pause kine/kine --for 30m --yes
takecare resume doc doc
```

The role is `<kind> <name>` or `<kind>/<name>`, the kind being `doc`, `intendant`, `kine`, `mecano` or `coach`. `--for` is a duration from `1s` to `24h` (`90m`, `2h`). The Ranger and the Pisteur are never paused: the command refuses them, as the cluster does. A role already paused shows its current end and asks before it replaces it; without a terminal, pass `--yes`. A pause is not `spec.suspend`, the lasting stop, which changes through the role's pull request: neither command touches the spec.

`resume` removes the annotation, after showing its value; a role without one is reported, and nothing is written. Who paused or resumed a role is recorded only in the cluster's API audit log.

## `takecare training`

The demo of [spec 03](../specs/03-demo.md) on a k3d cluster of your own, to learn TakeCare on your laptop before it meets a real cluster: installed from the released images and charts of the command's own version, without a checkout of this repository.

```bash
export TAKECARE_MODEL_API_KEY=…   # the model key, or in your user settings file (see "Settings and the model key")
takecare training up
takecare training incident --scenario bad-config-rollout   # or the scenario in place, without --scenario
takecare training follow
takecare training verdict
takecare training maintenance   # spends the model key: asks first
takecare training survey        # --new asks for a new one, and spends the model key
takecare training ranger
takecare training pisteur       # --plant MCP-01, MCP-03 or SUP-01 gives it a flaw to find
takecare training reset
takecare training down
```

- **This machine's Docker only.** Every command first reads the Docker endpoint your environment selects (`DOCKER_HOST`, else `DOCKER_CONTEXT`, else your current Docker context) and stops with exit 2, naming it, unless it is a local socket (`unix://`, or `npipe://` on Windows): a `tcp://` or `ssh://` endpoint is refused.
- **Prerequisites**, checked next, each missing one named with its install page (exit 2): Docker running with at least 6 GiB of memory, `k3d` 5.9.0 or later and `helm` 4.3.3 or later (Helm 4 only) in `PATH`, and `cosign` v3. Those two versions are security floors: an older one is refused. From the floor up to the version this release is tested with (`hack/versions.env`: k3d 5.9.0, Helm 4.3.3), the command runs and prints a warning naming that version. `helm` is a prerequisite: the command does not embed Helm.
- **`up`** checks, keyless with cosign, the signature of each image and chart it is about to install against the release workflow's identity at exactly its own tag (`https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/v<version>`, issuer `https://token.actions.githubusercontent.com`); one that does not verify stops the run before anything is created. It then creates the k3d cluster `takecare-training` (`--name` to change it), installs the `takecare-crds` and `takecare` charts with the demo profile, the images by digest, applies the demo's Doc, Intendant, Kiné, Pisteur and `TakeCareDemo`, and waits for them to be `Ready`. Run again, it reports what is in place and changes nothing that is current. The fake forge's certificate, its CA and its tokens are valid for 30 days: an `up` with less than a day left makes them again, and the pods already running keep the old ones until they restart. On a training cluster that old, run `takecare training down`, then `up`, or restart its workloads yourself (`kubectl --kubeconfig <its kubeconfig> -n takecare-system rollout restart deployment`). The cluster's API server listens on `127.0.0.1` only. Run on a stopped cluster (after a restart of Docker, for instance), `up` starts it again. When the cluster it has just created does not answer as its own, it deletes that cluster and stops.
- **`incident`** starts the incident of the demo's scenario, as `make demo-incident` does, and prints when its alerts are expected. With `--scenario` (`proxy-timeout`, `bad-config-rollout` or `missing-secret-key`, the values of `TakeCareDemo.spec.scenario`), it first switches the demo to that scenario and resets the scenery, as `make demo-scenario` does.
- **`follow`** shows, as they happen, the alert, the investigation's phase, the Doc's diagnosis (with the Doc's nickname when it has one) and its publication, with the message the report server wrote to its log. Once the investigation has ended and is published, it goes on to the Kiné's review of it: its phase, then its problem and its actions, each with its id. It waits for that review at most 10 minutes after the investigation's end, and says when none came or why none will (a suspended Kiné, an investigation that is not `Completed`). `--no-review` stops at the publication. It only reads, and `Ctrl-C` ends it with nothing written.
- **`verdict`** waits for the incident's investigation to end, prints its diagnosis and its score against the scenario's file (the verdict lines `make demo-verdict` prints; [spec 14](../specs/14-scenarios.md)), then asks your own verdict, `right`, `partly` or `wrong` (`[r] right  [p] partly  [w] wrong  [q] stop`, `q` stops with nothing written; `--value` without a terminal, `--note` as `takecare verdict`'s), and records it as a `TakeCareVerdict` on the investigation in the training cluster, with that cluster's kubeconfig's identity as its actor. The scenario files ship in the command, at its version. It then shows the Kiné's review of the investigation when it has ended, asks your verdict on it, then on each of its actions (`[s] skip` leaves one out), and records one `TakeCareVerdict` on the review with an item per action judged; `q` records nothing on the review, and the verdict on the diagnosis stays. Without a terminal, `--review-value`, `--item <id>=<value>` (repeated) and `--review-note` give it; without `--review-value`, nothing is recorded on the review and the command says so. A review still running gets no verdict: `takecare training verdict --review` judges the review alone later. `--review-value` on a review that is not `Completed` is exit 2, and so is an `--item` that names none of its actions, before anything is written. The review is not scored. The demo's Kiné is an Apprentice: its review names the problem and the actions of earlier incidents still undone, sometimes none, and proposes none of its own; the output says so.
- **`maintenance`** asks the demo's Mécano for a maintenance. It says first that this spends your model key and asks (`[y/N]`), then creates one on-demand `TakeCareMaintenance`, as `make demo-maintenance` does, and follows it for at most 15 minutes: its phase, then its findings, its plan and steps, its pull requests on the fake forge, its blind spots and its publication. It scores it against the scenario `removed-api-upgrade`, asks your verdict on the plan, then on each step (or skip), and records one `TakeCareVerdict` on it. The demo's Mécano is an Apprentice, which gives findings and no plan: your verdict is then on the maintenance itself. Without a terminal, `--yes` and `--value` are both required, before anything is created, so that no run is spent without its verdict; `--item` and `--note` complete it. A `--value` given this way is recorded only on a `Completed` maintenance, and an `--item` that names no step is said and left out. A maintenance already running is followed, not doubled. `Ctrl-C` stops following and leaves the maintenance: the command prints how to judge it once it has ended, with `takecare review --maintenance` and the training cluster's own kubeconfig.
- **`survey`** shows the newest survey of the demo's Intendant: its phase, trigger and age, its proposals for the Map counted by action and source, each with its id, key, source and evidence, then those for the equipment list. It asks no verdict, needs no Map checkout and writes no file: on a real install, [`takecare review`](#takecare-review) turns proposals into Map files and a local commit. With `--new`, it first asks for a new on-demand survey, which spends your model key (`[y/N]`, `--yes` without a terminal), follows it for at most 17 minutes and shows it; a survey in flight is followed, not doubled. One that ends without completing (`Failed`, for example) is shown too, with exit code 1. While a flaw is planted for the Pisteur, it warns first: the survey may have read the flaw's objects.
- **`ranger`** shows the demo's Ranger, and only reads: its level, whether its Markers are enforced and why, each Marker, its caps and the names of its masking and filtering patterns, then what it masked, refused (`rejected`) and limited (`rate-limited`) since the incident started, or since the demo was created when none ran. The counts come from the demo's Prometheus; the Ranger reads them once a minute, so the last minute may be missing. Zero is a result, and often the right one: the demo's Doc seldom has anything to mask. When the operator restarted since, or when Prometheus no longer holds a reading that old, the output says from when it counts; when Prometheus cannot be read, it says so and prints no count. It prints none either while the Ranger itself does not read the gateway's counters (Prometheus unreachable, a suspended Ranger) or while that is not known yet, and gives the Ranger's own reason.
- **`pisteur`** shows the demo's Pisteur, and only reads: its last sweep and how it ended, its open findings by severity, each with its object, its evidence and its remedy, and its blind spots with their reasons. When the last sweep failed, it says why, and that the findings shown are the last completed sweep's; until one has completed, it gives no count. On the demo, blind spots are expected: its connector reads neither RBAC objects nor kagent's kinds. The Pisteur calls no model.
- **`pisteur --plant <check>`** gives the Pisteur a flaw to find, `MCP-01` (an MCP server no NetworkPolicy protects), `MCP-03` (an MCP server no connector names) or `SUP-01` (an image named by tag), in the demo's application namespace. It waits for the next sweep, at most 10 minutes (the demo's Pisteur sweeps every five), and shows the findings it expected and those it got; `MCP-01` and `SUP-01` give `MCP-03` too. A finding that did not come is exit 2. What it plants grants nothing and runs nothing: a labelled Service, with a Pod that is never scheduled and names an image that does not exist, and a NetworkPolicy on that Pod for `SUP-01`. It then asks whether to delete the flaw (`[Y/n]`); without a terminal, or with `--yes`, it deletes it, and `--keep` leaves it. `Ctrl-C` during the wait or at the question leaves the flaw too, with exit code 2. When it does not delete the flaw, it reads the cluster again and says what is still planted there. One flaw at a time: a second `--plant` replaces the first, and two terminals never leave two. When another terminal deleted or replaced the flaw during the wait, the command says so, does not judge a sweep that lacks a finding (exit 2), and leaves what is planted now. It deletes only the flaw it planted, after a wait that failed or at the question too; `--heal` deletes whichever is there. While one is planted, every other `training` command but `down` ends with a reminder, and so does a `--plant` that was refused or failed before it planted anything.
- **`pisteur --heal`** deletes the planted flaw, by its label and in that namespace only, then waits for the sweep that resolves its findings; before the Pisteur's first completed sweep, it says that they are not known. `reset` deletes it too, and `down` removes it with the cluster.
- **`reset`** brings the demo back to its healthy state, as `make demo-reset` does: the workloads healthy, the investigations of the demo's namespace deleted, and a planted flaw with them.
- **`down`** deletes the cluster and its state directory after naming them and counting the cluster's nodes, and asks before it does (`[y/N]`); `--yes` without a terminal. It is the one command that also takes a cluster made by an earlier version.
- **One at a time**: an `up` or a `down` refuses, exit 2, while another one runs on the same cluster, and names its process.
- **`Ctrl-C`** during `up` is forwarded to `helm`, which records its release as failed and ends (it is killed only after 30 seconds); the next `up` installs again. A release `helm` left pending (killed before it ended, or an `up` still running elsewhere) stops the next `up` before it installs: it names the command that clears it, `helm uninstall` for a release never installed, `helm rollback` otherwise, with the training cluster's own kubeconfig, and runs neither itself. During a wait (`up`, `incident`, `verdict`), it says it was interrupted.

**The guard.** Before any request, every command checks that the cluster is the one it created, and stops with exit 2, naming the check, when one fails ([spec 13 §13.6.1](../specs/13-tui.md)):

| Check | What must hold | What to do when it fails |
|---|---|---|
| 0, local Docker endpoint | Docker is reached through a local socket | unset `DOCKER_HOST`, or `docker context use` a local context |
| 1, record | the state directory, a real directory only you can open, records the cluster, with the digest of its certificate authority and the Docker endpoint it was created on | no record: `takecare training up`. A record of an earlier version: `takecare training down`, then `up`. A link in place of the directory: remove or rename it. A directory others can read: the `chmod` line the message gives. One they can write in: `takecare training up`, which also empties its cache |
| 2, owner token | each node and the one load balancer carry the record's label | the cluster is not the command's: choose another `--name`. No node left: `takecare training up` makes it again, unless the cluster was created on another Docker: select that one again (`DOCKER_HOST`), or remove the state directory yourself when it is gone for good. No load balancer (an `up` killed while k3d created the cluster): remove the containers the message names, then `takecare training down` |
| 3, API server | the kubeconfig names the `127.0.0.1` port Docker publishes for this cluster, and the server there presents the recorded certificate authority | a stopped cluster: `takecare training up`. Otherwise `takecare training down`, then `up` |
| 4, demo | the cluster holds the `TakeCareDemo` `demo` | a first `up` that never ended: `takecare training up` finishes it. Otherwise `takecare training down`, then `up` |

`up` and `down` run on clusters that are missing, stopped or half made, so they skip the checks such a state cannot pass (spec 13's table says which). `down` looks at the containers again once you have agreed, and deletes nothing when they changed, or when the cluster holds a container that `takecare` did not create, a registry included, which `k3d` may delete with it: its message names them. `k3d` also removes the cluster's network and the Docker volumes labelled with its name, which `down` does not check. A state directory on a disk without file modes (some network or removable disks) stays open to others whatever `chmod` says, so every command but `up` and `down` refuses it: set `XDG_STATE_HOME` to another place. **A cluster made by an earlier version of the command** has no digest in its record: `down` removes it, and every other command, `up` included, refuses it with exit 2 and says to run `takecare training down`, then `takecare training up`.

It writes only into the cluster it created, with that cluster's own kubeconfig: it never reads yours, never merges into it and never changes its current context, and it refuses `--kubeconfig` and `--context`. It keeps every file it writes in its state directory, readable by you alone, the caches of `helm`, `k3d` and `cosign` included. `docker`, `k3d`, `helm` and `cosign` get a short list of your environment's variables (`PATH`, your home, the proxy settings…) and the paths of that directory, never your `KUBECONFIG`, your `HELM_*`, `DOCKER_*` or `COSIGN_*` settings, nor the model key. It records the cluster it created in that directory (`$XDG_STATE_HOME/takecare/training/<name>/`, `~/.local/state/…` on Linux without it, `~/Library/Application Support/takecare/training/<name>/` on macOS, `%AppData%\takecare\training\<name>\` on Windows), with the cluster's kubeconfig (`kubeconfig`, which `takecare status --kubeconfig` reads), and marks the cluster's nodes and load balancer with a label of its own: every `training` command but a first `up` refuses a cluster of that name that it did not create. In that cluster, `up` applies only the demo's namespace, its Secrets and ConfigMap and the demo's objects, `incident` writes only the demo's scenario and incident annotation, `follow` writes nothing, `verdict` writes only your verdicts on the investigation and on its review, `maintenance` one `TakeCareMaintenance` and your verdict on it, `survey` nothing without `--new`, one `TakeCareSurvey` with it, `ranger` nothing, and `pisteur` nothing but the planted flaw's objects with `--plant`, and their deletion. The model key goes from the environment or your settings file to the cluster's Secret in the request's body: never to another file, a log, a process argument or the screen. A dev build (no release version) has no signed images to install: `up` says so and stops; from a checkout, use `make demo-up`.

## `takecare guide`

A person converses with a Guide that serves them: the approved list names them as an entry of kind `Person`, and the Guide's `spec.rope.people` names that entry ([the Guide](guide.md#talking-with-it-yourself)). Anyone else gets the Rope's 403, and the command exits 2.

```bash
takecare guide <guide> [--url U] [--ca-file F]                        # an interactive conversation
takecare guide <guide> --ask "<question>" [--continue <conversation>]  # one question, for a script
takecare guide <guide> --ask "<question>" --output json                # a stable shape, versioned by schemaVersion
```

It calls the Guide's Rope with your own token and reaches no other address ([spec 16](../specs/16-guide.md) §6). The address is `--url`, else the Guide's `status.rope.url`, read with your kubeconfig (`--namespace`, `takecare-system` by default; `--kubeconfig`, `--context`). TLS is verified against the system's roots plus `--ca-file`. It writes nothing to any cluster and no file, and every text the Guide returns goes through the printable filter. When the connection drops before the whole answer, or the gateway answers 502, 503 or 504 in the Rope's place, it sends the question once more two seconds later, as the same message, and the Guide answers it once. The gateway counts both calls in your rate (the Guide's `spec.rope.callerLimit`): with a low rate or no burst, the second one can be refused with 429 although the first was served, and the answer is then in the conversation's record. If the connection drops again while the turn runs, the error names the conversation, whose record keeps the answer.

**The token.** `TAKECARE_GUIDE_TOKEN_COMMAND` names the command that prints your token on its standard output. It is read from the process environment only, never from a settings file (spec 13 §3.7). Its value is split on spaces into a program and its arguments, with no shell, quoting or expansion; the program is found on `PATH` when it has no `/`, and its standard error goes to your terminal. It runs again before a turn when the token expires within a minute. The token is held in memory only: never written, logged or printed. Unset or empty, the command stops with exit 2 naming the setting.

An answer for which no connector was read ends with the line `TakeCare: no connector was read for this answer.`, and one whose reads could not be checked says that instead: the operator writes it, not the Guide ([spec 16](../specs/16-guide.md) §5.4).

In a conversation, a line is a question; `/exit`, the end of input or Ctrl-C between turns ends it; Ctrl-C during a turn stops waiting for it, and the turn ends on the server as it would without the command. `--output json` needs `--ask`.

| Code | Meaning for `guide` |
| ---- | ------------------- |
| 0 | the turn was answered, or the Guide asked a question back; a conversation ended normally |
| 1 | the turn was refused or failed, or the conversation had ended |
| 2 | the command could not run: a usage error, the Guide's address it could not read, the token command failing, and the Rope's 401, 403 and 429 |

## `takecare config view`

Shows the settings files the command looked for and each `TAKECARE_` setting set, with its value, the source it comes from and the ones it overrides; a secret's value, and that of any setting the command does not know, is masked. See [Settings and the model key](#settings-and-the-model-key).

```bash
takecare config view
takecare config view --env-file ./ci.env --output json   # a stable shape, versioned by schemaVersion
```

## `takecare version`

Prints the release version, the commit and the Go version the binary was built with. It reads no cluster. `--output json` prints the same as an object.

## Common flags and exit codes

Every command takes `--output text|json`, `--no-color` and `--accessible`. `init` asks with forms, full screen on a terminal, or with line prompts for a screen reader with `--accessible` or `TAKECARE_ACCESSIBLE=1`; `review` asks with line prompts. Only `init`'s forms print color, and `--no-color` turns it off, in full screen and in line prompts. Only `init`, `review`, `verdict`, `pause`, `training verdict`, `training maintenance`, `training survey --new`, `training pisteur --plant` and `training down` prompt, and only on a terminal: without one, `training pisteur --plant` deletes its flaw unless `--keep`, `init` reads `--answers`, `review` reads `--accept` and `--skip` (`--verdict` and `--item` for a maintenance), `verdict` and `training verdict` their value (`--value` for `training verdict`), `training maintenance` `--yes` and `--value`, `pause`, `training survey --new` and `training down` `--yes`, and each stops with exit code 2 when an answer is missing. A `Ctrl-C` at a prompt ends it with nothing more written or deleted. `verdict`, `pause` and `resume` take `--namespace` (the operator's, `takecare-system` by default), `--kubeconfig` and `--context`, and their flags may follow the target.

| Code | Meaning |
|---|---|
| 0 | done (for `discover`, whatever the survey shows; for `verdict` and `review --maintenance --verdict`, the record created; for `pause` and `resume`, the annotation set or removed, or no pause to remove); for `status`, the platform, every role and every connector `Ready`; for `validate`, a valid Map and valid question files |
| 1 | a finding: for `status`, something not `Ready` (or no platform at all); for `validate`, a fault in the files; for `review`, a result that does not validate (nothing is written); for `training survey --new`, a survey that ended without completing |
| 2 | the command could not run: a usage error, a refusal by the API (RBAC or an admission policy: the message names the ClusterRole you need or the rule you broke), a kubeconfig, a list or a file it could not read, a survey not `Completed`, a verdict on a maintenance that has not ended, a question file or a rendered file with a fault (`init`, nothing written), a file a person edited without `--overwrite`, a dirty working tree on the paths `init` or `review` writes, a refused commit |
