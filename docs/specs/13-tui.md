# 13 — The TUI: the `takecare` command

| | |
|---|---|
| Status | Proposed |
| Date | 2026-11-24 |
| Related decisions | ADR 0001, 0008, 0014, 0015, 0019, 0023; specs 03, 04, 06 (§5, §11), 08 (§4, §6), 10 (§3, §4, §7), 14 |
| Amended | by ADR 0023 (Accepted): the training ground (§13), the action commands and the write scope (§14), a role's pause in `status` (§3.2); the settings files, read the way kubectl reads its kubeconfig (§3.7, §13.2); the training ground per role, its full list of writes and its shared guard (§13.1, §13.6), with ADR 0042 (Proposed) for its Guide |

## 1. Purpose

`takecare` is one command-line tool for the people who set up and keep a TakeCare install. It works on files in the user's Git working copy and reads the cluster. **It writes into a cluster only in two bounded ways**: the human actions of ADR 0023 (a verdict record, a role's pause annotation), written with the person's own identity (§14), and the k3d cluster of the training ground, which it creates itself and is the only cluster it installs into (§13). Nothing else, ever.

It replaces hand work that the docs describe today with `kubectl` and `jq` (`docs/how-to/review-proposals.md`), and it writes the first files of an install from a few factual questions. Its interactive screens are a convenience: every command also runs without a terminal, from flags and files, and that form is the one the tests and CI use.

## 2. What it does and does not do

It does:

- ask factual questions about the ground (clusters, namespaces, teams, alert source, report destination, where each credential lives) and write skeleton files into a Git working copy (`init`, §4);
- show what an install says about itself: the platform, each role with its level, readiness and blind spots, the connectors, the newest surveys and investigations (`status`);
- show the newest survey of an Intendant and print the command that creates a new one (`discover`);
- list a survey's proposals, let a person accept or skip each, and write the accepted ones as Map files (`review`);
- check the Map files and question files offline, with the code the Map server runs (`validate`);
- create a local branch and a commit for the files it wrote, with the user's own Git identity and signing (§7);
- record a person's verdict on a run, and pause or resume a role, as ADR 0023 defines them (§14);
- create, play on and remove a training ground: a k3d cluster of its own with the demo installed (§13);
- print a completion script for zsh, bash or fish (`completion`, §3.8): it reads nothing, no settings, file or cluster, and writes only the script, to standard output;
- hold a conversation with a Guide through its Rope (`guide`, spec 16 §6): it calls the Rope's public address only, over HTTPS, with the person's own token, which it holds in memory only.

It does not:

- create, update, patch or delete any object in a cluster, other than the human actions of §14 and, in its own training cluster only, what §13 installs; change the user's kubeconfig or its current context;
- run Helm, `kubectl apply` or a GitOps sync against any cluster but its own training cluster (§13): for an install, it writes files, and the user's Helm or GitOps applies them;
- call a model, an agent, the gateway or an MCP server (the training ground's roles call their model through their own gateway, in the training cluster, never the command). One exception: `takecare guide` calls a Guide's Rope, at its public address and no other, as a caller with the person's own token (spec 16 §6.1): no model, no MCP server, no other gateway route, no agent's A2A endpoint. `takecare training guide` makes the same calls to the training Guide's Rope, in the training cluster only (§13.6.6);
- push to a remote, open a pull request, or hold a forge credential;
- ask for, print or store a secret value: a question asks where a Secret lives, by name and key, never its value. One exception, for one credential: `takecare guide` holds the person's token for the Rope, read from the standard output of their own token command (§3.7), in memory only, for its calls to the Rope; it is never written to disk, a log, a process argument, an environment variable or the screen, and never asked for at the prompt. In the training ground only, `takecare training guide` signs its own short-lived token for the training Guide, with a key it makes for each session and holds in memory only, never written (§13.6.6, ADR 0042);
- send telemetry anywhere.

## 3. Commands

The binary is `takecare`. Commands are named by function. Every command takes `--output text|json` where it prints a result, `--no-color`, and `--accessible` (also `TAKECARE_ACCESSIBLE=1`), which replaces full-screen screens with line prompts for screen readers (Huh's accessible mode, §8). Without a terminal on standard input, a command never prompts: it reads its flags and files, and a missing answer is an error naming the flag.

Exit codes, the same for every command:

| Code | Meaning |
|---|---|
| 0 | done; for `status` and `validate`, everything Ready or valid |
| 1 | a finding: something not Ready (`status`), a fault in the files (`validate`), a review whose result does not validate (`review`) |
| 2 | the command could not run: a usage error, a cluster or file it could not read, a dirty working tree (§7) |

Every text a command prints in text output that comes from the cluster, a model or a file the user passes (a name, a condition's reason or message, a blind spot, a run's reason, a validation fault, an API server's error) reaches the terminal without control sequences: C0 and C1 control characters (ANSI color and cursor sequences, OSC hyperlinks and clipboard writes) and Unicode format characters (bidirectional overrides, zero-width characters) are dropped, and a field printed on one line or in a table cell has its line breaks and tabs turned into spaces, so that a value cannot draw a row or a column of its own. `--output json` is data for a program, not a screen: it carries the values as the cluster holds them, encoded by JSON.

The supported skew is kubectl's: a `takecare` works with a cluster whose TakeCare is at most one minor version older or newer, in the same major version. The commands that reach a cluster (`status`, `discover`, `review`, and the action commands `verdict`, `pause` and `resume` of §14, once their action is done) compare their version with the `app.kubernetes.io/version` label the chart puts on the `TakeCarePlatform`: beyond that skew, they print one warning line on stderr, or a `versionSkew` field with `--output json`, and go on; a dev build, a platform without the label, or a platform the user cannot list (only `status` needs that right otherwise) gives no warning, and the warning never changes the exit code. The command never updates itself and calls nothing outside the cluster for it.

### 3.1 `takecare version`

Prints the release version, the commit and the Go version it was built with. `--output json` prints the same as an object. No cluster call.

### 3.2 `takecare status`

Reads the cluster (§6) and shows, for the operator's namespace (`--namespace`, `takecare-system` by default):

- the `TakeCarePlatform`: its conditions;
- each role (`TakeCareDoc`, `TakeCareIntendant`, `TakeCareRanger`): its nickname when it has one, as "nickname · kind" (spec 06 §1), its level, its pause (ADR 0023): the end of an honoured one, or why one was ignored, `Ready` with its reason and message, its other conditions that are not `True`, its blind spots with their reasons;
- the `TakeCarePisteur`, as a role, with one more line (spec 17 §12): its last sweep's time and outcome, and its open findings counted by severity, as its status counts them. A cluster whose CRDs predate the kind has no Pisteur, and `status` shows the rest; a reader refused the list of `takecarepisteurs` is shown the rest too, with a line saying the Pisteur is not readable, the one list whose refusal does not stop `status`;
- each `TakeCareConnector`: `Ready`, its tools counted by class (`read`, `propose`, `act`) and, separately, the number marked `content` (ADR 0014 §5), its Map revision for a `map` connector;
- the five newest `TakeCareSurvey` and `TakeCareInvestigation` records: phase, trigger, age, and the reason of one that did not complete.

It prints what the API returned, in the API's words: it does not compute a readiness of its own. Exit code 1 when the platform, a role or a connector is not `Ready`, so that a script can wait on it. `--output json` is a stable shape, versioned by a `schemaVersion` field.

### 3.3 `takecare discover`

Read-only. For an Intendant (`--intendant`, the only one in the namespace by default; with several, the flag is required), it shows the newest survey: its name, phase, trigger, age, the Map revision it surveyed against and the one the map connector serves now, its proposals counted by action and source, each layer's seen, matched and proposed counts with its `notSeen` lines, and its blind spots. When the two Map revisions differ, it says that the survey predates the served Map.

It then prints the command that creates a new survey, with the Intendant's name and namespace filled in, for the person to run with their own rights:

```bash
kubectl -n takecare-system create -f - <<'EOF'
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareSurvey
metadata: { generateName: intendant-by-hand-, namespace: takecare-system }
spec: { intendantRef: { kind: TakeCareIntendant, name: intendant } }
EOF
```

`discover` never creates the survey itself, and never runs `internal/discovery` from the laptop. Running the import locally, with the user's kubeconfig, against the Map of the local checkout, is a later option (Open questions).

### 3.4 `takecare review`

Turns a survey's proposals into Map files (spec 08 §4, spec 10 §7). Inputs: the survey (`--survey <name>`; by default the newest `Completed` survey of the Intendant given by `--intendant`, the only one in the namespace by default, the flag being required with several, as for `discover`), the Map directory (`--map-dir`, `map` by default, §5).

1. It reads the survey. A survey that is not `Completed` is refused with its phase and reason (exit 2).
2. It reads the full set from the ConfigMap that `status.proposalsConfigMap` names. When it cannot read it (no right, or deleted), it works on the proposals the status holds and says how many it did not read; it never guesses the rest.
3. It hides the proposals already decided in `.takecare/review.yaml` (§5) whose entry has not changed since, unless `--all` is given.
4. One screen per proposal: its id, action, key, source, evidence (the tool names, spec 10 §5), and the diff between the local file and the proposal's entry. When the survey's Map revision is not the local checkout's `HEAD` of the Map directory, the screen says so, and the diff is against the local file, which is what the pull request changes.
5. The person picks, for each: **accept**, **accept and mark validated** (`status: validated`, `lastValidated` today), **skip**, or **later** (not recorded).
6. It computes the result in memory: Add writes `map/<type>/<name>.yaml`; Update replaces the file with the entry; Remove deletes the file and the relations other entries declare to it, each listed in the diff. The `provenance`, `created` and `owner` of an existing file are kept on Update, as the Intendant keeps them.
7. It validates the whole resulting Map with the Map server's checks (§3.5). When it does not validate, it prints every fault and writes nothing (exit 1).
8. It writes the files and `.takecare/review.yaml`, then makes the branch and commit (§7).

Non-interactive: `--accept <id,...>|all`, `--skip <id,...>`, `--mark-validated` (applies to every accepted Add and Update). A proposal neither accepted nor skipped is left for later.

`review` is a person's act (spec 06 §5, invariant 4): nothing is accepted by default, and `--accept all` must be typed.

**The equipment proposals** (spec 18 §6). After the Map's, `review` shows the survey's equipment proposals on the same screens: the proposal (id, action, kind, name), its evidence and the diff of the equipment file. It reads the full set from the ConfigMap that `status.equipmentProposals.configMap` names, as in step 2. `--equipment-file <file>` names the file (default `base-camp/equipment.yaml`). The command:

- computes the resulting list in memory and validates it as `validate --equipment` does (§3.5); if the Map or the list does not validate, it prints every fault and writes nothing (exit 1);
- keeps the file's comments, and gives a file that does not exist yet `enforcement: Audit`;
- never changes `enforcement` through an accepted proposal;
- cannot accept an `Update` whose evidence is `entryFull` (it has no entry): its screen offers skip and later only, `--accept <id>` naming it is refused (exit 2), and `--accept all` leaves it for later and says so;
- records the decided ids in `.takecare/review.yaml`, as for the Map's;
- adds the equipment file to the local branch and commit of §7, never a push, a remote or a pull request.

The ids of `--accept` and `--skip` name Map and equipment proposals alike. A survey with no equipment proposal leaves the equipment file untouched.

### 3.5 `takecare validate`

Offline. Checks the Map directory (`--map-dir`) with the same code as the Map server (`internal/mapserver`): every file against `api/map/entry.schema.json` (embedded at build time) and the checks the schema cannot express (the key matches the file's place, every relation's target exists, the relation types follow spec 08 §2, the dates exist). It reports every fault at once, each with its file. With `--questions <dir>`, it also checks question files (§4.2) without running them. With `--equipment <file>`, it checks the equipment list (spec 18 §6.3): the file against the `TakeCareEquipmentList` CRD's schema and its CEL rules (the CRD embedded at build time, the rules evaluated by the Kubernetes API server's own CEL library) and the operator's own checks (`equipment.Validate`: a digest's form, duplicate `addon` or normalised `url`). With `--equipment`, the Map is checked only when `--map-dir` is given too. For a person before a commit, and for a CI job on the Map's repository.

### 3.6 `takecare init`

Asks the questionnaire (§4) and writes the skeleton files (§5). Inputs: the built-in question set, the question files given with `--questions <dir>` (repeatable), or an answers file for a run without questions (`--answers <file>`). It writes into the repository directory (`--dir`, `.` by default).

Run again, it loads `.takecare/answers.yaml`, asks only the questions without an answer and those whose `when` changed, and shows the diff of every file before writing. It never overwrites a file a person edited since the last run without showing the diff and asking (non-interactive: the run stops with exit 2 unless `--overwrite` is given).

### 3.7 Settings and `takecare config view`

The command's settings are the environment variables named `TAKECARE_*`: the model key of the training ground (`TAKECARE_MODEL_API_KEY`, §13.2), `TAKECARE_ACCESSIBLE` (§3) and the Guide's token command (`TAKECARE_GUIDE_TOKEN_COMMAND`, below), which is read from the process environment only. It finds the others the way `kubectl` finds its kubeconfig. Sources, highest precedence first:

1. the process environment, which always wins;
2. the file named by `--env-file <path>`, else by `TAKECARE_ENV_FILE`, as `--kubeconfig` and `KUBECONFIG` name a kubeconfig; a named file that does not exist, cannot be read or is not a regular file stops the command with exit 2;
3. the user's file, `$XDG_CONFIG_HOME/takecare/env`, else `takecare/env` in the user's configuration directory as Go names it (`~/.config` on Linux, `~/Library/Application Support` on macOS, `%AppData%` on Windows), as `~/.kube/config`; a missing one is no error.

A `.env` in the current directory is not read. An empty value counts as unset, in the environment as in a file. The commands that read settings, `init`, `training` and `config view`, take `--env-file`; the others read no settings file.

- **Format**: plain `KEY=value` lines; blank lines and `#` comments are skipped; an `export` prefix is allowed; a value may be quoted with `"` or `'` and is then taken as written, with no escape; an unquoted value ends at a `#` that follows a space. Only keys that start with `TAKECARE_` are read: every other line is ignored. Nothing is expanded (`$HOME` stays `$HOME`) and nothing is run. A malformed `TAKECARE_` line stops the command with exit 2, naming the file and the line, never its content.
- **Modes**: a file that holds `TAKECARE_MODEL_API_KEY` must not be open beyond its owner (a mode wider than `0600`): the command refuses it with exit 2, naming the file and the fix (`chmod 600 <file>`), never the value. A file without the key that is too open is read, with a warning on stderr. Windows has no such modes and is not checked.
- **Values are never shown, written or exported**: the command never prints, logs or writes a value, never writes these files, and never puts a value from a file into its own environment or into the environment of a binary it runs (§13.1).
- **`TAKECARE_GUIDE_TOKEN_COMMAND`**, the command that prints the person's token for `takecare guide` (spec 16 §6.1), is read from the process environment only, never from a settings file: a settings file never makes the command run a program. `takecare guide` reads no settings file; a settings file line holding the key is ignored by the commands that read one, with a warning on stderr naming the file and the line, never the value, before its value is read, and `takecare config view` shows the key from the environment only. Its value is split on spaces into a program and its arguments, with no quoting, no escape and no expansion (`$HOME` stays `$HOME`); empty fields from repeated spaces are dropped. The program is run directly, found on `PATH` when it has no `/`. An empty value is unset, and `takecare guide` stops with exit 2 naming the setting. Its environment is the process environment, unchanged: no setting value, from a file or otherwise, is added to it. Its standard error is passed to the person's terminal; its standard output is read as the token and nothing else.
- **`takecare config view`** lists the files it looked for, whether each was found, and each setting set, with the source it comes from and the sources it overrides; every value is masked. `--output json` gives the same, versioned by `schemaVersion`.

### 3.8 `takecare completion`

`takecare completion zsh|bash|fish` prints the shell's completion script on standard output and exits 0; another shell, or none, is a usage error (exit 2). The script completes the commands, the subcommands of `training` and `config`, each command's first word where it has fixed ones (`verdict`'s kinds, a role's kind, the shells), each command's flags, and the fixed values of a flag where the command knows them (`--output text|json`, a verdict's `right|partly|wrong`, `--scenario`). It is built from the command's own command table and each command's own flag set, so that a new command or flag is completed without a change here. The scripts are plain shell, with no library: zsh's completion system (`_arguments`), bash's `complete -F`, fish's `complete`.

It reads nothing: no settings (§3.7), no file, no kubeconfig, no cluster, no network; it writes only the script, to standard output. Homebrew runs it at install time to install the completions (`generate_completions_from_executable`).

## 4. The questionnaire

### 4.1 The built-in questions

Factual questions about the ground only: what is there, where, and who owns it. No question asks for a judgement, a priority or a method, and no question asks for a secret value. Every question carries a "why" line, shown with it, and accepts "I don't know", recorded as `unknown`; a writer that needs an unknown answer leaves a `TODO` comment in the file, never a guessed value.

| Id | Question | Why | Default |
|---|---|---|---|
| `cluster.name` | The cluster's name, as a DNS label, or empty for a single-cluster install | Names the cluster in namespaces and sources (ADR 0016, decision 5) | |
| `operator.namespace` | The namespace the operator runs in | Where the roles and connectors are created | `takecare-system`, the namespace `status` and `discover` read by default |
| `environments` | The namespaces that hold the applications, one environment each | `environment/*` entries and the roles' scope | |
| `teams` | The teams that own them, with the namespaces of each | `team/*` entries and `owner` | |
| `alerts.source` | The alert source: Prometheus Alertmanager, or none yet | The Doc's alert intake (spec 02 §1) | Prometheus Alertmanager |
| `metrics.service` | The Prometheus service the alerting rules are loaded in, as `<namespace>/<name>`, or none | The `metrics` connector (spec 10 §4) and `observability/*` | `monitoring/kube-prometheus-stack-prometheus` |
| `report.kind` | Where results are posted: Slack, or the report server's log | The `report` connector (spec 05) | |
| `report.destinations` | The destination for each level and for reviews (channel names) | The roles' `report` | |
| `report.secretRef` | The name of the Kubernetes Secret (not its content) that holds the report credential, with its namespace and key | Named in the connector, never read | |
| `model.provider` | The model provider and model name | The platform's model (spec 01) | |
| `model.secretRef` | The name of the Kubernetes Secret (not its content) that holds the provider key, with its namespace and key | Named in the platform, never read | |
| `map.repository` | The Map's Git repository URL, its branch and the directory that holds `map/` | The `map` connector (spec 08 §5) | |
| `map.secretRef` | The name of the Kubernetes Secret (not its content) that holds the Map's read-only deploy key or token, with its namespace and key | Named in the connector, never read | |
| `knowledge` | A runbook source served over MCP, or none | The Intendant's `knowledge` connectors | |

The set and its texts are factual and reviewed like code with every change.

Only the questions whose usual answer is known have a default; the rest of the ground is the customer's, and no Secret is ever prefilled. The default of `metrics.service` is the Prometheus service of the kube-prometheus-stack chart: the chart names it `<fullname>-prometheus`, where the full name is the release name when it holds the chart's name, so a release named `kube-prometheus-stack` gives `kube-prometheus-stack-prometheus`; the chart's documentation presumes the `monitoring` namespace. With another release name the service is named after it, which the question's text says.

### 4.2 Question files

The questionnaire is loaded from files. The built-in set is itself one, embedded in the binary; `--questions <dir>` adds the files of a directory, read in name order. A file is YAML:

```yaml
version: 1
questions:
  - id: oncall.channel
    text: The channel the on-call team reads
    why: Where the Doc's diagnoses are posted at Practitioner
    kind: text            # text, choice, list, bool, secretRef
    when: { id: report.kind, equals: Slack }
    validate: { pattern: '^#[a-z0-9-]{1,79}$' }
    default: '#on-call'   # optional: prefilled, never answered alone
outputs:
  - path: takecare/oncall-notes.md
    template: |
      On-call channel: {{ .oncall.channel }}
```

- `id` is unique across all files; a file reusing an id, or redefining a built-in one, is refused.
- `kind: secretRef` asks for a Secret's namespace, name and key, in three fields labeled "Secret namespace", "Secret name" and "Key in the Secret"; `?` as the namespace is "I don't know". No kind takes a secret value.
- `default` is optional: a string for `text` and `choice`, a list of strings for `list`, a boolean for `bool`. The form prefills it, in full screen and in line prompts (where an empty line keeps it and `-` stands for an empty answer the question accepts), and shows it in the prompt; the person confirms or changes it, and "I don't know" stays available. Nothing is ever answered with a default without the person: a run with `--answers` reads only the file, and a question missing from it is an error even when it has a default. A default is checked like an answer when the file is loaded (its type, its choice or pattern, the credential shapes below), and a `secretRef` question takes none: a faulty default is a fault of its file, reported with the others.
- Renaming a question's id changes the question set: it bumps the set's version and the answers file's, and `init` keeps reading the previous version's names, so that a `.takecare/answers.yaml` written before still loads. Version 2 of the built-in set renamed `map.secret`, `report.secret` and `model.secret` to `…secretRef` before anyone had used `init`, and reads no earlier name.
- `when` shows a question only when an earlier answer has a value; a cycle is refused.
- A file is checked whole before any question is asked: every fault of every file is reported at once (unknown field, unknown kind, duplicate id, cycle, a `when` naming an unknown id, a refused default, a template that does not parse), and nothing is asked or written.

Answers that look like a credential are refused at input, in every kind: a private key header, the token prefixes the repository's secret scanner knows, and long high-entropy strings in a field that does not expect them. The answer is not echoed back in the refusal.

### 4.3 Outputs and their sandbox

A question file may carry `outputs`: Go `text/template` templates rendered with the answers. `text/template` trusts its template authors and escapes nothing (its package documentation); the files a user passes are theirs, and the sandbox bounds what a template can do:

- **Data**: the answers only, as strings, lists of strings and booleans, keyed by id; no function value, so the predefined `call` has nothing to call, and it is replaced by a function that fails.
- **Functions**: the predefined ones and a fixed list (`quote`, a YAML-safe string; `toYaml`; `lower`; `join`; `default`). No function reads a file, the environment or the network, or runs a command.
- **Missing keys** stop the rendering (`missingkey=error`): an output never holds `<no value>`.
- **Paths** are literal, relative and clean: no absolute path, no `..`, nothing under `.git/` or `.takecare/`, extensions `.yaml`, `.yml` or `.md` only. Files are written through an `os.Root` opened on the repository directory, so a symbolic link cannot lead a write outside it.
- **Size**: at most 1 MiB per output and 200 outputs per run.
- **Checks before writing**: every output renders first; a `.yaml` output must parse; one under the Map directory must pass the Map's checks (§3.5); one holding a `takecare.agaetis.fr` kind must pass that kind's schema, embedded at build time. One fault stops the run, and nothing is written.

The built-in writers (§5) are the built-in set's own outputs, under the same rules.

## 5. Files it writes

One repository, three directories, every path overridable:

```text
<repository>/
  map/                        # --map-dir: the Map, spec 08 §4
    README.md
    environment/<namespace>.yaml
    team/<team>.yaml
    observability/<name>.yaml
  takecare/                   # --resources-dir: for the user's GitOps
    values.yaml               # values for the takecare chart
    platform.yaml             # TakeCarePlatform
    connectors/<name>.yaml    # TakeCareConnector: cluster, metrics, map, report, knowledge
    roles/doc.yaml            # TakeCareDoc, level Apprentice
    roles/intendant.yaml      # TakeCareIntendant, level Apprentice
  .takecare/                  # --state-dir
    answers.yaml
    review.yaml
```

- A Map served from a repository of its own works as well: `--map-dir` points at its checkout, and the Map server already reads a sub-directory of any repository (spec 08 §5).
- Map entries written by `init` are `provenance: declared`, `status: proposed`: a person validates them, as for the Intendant's (spec 08 §3).
- Roles start at Apprentice. `init` never writes a level above it.
- `.takecare/answers.yaml` holds the answers keyed by id, `unknown` included, and the version of the question set; `.takecare/review.yaml` holds, per survey, the proposal ids taken or skipped with a digest of each entry and the Map revision. Neither holds a secret value, a ConfigMap's content or a model's text. Both are meant to be committed: they are the record of what was answered and decided.
- The equipment list (spec 18) is not written by `init`. `review` writes it from the Intendant's equipment proposals (§3.4), at `base-camp/equipment.yaml` by default.

## 6. Reading the cluster

- client-go's loading rules: `--kubeconfig`, then `KUBECONFIG`, then the default file; `--context` overrides the context for the run only. The kubeconfig is never written: the loading rules' migration of old kubeconfig paths, which copies a file, is turned off.
- A read-only client: a wrapper that exposes `get` and `list` only. No other verb is reachable from the package, and a test proves it (§10). The action commands use a second client of their own, bounded in §14; the training ground talks to its own cluster only, through its own kubeconfig (§13).
- No watch, no port-forward, no exec, no proxy to a Service.

Rights the user needs, documented here and in the command's how-to; the charts ship no new RBAC for reading:

| Command | Rights |
|---|---|
| `status` | `get`, `list` on `takecareplatforms`, `takecaredocs`, `takecareintendants`, `takecarerangers`, `takecarepisteurs`, `takecareconnectors`, `takecaresurveys`, `takecareinvestigations` (`takecare.agaetis.fr`) |
| `discover` | `get`, `list` on `takecareintendants`, `takecaresurveys`, `takecareconnectors` |
| `review` | `get`, `list` on `takecareintendants`, `takecaresurveys`; `get` on `configmaps` in the operator's namespace, for the full set of the Map's and the equipment proposals |
| reading the equipment list (spec 18) | `get`, `list`, `watch` on `takecareequipmentlists` |
| `guide` | without `--url`: `get` on `takecareguides`, for the Guide's `status.rope.url` (spec 16 §6.1); `list` on `takecareplatforms` for the version skew warning only, which is skipped without it |
| `init`, `validate`, `version` | none |

Kubernetes' built-in `view` ClusterRole covers the ConfigMap read but not these kinds: the chart does not aggregate them into it. A team gives the rights with a Role or ClusterRole of its own, for example:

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

The second rule lets a reader see the equipment list (spec 18 §9): it holds no secret, and a team needs to see why a role is not equipped. `watch` is for a team's own tools, such as a GitOps view; the command itself never watches.

## 7. Git

`init` and `review` end with a local branch and a commit, unless `--no-commit` is given:

- The working tree must be clean on the paths the command writes; otherwise it stops before writing (exit 2) and names the paths.
- It creates a branch from the current `HEAD` (`takecare/init-<date>`, `takecare/review-<survey>`, or `--branch`), writes, stages only the files it wrote or deleted, and commits.
- It runs the user's own `git` executable, so that the user's identity, signing (`commit.gpgsign`, `gpg.format`, the signing key) and hooks apply as for any commit of theirs. A commit refused by a hook or a signing failure is reported with git's message, the files stay written and staged, and the exit code is 2.
- The message says what was done: `takecare: init` with the question set's version, or `takecare: review <survey>` with the accepted ids and the survey's Map revision.
- It never pushes, never adds a remote, never opens a pull request, and never reads a forge credential. It prints the next step (`git push` and opening the pull request with the user's tools).

## 8. Language, libraries, distribution

- Go, in this module: `cmd/takecare`, and packages under `internal/cli/` (commands), `internal/tui/` (screens), `internal/questionnaire/` (format, loader, sandboxed outputs), `internal/kubeview/` (the read-only client). It reuses `api/v1alpha1`, `internal/mapserver` and the embedded schemas; it does not import the controllers.
- Screens: Charm's Bubble Tea v2, Huh v2 (forms, with its accessible mode, `WithAccessible`) and Lip Gloss, all MIT. The lot that adds them justifies each in its PR (spec 04, dependencies) and adds them to `NOTICE`.
- No full-screen screen is needed to use any command: flags, an answers file and `--accessible` cover every path.
- Distribution: `go install github.com/agaetis-it/takecare-agents/cmd/takecare@<version>`, and release binaries for linux, darwin and windows on amd64 and arm64, attached to the GitHub release with their checksums and an SBOM. From 0.6.0 the checksums file, the images and the charts are signed keyless with cosign (README, install). On macOS, the documented install is the Homebrew formula of the Agaetis tap (`brew install agaetis-it/tap/takecare`), which the release workflow writes at each final release from the signed checksums file; the `darwin` archives stay attached for it. The release workflow change is its own lot (§12) and needs the product owner's go on its exact diff.

## 9. Telemetry and logs

None sent anywhere. Logs go to standard error, off by default, `--verbose` to turn them on; they never hold a secret, a ConfigMap's content beyond the proposal ids, or an answer to a `secretRef` question beyond the Secret's name.

## 10. Tests

- **Unit, table-driven**: the question file loader (valid set, unknown field, unknown kind, duplicate id, cycle in `when`, all faults reported at once); the credential-shape refusal; the answers file round trip; the template sandbox (a `call`, a missing key, an absolute path, a `..`, a path under `.git/`, a symbolic link out of the repository, an output too large: each refused, nothing written).
- **Golden files** under `testdata/`: `init --answers testdata/demo-answers.yaml` gives exactly the expected tree; the tree's Map validates; its resources pass the CRDs' schemas; its values render with `helm template` and kubeconform in the chart tests.
- **`review` writers** on a fixture Map: Add, Update and Remove; Remove drops the inbound relations; Update keeps `provenance`, `created` and `owner`; a result that does not validate writes nothing; ids decided are hidden next time, and shown again when their entry changed.
- **Read-only proof**: the read-only client has no write method (a test over its method set); an envtest runs `status`, `discover` and `review` as an impersonated user holding only the rights of §6, which proves they are enough and that no write is attempted.
- **Git**: on a temporary repository, the branch and commit are made with the configured identity; a dirty path stops the run; a refusing hook leaves the files staged and exits 2; no remote is touched.
- **Screens**: Bubble Tea models tested by messages (`Update`, `View`) without a terminal; a few flows with the experimental `teatest` package, kept few.
- **e2e (CI)**: after the existing Intendant check, `takecare status --output json` reports the Doc and the Intendant Ready, and `takecare review --accept all --no-commit --map-dir <tmp>` writes files that `takecare validate` accepts. No new cluster.

## 11. Acceptance criteria

1. `takecare init --answers testdata/demo-answers.yaml` writes the demo's tree; its Map validates, its resources pass the CRDs' schemas, its values render.
2. Interactive `init` asks only factual questions; each shows its "why" and accepts "I don't know"; none asks for a secret value, and an answer shaped like a credential is refused.
3. Extra question files load with `--questions`; an invalid file is refused with every fault at once, and nothing is asked or written; a template cannot write outside the repository directory, read a file or run a command.
4. `status` on the e2e cluster lists the platform, the Doc, the Intendant and the connectors with their conditions; exit code 0 when all are Ready, 1 otherwise.
5. `discover` shows the newest survey and prints the command that creates one; it creates nothing.
6. `review` turns the demo survey's proposals into Map files that validate, and commits them on a local branch with the user's identity and signing; it pushes nothing.
7. `validate` reports every fault of a broken fixture Map at once, with the Map server's own checks.
8. No command creates, changes or deletes a cluster object or writes the user's kubeconfig (method-set test and impersonated envtest), except the human actions of §14 and the training cluster of §13, each with its own criteria there.
9. Every command runs without a terminal from flags and files, and with `--accessible`.
10. `takecare version` prints the release version; `go install …/cmd/takecare@<version>` builds it, and the release carries the binaries, checksums and SBOM of §8.
11. `training up` on a laptop meeting the prerequisites creates its own k3d cluster, verifies every image and chart signature at the CLI's version and installs the demo, without reading or changing the user's kubeconfig; a missing prerequisite or a signature that does not verify stops it before any install.
12. Every `training` command refuses a cluster it did not create; `down` removes the cluster and the state directory, nothing else.
13. The model key is read from the environment or a settings file of §3.7 only and appears in no other file, log, argument or output (a test greps the state directory, the logs and the output for a test key).
14. `training incident`, `follow` and `verdict` play the demo's scenarios from the binary's embedded files and record the person's verdict in the training cluster.
15. `verdict` creates only its record, with the actor the API returned; `pause` and `resume` change only the `takecare.agaetis.fr/paused-until` annotation of a role, and `pause` refuses a duration over 24h, the Ranger and the Pisteur; the write client's method set holds the three operations of §14 and nothing else.
16. An impersonated envtest with only the person ClusterRoles and the policies of ADR 0023 shows each action command working, the same commands refused without them, and a patch of a role's spec refused to a holder of `takecare-pause`.
17. The settings files of §3.7: the three sources in their order, the environment first; a `.env` in the current directory not read; only `TAKECARE_` keys read, nothing expanded or run; a file holding the model key with a mode wider than `0600` refused with exit 2 and the value in no output; `--env-file` naming a missing file refused; `config view` masking every value; no value exported and no file written.
18. `takecare completion zsh|bash|fish` prints a script that names every command of the command table and every flag of each, exits 0 with no kubeconfig and no settings file, and changes when a command is added to the table; another shell exits 2 (unit tests, a golden script per shell, and each shell's syntax check when it is installed).

Criteria 19 to 37, the training ground per role and its shared guard, are in §13.6.8.

## 12. Lots and order

Four code lots and the distribution lot, in this order, then the training ground and the action commands (TR1, TR2 and H2 in 0.6.0; TR3 in 0.7.0), each one pull request up to about 1,500 lines of code, excluding tests and generated files (`AGENTS.md`). Estimates are code / tests.

| Lot | Content | Estimate | Criteria |
|---|---|---|---|
| **T0** | `cmd/takecare`, the read-only client, `status`, `version`; the rights of §6 in a how-to | ~350 / ~300 | 4, 8 (status), 9 (status, version) |
| **T2** | `review` and `validate`; the Git step of §7; `docs/how-to/review-proposals.md` rewritten on `takecare review`, with the `kubectl` form kept as a fallback | ~400 / ~400 | 6, 7, 8 (review), 9 |
| **T1** | `init`: question file format and loader, the built-in set, the sandboxed outputs, the skeleton writers; the Charm dependencies | ~550 / ~500 | 1, 2, 3, 9 |
| **T3** | `discover` | ~100 / ~80 | 5, 8 (discover) |
| **Distribution** | the release workflow builds and attaches the binaries, checksums and SBOM; a Makefile target; the install docs. Needs the product owner's go on the exact workflow diff, asked at this lot | ~60 lines of workflow, ~40 of docs | 10 |
| **TR1** | `takecare training up`, `down` and `reset` (§13.2), the prerequisite checks, the signature check, the training cluster's own kubeconfig | ~600 / ~500 | 11, 12, 13 |
| **TR2** | `takecare training incident`, `follow` and `verdict` (§13.3) | ~500 / ~450 | 14 |
| **H2** | `takecare verdict`, `pause` and `resume` (§14), after the verdict kind and the policies of ADR 0023 (lot H1) | ~400 / ~450 | 15, 16 |
| **TR3** | 0.7.0: `takecare training bench`, a scenario directory, a real cluster as training ground (§13.5) | ~650 / ~600 | later |
| **TR4a** | 0.10.0: the shared guard (§13.6.1) under every `training` command, old and new, with `up`'s and `down`'s states, its local Docker endpoint, the recorded CA digest, the load balancer's token and the `helm` and `k3d` runners, and its table test; `follow` and `verdict` on to the Kiné's review; `training maintenance`; `training survey` (§13.6.2 to §13.6.4) | ~950 / ~1,150 | 19 to 27, 40 |
| **TR4b** | 0.10.0: `training ranger`; the demo's Pisteur and `training pisteur`, the plant's bounded life (§13.6.5); the source scan of criterion 31 | ~700 / ~800 | 28 to 31, 40, 41 |
| **TR4c** | 0.10.0, once ADR 0042 is accepted: `training guide`, its issuer bound to the recorded CA, its bounded session key and advisory lock, its read connectors (§13.6.6); the issuer's rows of the source scan | ~900 / ~1,050 | 32 to 40 |

T2 comes before T1 because `review` replaces the most used hand procedure. The screens of T0 and T2 are plain text output and Huh forms; Bubble Tea's full-screen views come with T1, when there is a flow long enough to need them.

## 13. The training ground: `takecare training`

A person learns TakeCare on a cluster of their own, on their laptop, before it meets a real ground: the demo of spec 03, installed from the released images and charts, driven from the command instead of the repository's `make demo-*` targets and `hack/demo.sh`. Spec 06 §11 calls it the training ground; spec 14 gives it its scenarios.

### 13.1 What it may write, and where

- **Only into the k3d cluster it created, which runs the demo.** `training up` creates a k3d cluster named `takecare-training` (`--name` to change it), and records it in its state directory (`$XDG_STATE_HOME/takecare/training/<name>/`, the user's state directory on macOS and Windows). Every `training` command passes the shared guard of §13.6.1 before it sends any request or runs any `docker`, `k3d` or `helm` call: a local Docker endpoint, the record, the owner token on each node and on the load balancer, an API server on this machine that presents the recorded cluster CA, and the cluster's `TakeCareDemo`. A command that fails it stops with exit 2, having done nothing.
- **With its own kubeconfig.** It writes the cluster's kubeconfig into its state directory (`k3d kubeconfig write`), and uses that file only, for itself and for Helm. It never reads the user's kubeconfig for a training command, never merges into it, and never changes its current context (`--kubeconfig-update-default=false --kubeconfig-switch-context=false`, as `hack/demo.sh` does). `--kubeconfig` and `--context` are refused on `training` commands.
- **Only what the table below lists.** Each write goes through a client whose transport lets through exactly the requests of its rows (method, path and content type) and refuses any other before it leaves the process, as `training up`'s and `training verdict`'s clients do since TR1 and TR2; a test per client lists the requests it lets through, and fails on one the table does not name. These writes are the training ground's own: they are not the write client of §14, whose three operations do not change, and they never reach another cluster. A person's verdict keeps ADR 0023's form: a `TakeCareVerdict` whose actor is the API's answer to a `SelfSubjectReview`, with the identity of the training kubeconfig.
- **No Docker object** but those k3d makes for its cluster, and **no file** outside the state directory.

The full list of writes, by command. "Demo namespace" is `takecare-system`, the demo's release namespace; "app namespace" is the demo's application namespace (`TakeCareDemo.spec.appNamespace`, `demo-apps` by default). Nothing else is written, by any `training` command, in any cluster.

| Command | Into the training cluster | On the machine |
|---|---|---|
| `up` | the k3d cluster itself (k3d, its nodes and its load balancer labelled with the record's owner token, its API server published on `127.0.0.1` only); the demo namespace; the Secret `takecare-model` (the model key); the fake forge's Secrets `takecare-fake-forge-tls`, `takecare-fake-forge-tokens` and the ConfigMap `takecare-demo-ca`; the Helm releases `takecare-crds` and `takecare` (Helm, the training kubeconfig); the objects of `demo/manifests`: the `TakeCareDemo`, the Doc, the Intendant, the Kiné and, from TR4b, the `TakeCarePisteur` `main` (server-side apply) | the state directory: `record.json` (with the cluster CA's digest, §13.6.1), `kubeconfig` (mode `0600`), the pulled charts, Helm's and cosign's caches, the lock file `guide.lock` it holds for its run, and the `run-<random>/` directories of §13.6.1 (Helm's kubeconfig copies, each removed after its call) |
| `reset` | the `TakeCareDemo`'s reset annotation (merge patch); from TR4b, the deletion of the planted flaw's objects, by their label (§13.6.5) | nothing |
| `incident` | the `TakeCareDemo`'s `spec.scenario` and its incident annotation (merge patch) | nothing |
| `follow` | nothing | nothing |
| `verdict` | a `TakeCareVerdict` on the investigation and, from TR4a, one on the Kiné's review (with a `SelfSubjectReview`, which the API does not store) | nothing |
| `maintenance` (TR4a) | one `TakeCareMaintenance` for the demo Mécano, `OnDemand`; a `TakeCareVerdict` on its plan (with a `SelfSubjectReview`) | nothing |
| `survey` (TR4a) | with `--new` only, one `TakeCareSurvey` for the demo Intendant, `OnDemand` | nothing |
| `ranger` (TR4b) | nothing | nothing |
| `pisteur` (TR4b) | with `--plant`, the planted flaw's objects in the app namespace (§13.6.5); with `--heal`, their deletion by their label | nothing |
| `guide` (TR4c) | the Helm release `takecare` upgraded with the Rope's values of §13.6.6; in the demo namespace, the Secrets `takecare-training-rope-tls` and `takecare-training-issuer-tls`, the ConfigMaps `takecare-training-issuer-jwks` (the session's JWKS, discovery document and signed statement) and `takecare-training-issuer-ca`, the Deployment, Service and NetworkPolicy `takecare-training-issuer`, the `TakeCareGuide` `training`; the cluster-scoped `TakeCareApprovedList` `main`; the issuer's objects, the Rope's TLS Secret `takecare-training-rope-tls` and the approved list replaced at every session; a port-forward to the Rope Gateway's pod, held for the session | the session's lock file `guide.lock`, held under an OS advisory lock for the session (the process's id, its start time and the session's id, for information only, no key); the session's signing key and the keys of the issuer's and the Rope's training CAs are never written |
| `down` | the k3d cluster, deleted (k3d) | the state directory, deleted |

The `TakeCareConversation` records, the reviews, surveys' ConfigMaps and every other object the roles produce are the operator's writes, as in any install, never the command's.

### 13.2 `training up`, `down`, `reset` (TR1)

- **Prerequisites**, checked first, right after the guard's check 0 (a local Docker endpoint, §13.6.1), each missing one named with its install page, the run stopping with exit 2: Docker running with at least 6 GiB of memory (`AGENTS.md`, Docker memory); `k3d` and `helm` (Helm 4) binaries in `PATH`, at least the versions pinned in `hack/versions.env` at the CLI's release, a lower one refused; `cosign` v3 for the signature check (§13.4). **The `helm` binary is a prerequisite**: the command does not embed Helm's Go SDK, which would add a large dependency tree and a second Helm to keep in step with the charts' tests.
- **`up`**: creates the cluster (`rancher/k3s` at the pinned image), checks the signatures (§13.4), installs the `takecare-crds` and `takecare` charts from `oci://ghcr.io/agaetis-it/charts` **at the CLI's own version**, with the demo profile and the images of that version by digest, waits for `SceneryReady`, and prints what to do next. Run again, it reports what is in place and changes nothing that is current.
- **`reset`**: the demo's reset (spec 03): workloads healthy, the investigations of the demo's namespace deleted.
- **`down`**: deletes the cluster and the state directory, after showing their names; `--yes` without a terminal.
- **The model key** is the setting `TAKECARE_MODEL_API_KEY` (§3.7): from the environment, else from the settings file `--env-file` or `TAKECARE_ENV_FILE` names, else from the user's settings file, which must then have mode `0600` or narrower; never a flag, a prompt, an answers file or a `.env` in the current directory. It is passed to the training cluster's Secret in the request body, never written to disk, a log, a process argument or the screen; a missing key stops `up` with exit 2, naming the variable, not its value.
- A dev build (no release version) has no signed images to install: `up` says so and stops with exit 2. Developers keep `make demo-up`.

### 13.3 `training incident`, `follow`, `verdict` (TR2)

- **`incident [--scenario <id>]`**: switches the demo's scenario when asked (the values of `TakeCareDemo.spec.scenario`, spec 14 §3.1), starts its incident as `make demo-incident` does, and prints the expected alert window.
- **`follow`**: shows, as they happen, the alert, the investigation's phase, the Doc's diagnosis and its publication (the fake Slack's log in the demo), with the Doc's nickname when it has one; read-only, through the training kubeconfig; it ends when the investigation ends or on `Ctrl-C`.
- **`verdict`**: scores the diagnosis against the scenario's file (spec 14 §4, the lines `make demo-verdict` prints), then asks the person for their own verdict and records it as a `TakeCareVerdict` (§14) in the training cluster. The scenario files ship embedded in the binary, at its version.

### 13.4 Signatures

Before installing, `up` checks with `cosign verify` (cosign v3) each image digest and each chart's OCI digest it is about to install, keyless, against the release workflow's identity at exactly the CLI's tag (`https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/v<version>`) and GitHub's OIDC issuer, as the README's install section documents. One signature that does not verify, or a check that verified nothing, stops the run with exit 2, and nothing is installed. The images are then installed by digest, never by tag.

### 13.5 Later (TR3, 0.7.0)

- `training bench`: N passes of a scenario, scored by the scenario's player (spec 14), with the bench's report; it spends the model key, so it asks before it starts.
- A scenario directory (`--scenarios <dir>`) for scenarios kept outside the binary, reserved ones included (spec 14 §3.11).
- A real cluster as training ground, given by the person, with its own rules on what may be written there: decided with TR3, not now.

### 13.6 The training ground per role (TR4, 0.10.0)

The training ground plays every role of the demo, not only the Doc: the Kiné's review of the investigation, the Mécano's maintenance, the Intendant's survey, the Ranger's Markers, the Pisteur's findings and the Guide's conversation. Each command acts on the demo training cluster the command created itself, and nowhere else (§13.6.1). The Coach's `training peak` comes later, after its lot CO3 (spec 19 §13).

#### 13.6.1 The shared guard

One function, the guard, runs before any request and any `docker`, `k3d` or `helm` call of every `training` command, old and new. It checks, in this order:

0. **A local Docker endpoint**: before any `docker`, `k3d` or `helm` call, of every command, `up` and `down` included, the guard resolves the Docker endpoint the person's environment selects, as the Docker CLI does: `DOCKER_HOST` when set, else the context `DOCKER_CONTEXT` names, else the current context of the person's Docker configuration, read with `docker context inspect`. It accepts only a local unix socket (`unix://` and an absolute path) or a Windows named pipe (`npipe://` and a local pipe), and refuses any other (`tcp://`, `ssh://`, a remote pipe, an endpoint it cannot resolve), naming the endpoint and where it came from. Every later `docker` and `k3d` call of the command, the guard's own included, gets that resolved endpoint explicitly (`docker --host <endpoint>`, and `DOCKER_HOST=<endpoint>` with `DOCKER_CONTEXT` removed from the environment of `k3d`), so that a context changed during the run is never followed. The published ports that check 3 reads are then this machine's.
   - **The limit.** Check 0 reads the endpoint's form, not where it leads: a local unix socket that forwards to another machine (a tunnel, or a virtual machine whose ports are not forwarded back to this one) is accepted. Check 3 still stops every request there: the cluster's API server is then published on the other machine's loopback, and on this machine's `127.0.0.1:<port>` nothing presents the recorded CA. When check 3 fails right after `up` created the cluster (the table's first row), `up` deletes that cluster (`k3d cluster delete`, on the same endpoint, check 2 having passed on it) and its record, then stops with exit 2 naming check 3, so that nothing it made is left on the other machine.
1. **The record**: the state directory holds `record.json` for the cluster's name, with its owner token and the SHA-256 digest of the cluster's CA certificate. Without it, nothing was created by the command under that name.
2. **The owner token**: the k3d cluster of that name has at least one server or agent node, and each of them carries the label `takecare.agaetis.fr/training` equal to the record's token, and exactly one container carries the labels `k3d.cluster=<name>` and `k3d.role=loadbalancer`, which carries that label and token too (`docker ps --all`, stopped containers included, nothing sent to the API). `up` labels the load balancer with its own `--runtime-label <label>=<token>@loadbalancer` flag: k3d v5.9.0's node filter accepts the `loadbalancer` group, and ends a filter list at it (`pkg/util/filter.go`), so it cannot share the flag of the server and agent nodes. A second container carrying the load balancer's two labels, or one without the token, is refused, naming them.
   - **A cluster created before TR4a, for `down` only.** Its load balancer was made without that flag and carries no owner token. For a record without a CA digest, and for `down` only, check 2 does not require the record's token on the load balancer. It still requires every server and agent node carrying the record's token, exactly one container carrying the load balancer's two k3d labels, and no other owner token on that load balancer. Every other command refuses such a record at check 1, and with a record that has a CA digest the load balancer must carry its token, as above.
3. **An API server on this machine, on this cluster's address and port, presenting this cluster's CA**: the training kubeconfig, the state directory's file and no other, names an API server whose host and port are those Docker publishes for this cluster's k3d load balancer (its published binding for `6443/tcp`, read in the same `docker ps --all` as check 2).
   - **The address.** `up` creates the cluster with `--api-port 127.0.0.1:<port>` (a free port it picks), so that the API server is not published on the network: the published host address must be `127.0.0.1`, and the kubeconfig's host must be that address and that port. The unspecified address (`0.0.0.0`, `::`), another loopback address and `host.docker.internal` are refused. A cluster created before TR4a (published on every interface) has a record without a CA digest, refused at check 1 above, so no cluster the guard accepts is published elsewhere. A loopback address forwarded to another cluster, on another port, is refused, and so is a listener on another loopback address with the published port.
   - **One entry of each.** The training kubeconfig holds exactly one cluster, one user and one context, its current context names that context, and that context names that cluster and that user; check 3 reads the cluster entry the current context selects. A file with no cluster, user or context, or more than one of any of them, or whose current context is empty or names another, is refused.
   - **The certificate.** The kubeconfig's cluster entry carries `certificate-authority-data` whose certificate has the record's CA digest; it holds no `insecure-skip-tls-verify`, no `proxy-url`, no `tls-server-name` and no `certificate-authority` file path, and its user holds no `exec` and no `auth-provider`, only the client certificate and key k3d writes. The clients the guard opens verify the server's certificate against that CA, so a server on the right address and port that does not hold this cluster's CA key fails the handshake before any request.
   - **Stopped.** A node or the load balancer not running (a stopped cluster, after a Docker restart for instance) publishes nothing: refused, naming the stopped containers, with the advice `takecare training up`, which starts the cluster (table below).
4. **The demo**: the cluster's `TakeCareDemo` `demo` exists in the demo namespace. This read, a `GET` through a client fenced like the others, is the only request the guard sends, and it is sent only once checks 0 to 3 pass.

A check that fails stops the command with exit 2, naming the check and what it found, before any other request, any `helm` or `k3d` call, any port-forward and any write, the `k3d` calls of `up` and `down` the table below names excepted. Checks 0 to 3 send nothing to the cluster; check 0 runs before any of them, waivers included.

- **The record's CA digest.** `up` records the SHA-256 of the cluster CA's certificate, read from the `certificate-authority-data` of the kubeconfig `k3d kubeconfig write` gives right after `k3d cluster create`, before its first request to the API. A record made by an earlier version has no digest: `up` refuses it with exit 2, and every other command but `down` refuses at check 1, each with the advice `takecare training down`, then `up`; `down` removes such a cluster (table below). It never takes a digest from a cluster already running: nothing would prove it the one the command created.
- **The clients and the runners come from the guard.** The training clients (the ground's, the view's, the verdict writer's, the issuer's writer and the port-forward of §13.6.6) and the runners of `helm` and of `k3d` after check 2 are opened only from the value the guard returns when it passes; no other constructor reaches the training kubeconfig or runs those binaries. That value holds the checked kubeconfig in memory: each `helm` call gets a private copy of it, written with mode `0600` into a directory of the run inside the state directory (`run-<random>/`, mode `0700`) and removed after the call, never the state directory's file re-read after the check. A command therefore cannot reach the cluster, or have a binary reach it, without the guard.
  - **The runners' environment** is built from an allow-list, never the person's environment passed through: `PATH`, `HOME`, the temporary directory variables (`TMPDIR`; `TEMP`, `TMP`), the locale (`LANG`, `LC_*`), the proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY`, in either case, for pulling the charts and images; Go's HTTP clients never send a loopback address through a proxy), and on Windows `SystemRoot`, `USERPROFILE`, `APPDATA` and `LOCALAPPDATA`. To it the runner adds `DOCKER_HOST=<the endpoint check 0 resolved>` for `k3d`, and `KUBECONFIG=<the run's copy>` for `helm`, which also gets `--kubeconfig` with that copy. Nothing else reaches them: no `KUBECONFIG` of the person's, no `HELM_KUBE*`, `HELM_NAMESPACE` or `HELM_DRIVER*`, no `DOCKER_CONTEXT`, `DOCKER_CONFIG` or other `DOCKER_*`. A unit test runs each runner on a fake binary that records its environment, with each of these variables set in the command's own, and finds only the allow-list and the added values.
  - **A killed run's copy.** Each `run-<random>/` directory holds a lock file the process that made it locks, as the session lock below is locked, for as long as it runs. The guard's next pass, of any command, removes every `run-*` directory whose lock is free, so that a copy a killed run left does not stay, and a running command's copy is never removed.
  - **On Windows**, where these modes do not apply, the state directory, the run directories and every file the command writes there get an access control list granting the current user only, with inheritance from the parent removed: the equivalent of `0700` and `0600`. A unit test reads them back; its Windows rows run on Windows only (CI has no Windows runner), and the pull request says where they ran.
- **`up` and `down`, state by state.** They are the only commands that run on a cluster that is missing, half made or not yet running the demo, so each state has its row; every other command runs the five checks (0 to 4), whatever the state. Both take the session lock of §13.6.6 (`guide.lock`), exclusive and without waiting, before their first `k3d` or `helm` call (`up` creating the state directory first when there is none), hold it for their whole run, and read the record again once they hold it; a lock held by another process stops them with exit 2, naming the process the file names (the table's last row), so that two `up`, an `up` and a `down`, or either and a `guide` session never run at once.

  | Command | State | What it does |
  |---|---|---|
  | `up` | no record, no k3d cluster of that name | creates both (§13.2), the cluster's nodes and its load balancer labelled with the new record's token, its API server published on `127.0.0.1`: the guard's beginning, not a way around it. It then writes the kubeconfig (`k3d kubeconfig write`), records the CA digest from it, and runs checks 2 and 3 before its first request; check 4 is waived, since `demoInstalled` is absent. When check 3 fails there, it deletes the cluster it has just created and the record, then stops with exit 2 (check 0's limit) |
  | `up` | no record, a k3d cluster of that name | refuses, as today: nothing proves the cluster the command's own |
  | `up` | a record without a CA digest (made by an earlier version) | refuses with exit 2 and calls no `k3d`, with the advice `takecare training down`, then `up` (the line above the table) |
  | `up` | a record, no node of that cluster, and no other container carrying `k3d.cluster=<name>` | creates the cluster again (§13.2), its nodes and load balancer labelled with the record's token, replaces the record's CA digest with the new cluster's, read as in the first row, and clears `demoInstalled`; then as the first row |
  | `up` | a record, no node of that cluster, a container still carrying `k3d.cluster=<name>` (a leftover load balancer or tools container) | refuses with exit 2, naming the leftover container, which it leaves, and calls no `k3d`: `k3d cluster create` would fail on the name, and nothing proves the container the command's own |
  | `up` | a record, every node carrying the record's token, a node or the load balancer not running (a stopped cluster) | after check 2, starts the cluster (`k3d cluster start <name>`); then as the next row |
  | `up` | a record, every node carrying the record's token, all running | after check 2, rewrites the kubeconfig from k3d (`k3d kubeconfig write`; with the start of the row above, the only `k3d` calls before checks 3 and 4), then runs check 3, then check 4 unless the record has no `demoInstalled` (a field set at the end of the first `up` that reached `SceneryReady`), so that an interrupted first `up` can finish |
  | `up` | a record, a node without the record's token or with another | refuses (check 2), and calls no `k3d` |
  | `down` | no record | refuses (check 1), and deletes nothing |
  | `down` | a record, no node of that cluster | deletes the state directory only, and names any container still carrying `k3d.cluster=<name>` (a load balancer, a tools container), which it leaves: nothing proves it the command's own |
  | `down` | a record, every node carrying the record's token, running or stopped | deletes the cluster through `k3d`, then the state directory; no request to the API, so that a broken cluster of its own can still be removed |
  | `down` | a record, a node without the record's token or with another | refuses (check 2), and deletes nothing |
  | `down` | a record without a CA digest (made by an earlier version), every node carrying the record's token, exactly one container carrying the load balancer's two k3d labels, with no owner token or with the record's | deletes the cluster through `k3d`, then the state directory, as the row above (check 2's case for a cluster created before TR4a) |
  | `down` | a record without a CA digest, a load balancer carrying another owner token, or two containers carrying its labels | refuses (check 2), and deletes nothing |
  | `up`, `down` | the session lock held by another process (a `training guide` session, §13.6.6, or another `up` or `down`) | refuses with exit 2, naming the process the lock file names, and calls no `k3d` or `helm`: a session's Rope and issuer are not upgraded or deleted under it, and two runs never change one cluster at once |

  Check 0 runs first in every row, the refusals included: none of these rows calls `docker` or `k3d` on an endpoint check 0 has not accepted. `down` with a record without a CA digest deletes the cluster as the row "every node carrying the record's token" says, so that an earlier version's cluster can be removed, with check 2 not requiring the record's token on the load balancer, which such a cluster's load balancer never received, but still requiring the token on every node, exactly one load balancer and no other owner token on it (check 2); it is the only command that accepts such a record. With a record that has a CA digest, the same load balancer without the token is refused.
- **`--kubeconfig` and `--context`** stay refused on every `training` command, and the user's kubeconfig is never read.
- **The table test.** A test in `internal/cli` lists every `training` subcommand of the command table. For each, it runs the command against a ground where each of the five checks fails in turn, check 0 included, and asserts exit 2, the check named, no request, no binary run but the guard's `docker context inspect` and `docker ps --all` and `up`'s read-only prerequisite and signature checks (§13.2, §13.4), none of them before check 0 has passed but `docker context inspect`, no file written outside the state directory and nothing written inside it; it fails when a subcommand of the table has no row, or when a subcommand reaches a training client without the guard. Each row of the `up` and `down` table above is a row of the test, with its reason, and these are the only waivers.

#### 13.6.2 `training follow` and `training verdict`: on to the Kiné's review (TR4a)

Every view of §13.6.2 to §13.6.6 prints what it reads from the cluster, a model or a role's output (a review's problem and actions, a plan and its steps, a survey's proposals and their evidence, a Marker's reason, a finding's evidence and remedy, a blind spot, a Guide's answer) through the printable filter of §3 (`kubeview.Printable`), as `follow` and `verdict` do since TR2; a unit test per view feeds a bidirectional override and an escape sequence and finds neither in the output.

- **`follow`**, once the investigation has ended and is published, goes on to the Kiné's review of it, the newest `TakeCareReview` whose `spec.investigations` names it: it shows the review's phase, its problem and its actions (each with its id), as `make demo-verdict` prints them. It waits for the review at most 10 minutes after the investigation's end (the demo Kiné's grace is 2 minutes, then its run), says when none came, and says why none will come: a Kiné suspended, an investigation not `Completed` (the Kiné reviews only those). `--no-review` stops at the publication, as before. `Ctrl-C` stops following, nothing written.
- **`verdict`**, after the person's verdict on the diagnosis, shows the review when it has ended and asks for a verdict on the review (`right`, `partly`, `wrong`), then on each of its actions by id (or skip), and records one `TakeCareVerdict` on the review, with an item per action judged (ADR 0023, at most 20). Without a terminal, `--review-value <value>`, `--item <id>=<value>` (repeated) and `--review-note <text>` give it; without `--review-value`, no verdict on the review is recorded and the command says so. A review still running is said, and nothing is recorded on it: `training verdict --review` judges the review alone later, without the diagnosis again. The notes are checked for credential shapes as `verdict`'s note is (§14).
- The review is not scored: the scenario files score the diagnosis and the maintenance only (spec 14).

#### 13.6.3 `training maintenance` (TR4a)

`takecare training maintenance [--value <value>] [--item <id>=<value> ...] [--note <text>] [--yes]`:

1. It says that the maintenance spends the model key (a run of the demo Mécano at its level, through the training cluster's gateway), and asks before it starts; `--yes` without a terminal.
2. It creates one `TakeCareMaintenance` for the demo Mécano, `trigger: OnDemand`, as `make demo-maintenance` does, and follows it: its phase, then its findings, its plan and its steps, its pull requests on the fake forge, its blind spots and its publication. It waits at most the time `make demo-maintenance` waits, and `Ctrl-C` stops following without deleting the record.
3. It scores the maintenance against the scenario `removed-api-upgrade` (spec 14), embedded in the binary, as `make demo-verdict` prints it.
4. It asks the person's verdict on the plan, then on each step by id (or skip), and records one `TakeCareVerdict` on the maintenance with an item per step judged. Without a terminal, `--value` and `--item` give it, and `--value` is required with `--yes`: without either, the command stops with exit 2 before it creates anything, so that no run is spent without its verdict.

A maintenance already running for the demo Mécano is followed rather than a second one created.

#### 13.6.4 `training survey` (TR4a)

`takecare training survey [--new] [--yes]` shows the demo Intendant's newest survey: its phase, trigger, age, its proposals counted by action and source, then each proposal (id, action, key, source, evidence) and the equipment proposals (spec 18 §6), read from the survey's status and from the ConfigMaps its status names, as `review` reads them (§3.4). It ends with the line that, on a real install, `takecare review` turns proposals into Map files and a local commit for a pull request. No verdict is asked: ADR 0023 gives the Intendant none. It needs no Map checkout and writes no file: turning proposals into Map files stays `takecare review`'s, on a working copy. With `--new`, it first asks for a new survey, `trigger: OnDemand`, which spends the model key for its agent pass: it asks before it starts (`--yes` without a terminal), then waits for its end and shows it. A survey already in flight is followed rather than a second one created. While a planted flaw of §13.6.5 is present in the app namespace (an object carrying the plant label), `survey` first prints a warning line: the survey may read the planted objects, and a proposal that names one comes from the exercise, not from the demo.

#### 13.6.5 `training ranger` and `training pisteur` (TR4b)

- **`training ranger`**, read-only: the Ranger's level, its Markers as its status lists them (enforced or not, with the reason), its caps and its masking and filtering patterns by name (never a pattern's content beyond its name), then what it masked, refused or limited since the incident started (since the `TakeCareDemo` was created when no incident ran): the three counts of `takecare_ranger_alerts_total` (`masked`, `rejected`, `rate-limited`), read from the demo's Prometheus as the difference between now and then, a series that did not exist then counting from zero. Zero is a result and is printed; a Prometheus that cannot be read is said, never printed as zero. The view reads it through the API server's service proxy, with one `GET` on the demo Prometheus's query path, the only proxy path its fence lets through. The demo's Doc often has nothing to mask: a count of zero for each kind is an accepted outcome of this lot.
- **The demo's Pisteur.** `demo/manifests/pisteur.yaml` holds the `TakeCarePisteur` `main` of both demos, applied by `make demo-up` and by `training up` with the other manifests: `Apprentice`, `scope.namespaces` the app namespace, `connectors.cluster` the demo's `kubernetes` connector, `connectors.map` the demo's Map, and a schedule every five minutes (it calls no model; the app namespace is read through the connector, so only a scheduled sweep sees a change there). It is read-only, as in spec 17, and adds no right. The blind spots the demo's connector gives (its `readRBAC` is off, its `extraResources` list no kagent kind) are expected and said.
- **`training pisteur`**, without a flag, read-only: the last sweep's time and outcome, the open findings by severity, then each finding (check, severity, object, evidence keys, remedy), and the blind spots with their reasons.
- **`training pisteur --plant <check>`** creates, behind the guard, a flaw for the Pisteur to find, in the app namespace only, then waits for the next sweep (at most 10 minutes) and shows the findings it expected and those it got. The plantable checks and their objects are fixed in the command's code, never read from a file, a value or a scenario:
  - `MCP-01`: a Service carrying the label `takecare.agaetis.fr/mcp-server: "true"` and a Pod it selects, with no ingress NetworkPolicy (it gives `MCP-03` too, said as expected);
  - `MCP-03`: such a Service alone, which no `TakeCareConnector` names;
  - `SUP-01`: a Pod of that Service whose image is named by tag, and a NetworkPolicy that admits only the gateway's and the operator's pods (it gives `MCP-03` too, said as expected).

  Every planted Service and NetworkPolicy selects only the planted Pods, by the label `takecare.agaetis.fr/training-plant`, so that it never touches the demo's workloads or, if copied, a real one.

  TR4b confirms each row on the demo before it ships, as the Pisteur's bench fixtures were confirmed (spec 17 §17, lot PT3). Every Pod it plants is never scheduled (a node selector no node carries) and names an image under the reserved `.invalid` domain, as the Pisteur's bench fixtures do: nothing runs and nothing is pulled. Its Pods stay `Pending`: a pod-readiness alert may fire on them, in the demo as on any cluster where they are copied, and the demo Intendant's survey may read them while they are present (§13.6.4). Nothing it plants grants a right, holds a Secret or a credential, or opens a path to anything: no RBAC object, no Secret, no Ingress, no Gateway route. Each planted object carries the label `takecare.agaetis.fr/training-plant: <check>`. One check is planted at a time; a second `--plant` replaces the first.
- **A bounded life.** Once `--plant` has shown the findings, it asks whether to heal now (the default with a terminal; `--keep` leaves the plant, and `--yes` without a terminal heals). While a plant is present, every other `training` command that passed check 4, `down` excepted, ends with a reminder line naming the planted check, its age and `takecare training pisteur --heal`.
- **`--heal`** deletes the objects carrying that label in the app namespace, and nothing else, then waits for the sweep that resolves the findings; `reset` heals too, and `down` removes them with the cluster.
- **Never in a real install.** The planted flaw exists only through `training pisteur --plant`, behind the guard: no chart file, value, template, scenario file, manifest of `demo/manifests` or operator path can create it, and no package of the operator or of an in-cluster image imports the code that builds it or holds its label. Copied by hand, its objects grant nothing: nothing runs, nothing is pulled, and no right, Secret or route comes with them; their `Pending` Pods may raise a readiness alert there, as said above. ADR 0042 states the boundary and its proofs (criterion 31).

#### 13.6.6 `training guide` (TR4c, once ADR 0042 is accepted)

`takecare training guide [--ask <question>] [--continue <conversation>] [--yes]` holds a conversation with a Guide of the training cluster, as `takecare guide` does with a real one (spec 16 §6), with the same screens, exit codes and `--output json` for one question. The Guide is opt-in: nothing of it runs until the first `training guide`, which keeps the demo's memory as it is for those who never use it.

Each run of `training guide` is one **session**, from its start to its end, normal or by `Ctrl-C`; `--ask` and `--continue` each make a session of their own.

- **The names.** The training issuer is the mode `training-issuer` of the `demo-app` image (`MODE=training-issuer`). Its objects, all in the demo namespace: the Deployment, Service and NetworkPolicy `takecare-training-issuer`, the Secret `takecare-training-issuer-tls` (its TLS serving key), the ConfigMap `takecare-training-issuer-jwks` (the session's JWKS, discovery document and signed statement) and the ConfigMap `takecare-training-issuer-ca` (the CA's certificate). Its issuer URL, the tokens' `iss`, is `https://takecare-training-issuer.takecare-system.svc`, and its JWKS URL `https://takecare-training-issuer.takecare-system.svc/jwks/<session>.json`. The Rope's TLS Secret is `takecare-training-rope-tls`.
- **On demand, in the training cluster only**, its first run sets up:
  - the Rope: the `takecare` release upgraded, with the values `training up` gives plus `rope.enabled=true`, `rope.host=rope.<name>.training.invalid`, `rope.tls.secretName=takecare-training-rope-tls`, and `rope.service.type=ClusterIP`; the record notes it, so that a later `up` keeps these values. These are the chart's ordinary Rope values: nothing in them names the issuer;
  - the `TakeCareGuide` `training` at `Practitioner`, whose `people` names the caller below and whose ground is the app namespace, with the demo's read connectors only, by name: `knowledge` the corpus connectors `corpus-runbooks` and `corpus-incidents`, `cluster` `kubernetes`, `map` `map`, and `history` `history`. It names no `code-propose`, `report` or other connector. TR4c asserts, on the Guide's rendered agent and on its routes' allow-lists in the training cluster, that every tool is of class `read`, as spec 16 gives a Guide at every level.
- **At each session's start**, after the guard:
  - **one session at a time**: it opens `guide.lock` in the state directory and takes an exclusive OS advisory lock on it without waiting (`flock` on Linux and macOS; on Windows, `LockFileEx` on a byte range past the file's content, so that the content, which a locked range makes unreadable to other processes, stays readable for their message), held for the whole session and released by the kernel when the process ends, however it ends. The file holds the process's id, its start time and the session's id, for the message only, and no key; the lock, not the file's presence or its process id, decides. A lock held by another process stops the new session with exit 2, naming the process the file names; any other lock error (a file system without advisory locks, for instance) stops it with exit 2 too, naming the error, and never counts as a free lock. A file left by an ended session holds no lock and is simply taken over, and what that session left in the cluster is replaced below. Once it holds the lock, the session checks that the path still refers to the file it locked (same device and inode on Linux and macOS, same file identifier on Windows), and stops with exit 2 otherwise. Only `down` unlinks the file, while it holds the lock, with the state directory; so two takeovers of one file cannot both succeed, and a process that locked a file `down` has just unlinked finds the path changed and stops;
  - **the commands meanwhile**: `up` and `down` hold the same lock for their whole run and refuse while another process holds it (§13.6.1's table), so a session cannot start during either; `reset`, `incident`, `follow`, `verdict` and the other views run, since they touch neither the Rope, the issuer nor the approved list; a second `guide` is refused as above;
  - **the key**: one RSA key for this session, made in the command's memory and held there only: never written to disk, never sent to the cluster, never printed, never in a process argument or an environment variable. The session's id is 128 random bits;
  - **the statement**: it signs with the session key a compact JWS holding the record's CA digest (§13.6.1), the one `up` took when it created the cluster, and the session's id. It never takes the digest from the cluster: it reads the training cluster's `kube-root-ca.crt` ConfigMap in the demo namespace (a `GET`, through the issuer writer's fence) only to compare the SHA-256 digest of its `ca.crt` with the record's, and stops with exit 2, naming both digests and signing nothing, when they differ (k3s's controller manager publishes its server CA as the root CA, the certificate k3d writes into the kubeconfig: TR4c confirms it on the pinned k3s, open question 9). The issuer's binding therefore does not rest on the guard alone: a server that passed the guard by mistake would still be refused here, and an issuer started there would still exit (decision 4 of ADR 0042);
  - **the issuer**: it replaces the JWKS ConfigMap with the session key's public half, the discovery document and the statement, makes a new CA and serving certificate (the CA's own key never written), and rolls the issuer's Deployment to this session (a pod template annotation holding the session's id). The issuer's pod mounts the JWKS and CA ConfigMaps, its TLS Secret and its own namespace's `kube-root-ca.crt` as volumes, mounts no ServiceAccount token, and has no right. At start, it checks the statement's signature against the key it serves, the statement's session against the JWKS path it serves, and the digest against the mounted `ca.crt`, and exits without serving on a missing statement, a bad signature, another session or a different digest; it exits too when one of its files changes. It then serves the JWKS at the session's path and the discovery document over HTTPS, and nothing else: it holds no private half of a JWKS key and has no token endpoint, so it can sign nothing;
  - **the Rope's certificate**: it makes the Rope's training CA for this session, in memory, and with it a serving certificate for `rope.<name>.training.invalid`, valid 24 hours, then replaces the Secret `takecare-training-rope-tls` with that certificate and its key. The CA's own key is never written and is dropped once the certificate is signed; the CA's certificate stays in the command's memory for the session, to verify the Rope (the path below), and is written nowhere. No Rope CA survives a session, as no issuer CA does;
  - **the approved list**: the `TakeCareApprovedList` `main`, with one issuer (the issuer URL, the session's JWKS URL, `caConfigMap` `takecare-training-issuer-ca`, the audience below) and one caller of kind `Person` (the subject `training`). The new JWKS URL makes the gateway fetch the session's key at once, not after its cache's lifetime, and the previous session's key is then in no list. The first turn waits for the Guide's `RopeReady` True at the list's new generation (the Bib's policy accepted whole, the session's key fetched).
- **A bounded session.** A session ends by itself after 30 minutes without a turn, and in any case 12 hours after its start, under the 24 hours of its certificates. Before each signature, the command reads the wall clock (not a monotonic clock, which a suspended machine stops) and ends the session instead of signing when either limit has passed, so that a process resumed after a suspension refuses to sign and says why. Go's `time.Now` carries a monotonic reading, which its comparisons and `Sub` use when both times carry one: the code strips it (`Round(0)`) from the session's start, its last turn and the current time before comparing them. The clock is injected, so that a unit test moves it past each limit, and past both at once after a simulated suspension, and finds no token signed; the times it feeds carry a monotonic reading (taken from `time.Now` and moved with `Add`), and a unit test of the comparison asserts that the times it compares carry none (their `String` has no `m=` field), so that a comparison that kept the monotonic reading fails.
- **At the session's end**, normal, by `Ctrl-C` or by one of its limits, the key is dropped from memory, the port-forward closed and the advisory lock released. Nobody can sign with that key afterwards, whatever was copied, agentgateway's persisted `jwks-store-*` ConfigMap included (ADR 0042). A session killed without a chance to clean up leaves only the file, whose lock the kernel released; the key went with the process.
- **The token** is signed by the command in memory, with the session key, for each turn: issuer the training issuer's URL, subject `training`, audience `takecare-training-rope-<id>`, where `<id>` is a digest of the record's owner token, so that a token of one training cluster never matches another's audience; lifetime 5 minutes, under the approved list's 15. It is never written to disk, a log, a process argument, an environment variable or the screen. The person's own token command (`TAKECARE_GUIDE_TOKEN_COMMAND`) is not read.
- **The issuer's certificate** is signed by the session's CA, valid 24 hours, whose own key is never written; the CA's certificate goes to `takecare-training-issuer-ca`, which the approved list names. The certificate is hygiene, not a bound on trust: agentgateway v1.7.0 keeps the keys it fetched after their issuer stops answering (ADR 0042, Context). What bounds a copy is the session key, gone at the session's end, and the statement, which names this cluster's CA only.
- **The path.** The command reaches the Rope Gateway through a port-forward on the loopback, held for the session and closed at its end, with TLS verified against the session's Rope CA, held in memory, for the host `rope.<name>.training.invalid`, a name that resolves nowhere. Until the Gateway serves the session's certificate, the handshake fails verification: the first turn retries it, at most 60 seconds, then stops with exit 2, naming the Secret. This wait assumes that the pinned agentgateway serves a replaced TLS Secret without a restart: TR4c's pull request cites the pinned agentgateway's documentation on certificate reload, and the e2e's second session proves it (its first turn verifies against the second session's CA). If the pinned version does not reload, TR4c adds a rollout of the Rope Gateway's proxy after the Secret is replaced, waited for before the first turn, and this paragraph says so.
- **Model spend.** Each turn spends the model key: the first turn of a session asks before it starts (`--yes` without a terminal).
- **Never in a real install.** The training issuer exists only through `training guide`, behind the guard: no file of any chart under `charts/` (whatever its kind: template, `NOTES.txt`, values file, schema, CRD, README or its template), whatever its values, no manifest of `demo/manifests` or scenario file, no object the demo controller renders and no non-test Go source of an in-cluster binary names its mode, its objects, its issuer URL or its audience prefix (the mode's one constant in `demo-app` excepted), no `TakeCare*` kind or field is made for it, and a production Rope trusts only the issuers a person writes in its approved list. Copied by hand into another cluster, its objects do not start, and its key signs nothing once its session ended. ADR 0042 states the boundary and its proofs (criteria 32 to 35).

#### 13.6.7 What stays

- `training survey` and `training ranger` show; neither turns a proposal into a file nor changes a Marker. `training pisteur` changes nothing of the Pisteur, its Markers or its findings.
- The commands that spend the model key (`maintenance`, `survey --new`, each `guide` session) ask first, with the person's own key, in the training cluster's gateway, under the demo Ranger's caps.
- §14's write scope, for every other cluster, does not change.

#### 13.6.8 Acceptance criteria

| # | Criterion | Checked by |
|---|---|---|
| 19 | The guard runs before any request and any `docker`, `k3d` or `helm` call of every `training` subcommand: each of its five checks failing in turn gives exit 2, the check named, no request, no binary run but the guard's `docker context inspect` and `docker ps --all` and `up`'s read-only prerequisite and signature checks, no file written outside the state directory and nothing written inside it; check 0 failing (`DOCKER_HOST` set to a `tcp://` and to an `ssh://` endpoint, `DOCKER_CONTEXT` naming a context with a remote endpoint, a current context with a remote endpoint, an endpoint that cannot be resolved) gives exit 2 with no binary run but `docker context inspect`, for every subcommand, `up` and `down` included; every `docker` and `k3d` call after it carries the resolved endpoint and no `DOCKER_CONTEXT`; a subcommand added to the table without a row fails the test | `TestTrainingGuardCoversEverySubcommand` (unit, `internal/cli`, a fake `docker` and `k3d` that record their arguments and environment) |
| 20 | No record for the name, or a record without a CA digest: refused before any request (`down` excepted for the latter, which removes the cluster) | `TestGuardRefusesWithoutRecord` (unit) |
| 21 | A node of the cluster without the record's token, or with another; no load balancer, two containers carrying the load balancer's labels, or a load balancer without the record's token: refused before any request. A load balancer without an owner token and a record without a CA digest: `down` passes check 2 and deletes the cluster; the same load balancer with a record that has a CA digest: refused; a record without a CA digest and a load balancer carrying another owner token, or two load balancers: refused, `down` included | `TestGuardRefusesForeignOwnerToken` (unit, a fake `docker`, one row per case) |
| 22 | A training kubeconfig naming an API server not on this machine: refused, and the server receives no request | `TestGuardRefusesForeignAPIServer` (envtest behind a counting proxy named by a non-local address) |
| 22b | A training kubeconfig naming a loopback API server on another port than the one Docker publishes for this cluster's k3d load balancer, or on another address than `127.0.0.1`, or a load balancer published on the unspecified address: refused, and the server receives no request; a stopped cluster: refused, naming its stopped containers, with the advice `takecare training up` | `TestGuardRefusesAPIServerOnAnotherPort` (envtest behind a counting proxy on a loopback port, a fake `docker` publishing another port, then the same port on another loopback address, then on `0.0.0.0`, then nothing for stopped containers) |
| 22c | The right address and port, but not the recorded cluster: a server whose certificate is signed by another CA, a kubeconfig whose CA data has another digest, one with `insecure-skip-tls-verify`, `proxy-url`, `tls-server-name` or a `certificate-authority` path, a user with `exec` or `auth-provider`, and a kubeconfig with no cluster, user or context, with two of any of them, or with a current context that is empty or names another: each refused, and the server receives no request (the handshake row: no request reaches its handler) | `TestGuardRefusesAnotherClusterOnTheSamePort` (envtest behind a counting TLS proxy on the published loopback port, one row per case) |
| 23 | A cluster without its `TakeCareDemo`: refused after that one read, and nothing else is sent | `TestGuardRefusesClusterWithoutDemo` (envtest) |
| 24 | The training clients and the `helm` and `k3d` runners open only from the guard's result, and each `helm` call gets a private copy of the checked kubeconfig (the state directory's file changed after the check changes nothing the call reads), in a `run-<random>/` directory of mode `0700` (an owner-only access control list on Windows), and the `run-*` directory a killed run left is removed at the next guard pass while a running command's is kept; the runners' environment holds only §13.6.1's allow-list and the added `DOCKER_HOST` and `KUBECONFIG`, the person's `KUBECONFIG`, `HELM_KUBE*`, `HELM_NAMESPACE`, `HELM_DRIVER*`, `DOCKER_CONTEXT` and `DOCKER_HOST` set in the command's environment and absent from theirs; `--kubeconfig` and `--context` refused on every subcommand; `up` and `down` behave in each state exactly as §13.6.1's table says (no record; a record and no node; every node owned; a node without the token or with another; the session lock held by a `guide` session and by another `up` or `down`, each run holding it for its whole length; for `up`, a k3d cluster and no record, a record without a CA digest (refused), a record with no node and a leftover k3d container (refused, the container named), a stopped cluster (started after check 2), the kubeconfig rewritten from k3d before check 3, the cluster created with `--api-port 127.0.0.1:<port>` and a `--runtime-label …@loadbalancer`, the CA digest recorded from the new kubeconfig, and check 3 failing right after the creation (the cluster and the record deleted, exit 2); for `down`, a record without a CA digest and a load balancer without an owner token (the cluster removed), the same with another owner token on the load balancer (refused)); in each row, a remote Docker endpoint refused first, with no `k3d` call; these are the only waivers | `TestTrainingClientsNeedTheGuard` (the runners included), `TestTrainingRefusesKubeconfigFlags`, `TestTrainingUpDownStates` (one row per state of §13.6.1's table, a fake `docker` and `k3d`), rows of criterion 19's test |
| 25 | Each training client lets through exactly the requests of its rows of §13.1, and refuses any other before it leaves the process | one table test per client, `TestGroundFence`, `TestViewFence`, `TestVerdictWriterFence` and the new clients' |
| 26 | `follow` shows the review after the investigation; `verdict` records a verdict on the review with its items, from a terminal and from flags, and nothing on a review still running | unit tests on a fake view; the e2e records a review verdict in the demo |
| 27 | `maintenance` asks before it spends, creates one `OnDemand` maintenance (or follows the running one), scores it on `removed-api-upgrade` and records a verdict with items on the plan; `survey` shows the proposals without a Map checkout, and `--new` asks, then creates one `OnDemand` survey | unit tests on a fake ground; envtest for the created records' exact spec |
| 28 | `ranger` prints the Markers, caps and the three counts since the incident, zero included, and says when Prometheus cannot be read | unit tests on a fake Prometheus answer |
| 29 | The demo's Pisteur is applied by `make demo-up` and `training up`, and its sweep on the demo profile gives no finding beyond those the chart's tests expect, with its blind spots asserted | the chart test of spec 17 §13 extended to `demo/manifests/pisteur.yaml`; the e2e reads its `Swept` condition |
| 30 | `pisteur --plant <check>` creates only the objects of its row, labelled, in the app namespace, with no right, Secret or route, its Service and NetworkPolicy selecting only the planted Pods by the plant label; the next sweep gives the expected findings; `--heal`, `reset` and `down` remove them | unit tests on the planted objects (a golden file per check, asserting the selectors); an envtest that plants and heals and reads back the namespace |
| 31 | The planted flaw cannot reach a real install: no object with the label `takecare.agaetis.fr/training-plant` in every chart under `charts/` (`takecare-crds`, `takecare` and `takecare-cluster`, the three the release builds) rendered in its profiles (`takecare` and `takecare-crds` in the default, production and demo profiles, `takecare-cluster` with the required values its lint and template targets give, `CLUSTER_CHART_SETS`), in `demo/manifests`, or in the objects the demo controller renders for every scenario of `TakeCareDemo.spec.scenario`; the test lists the directories under `charts/` and fails when one is not in its table of rendered charts, so that a chart added later is scanned or fails; each scan fails when it read no object and must find a known positive in each set it renders (the rendered `--demo-app-image` argument in `takecare`, the `TakeCareDemo` CRD in `takecare-crds`, the front's Deployment in `takecare-cluster`, the scenery's `MODE` in the controller's objects, a kind of `demo/manifests`); and no in-cluster binary (the operator, the add-ons, `demo-app`, the fake servers) imports `internal/training`, which holds the plant's code. Beside the rendered scans, a source scan reads the raw text of every file git tracks under each chart directory of `charts/`, whatever its name or kind (templates and helpers, `NOTES.txt`, every values file, schemas, CRDs, `Chart.yaml`, `Chart.lock`, `README.md` and `README.md.gotmpl`, the files a chart embeds), not a list of kinds, of `demo/manifests`, of the scenario files, and of the non-test Go sources of every package an in-cluster binary depends on (`go list -deps` of each `cmd/` but `cmd/takecare`, the module's own packages), and fails on the plant label `takecare.agaetis.fr/training-plant`, whatever values would render it; it lists the chart directories as the rendered scan does; it fails when it read no file, and must find a known positive inside each scanned set (each chart's own `name:` in its `Chart.yaml`, a kind of `demo/manifests`, a scenario's id in the scenario files, the module path in the Go sources' imports) and the forbidden pattern in a seeded file outside the scanned tree, which proves the matcher; a mutant that adds to a chart a template holding the label under a condition false in every profile, and one that adds the label to a chart's `NOTES.txt`, each make it fail | `TestNothingShippedRendersTrainingPlant` (`test/chart`, with the demo controller's builders), `TestNoInClusterBinaryImportsTraining` (`go list -deps` of each `cmd/` but `cmd/takecare`), `TestNoShippedSourceNamesTraining` (the source scan, with its mutant row) |
| 32 | `training guide` sets up the Rope, the issuer, the approved list and the Guide in the training cluster only, then holds a conversation with tokens it signs in memory with the session key; no file holds a private key after a session ends, is interrupted (`Ctrl-C`) or is killed (`SIGKILL` of the session run as a child process, so that it cannot clean up); the Rope's TLS Secret is replaced at each session; a token signed with the previous session's key is refused once the new list is applied; a second concurrent session is refused with exit 2, and so are `up` and `down` while a session is live, and a session while `up` or `down` runs; a lock file left by a killed session holds no lock and is taken over at the next start; two sessions that take over the same left file at once never both run; a session that locked a file `down` then unlinked finds the path changed and stops with exit 2; a lock error other than "held by another process" stops the session with exit 2; on Windows, the lock file's content stays readable while it is locked | unit tests on the token, the lock (two processes taking over one left file concurrently, exactly one starts; the path replaced after the lock is taken; a fake locker returning another error; the content read by a second process while the lock is held; CI has no Windows runner, so the Windows rows build behind a build tag and the pull request says where they ran) and the session's end (the state directory and the temporary directory searched for a private key and the key's modulus after each; the search fails when it read no file and must find a known positive, a file the test seeds with a private key and with a modulus, as ADR 0042 asks of every scan); the e2e holds two sessions and sends the first session's token after the second applied its list (401) |
| 33 | The training issuer can sign nothing and runs only in its training cluster: its routes are the session's JWKS path and the discovery document; no object `guide` applies holds the private half of a JWKS key, the only private keys being the TLS serving keys in `takecare-training-rope-tls` and `takecare-training-issuer-tls`; the mode exits without serving with another cluster's CA, with a changed digest, with another session's statement, with a bad signature and with no statement; the statement holds the record's CA digest, and `guide` signs nothing and stops with exit 2 when the cluster's `kube-root-ca.crt` has another; the token's audience is bound to the cluster's record | unit tests of the issuer mode (its routes listed, one row per refusal); a unit test of the statement on a fake cluster whose `kube-root-ca.crt` differs from the record; a test that reads every object `guide` applies and finds exactly those two private keys, in those two Secrets |
| 34 | The training issuer cannot reach a real install: no `MODE=training-issuer`, no object named `takecare-training-issuer*` and no issuer URL of §13.6.6 in every chart under `charts/` rendered in its profiles, as criterion 31 lists them, in `demo/manifests`, or in the objects the demo controller renders for every scenario; each scan fails when it read no object and must find a known positive, as criterion 31's. Criterion 31's source scan fails, over the same files, on the mode `training-issuer`, the names `takecare-training-issuer` and `takecare-training-rope`, the issuer URL of §13.6.6 and the audience prefix `takecare-training-rope-`, with one named exception: the mode's constant in `demo-app`'s package, the one place the mode is written, matched by file and identifier, so that a second occurrence, even in that file, fails; its mutant row adds a template holding the issuer's mode under a condition false in every profile | `TestNothingShippedRendersTrainingIssuer` (`test/chart`, with the demo controller's builders), `TestNoShippedSourceNamesTraining` |
| 35 | A production Rope never trusts it: the operator renders a Rope's issuers from the approved list only, and no code path adds one; the code that makes the key and signs tokens lives in `internal/training`, which no in-cluster binary imports, `demo-app`'s issuer mode included | `TestBibIssuersComeFromTheApprovedListOnly` (golden), `TestNoInClusterBinaryImportsTraining` |
| 36 | The token, the session key and the model key appear in no output, log, process argument, environment variable or file, the state directory included | a test greps the outputs, the logs, the process's arguments and environment and the state directory for test values, as criterion 13 does |
| 37 | With the Guide on, the training ground stays within `AGENTS.md`'s Docker memory budget (at least 6 GiB), measured on the k3d nodes every 15 s on a released build, as that figure was taken; a figure that moves changes `AGENTS.md`'s line, with the product owner's go | TR4c's measurement, in its pull request |
| 38 | A `guide` session ends by itself after 30 minutes without a turn and 12 hours after its start, checking the wall clock before each signature, its monotonic reading stripped: a clock moved past either limit, or past both after a simulated suspension, gives no token signed and the session's end, with times that carry a monotonic reading | unit tests with an injected clock, and a unit test of the comparison finding no monotonic reading in what it compares |
| 39 | The training Guide names only the read connectors of §13.6.6, and its rendered agent and route allow-lists in the training cluster hold `read` tools only | a unit test on the `TakeCareGuide` `guide` applies; the e2e reads the rendered allow-lists |
| 40 | Every view of §13.6.2 to §13.6.6 prints cluster, model and role text through the printable filter | a unit test per view (a bidirectional override and an escape sequence absent from the output) |
| 41 | A planted flaw's life is bounded: `--plant` asks whether to heal after the result (healing without a terminal unless `--keep`), every other command that passed check 4, `down` excepted, reminds of a plant present, a command whose guard failed prints no reminder (it sent no request), and `survey` prints its warning line while one is | unit tests on a fake ground, one row with a failed guard |

## 14. The action commands and the write scope

The action commands make the writes of ADR 0023 with the person's own identity, from their kubeconfig, as `kubectl create` or `kubectl annotate` would.

- **`takecare verdict <kind>/<name> right|partly|wrong [--note <text>] [--item <id>=<value> ...]`**: creates a `TakeCareVerdict` on an investigation, a review or a maintenance. With a terminal and without a value, it shows the run's result (the diagnosis, the review's actions, the plan's steps) and asks. The note is checked for credential shapes as an answer is (§4.2) and refused without being echoed.
- **`takecare pause <role-kind>/<name> --for <duration>`**: computes the end (now + duration, in UTC, RFC 3339) and sets it as the role's `takecare.agaetis.fr/paused-until` annotation. A duration over 24h, or a kind other than `TakeCareDoc`, `TakeCareIntendant`, `TakeCareKine` or `TakeCareMecano` (the Ranger's and the Pisteur's included), is refused by the command before the API refuses it. A role already paused shows its current end and asks before it replaces it (`--yes` without a terminal). It prints the end, and that the role runs again by itself then. A pause is not `suspend`: `suspend` is the lasting stop, changed in the role's configuration through a pull request, and the command never touches it.
- **`takecare resume <role-kind>/<name>`**: removes the annotation, after showing its value; a role without one is reported, nothing is written (exit 0).
- **`takecare rerun`** (the Doc's re-run of an investigation): 0.7.0, with its record.
- A verdict's actor is the API's answer to a `SelfSubjectReview` (what `kubectl auth whoami` reads), written into `spec.actor`; the admission policy checks it (ADR 0023). A pause carries no actor: who set it is in the cluster's API audit log only.
- Slack posts show the command to type for a verdict, never a button (ADR 0023).

**The write scope, all of it.** Outside its own training cluster (§13), the command may:

- create `TakeCareVerdict`;
- patch the `takecare.agaetis.fr/paused-until` annotation, and only that key, on a `TakeCareDoc`, `TakeCareIntendant`, `TakeCareKine` or `TakeCareMecano`: a JSON merge patch whose body sets or removes that one key, built by the client and never from the user's input but the duration;
- create `SelfSubjectReview`, which the API does not store.

It holds no other write, on no other kind, in any cluster. The write client is a wrapper that exposes these three operations only; a test over its method set proves it, and an impersonated envtest runs each action command as a user holding only the person ClusterRoles of ADR 0023 and checks that nothing else is attempted. The read-only client of §6 is unchanged.

Rights the person needs, besides those of §6: the chart's `takecare-verdict` and `takecare-pause` ClusterRoles (or `takecare-actions`, which aggregates both), bound by the team in the operator's namespace, and `get` on the target to show it. A person without them gets the API's refusal, shown as is (exit 2).

Exit codes are those of §3: 0 when the record is created or the annotation set or removed, 2 when the command could not run, the API's refusal included.

## Open questions

1. A local import for `discover`: running `internal/discovery` from the laptop with the user's kubeconfig (direct listing, no gateway, no model) against the Map of the local checkout, writing proposals that `review` reads. It would see with the user's rights, not the Intendant's connectors, and the alerting layer would need a Prometheus URL. Kept for when a team wants a survey before installing the operator.
2. A `takecare-reader` ClusterRole shipped by the chart, aggregated to `view`: a change to generated RBAC, not in this spec.
3. A kubectl plugin name (`kubectl-takecare`) and a krew index entry.
4. Per-role questions for later roles (Kiné, Mécano) come with their specs, as question files beside the built-in set.
5. `review` handles a survey's proposals for the Map only. Whether it also shows a Kiné's reviews and their actions (spec 11 §2 and §6 leave that to this command, later) is decided with the Kiné's lots.
6. Closed: the guard's check 3 binds the API server to the port Docker publishes for the cluster's own k3d load balancer, so a loopback address forwarded to another cluster is refused (§13.6.1, criterion 22b).
7. `training guide --off`, to remove the Rope, the issuer and the Guide and give the memory back without `down`: not in TR4c unless its memory measurement asks for it (§13.6.6).
8. Closed: `reset` heals a planted flaw (§13.6.5), beyond what issue #552 lists (`--heal` and `down`), deleting by the plant label in the app namespace, behind the guard.
9. The record's CA digest is taken from the kubeconfig k3d writes, and `training guide` compares it with the `ca.crt` of the cluster's `kube-root-ca.crt` (§13.6.6). Both are expected to be k3s's server CA; TR4a records the digest and TR4c confirms the equality on the pinned k3s in its e2e on k3d. If the pinned k3s publishes another certificate or a bundle there, TR4c compares against the certificate of the bundle whose digest the record holds, and says so here.
