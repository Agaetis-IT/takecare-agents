# 13 — The TUI: the `takecare` command

| | |
|---|---|
| Status | Proposed |
| Date | 2026-11-24 |
| Related decisions | ADR 0001, 0008, 0014, 0015, 0019, 0023; specs 03, 04, 06 (§5, §11), 08 (§4, §6), 10 (§3, §4, §7), 14 |
| Amended | by ADR 0023 (Accepted): the training ground (§13), the action commands and the write scope (§14), a role's pause in `status` (§3.2); the settings files, read the way kubectl reads its kubeconfig (§3.7, §13.2) |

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
- call a model, an agent, the gateway or an MCP server (the training ground's roles call their model through their own gateway, in the training cluster, never the command). One exception: `takecare guide` calls a Guide's Rope, at its public address and no other, as a caller with the person's own token (spec 16 §6.1): no model, no MCP server, no other gateway route, no agent's A2A endpoint;
- push to a remote, open a pull request, or hold a forge credential;
- ask for, print or store a secret value: a question asks where a Secret lives, by name and key, never its value. One exception, for one credential: `takecare guide` holds the person's token for the Rope, read from the standard output of their own token command (§3.7), in memory only, for its calls to the Rope; it is never written to disk, a log, a process argument, an environment variable or the screen, and never asked for at the prompt;
- send telemetry anywhere.

## 3. Commands

The binary is `takecare`. Commands are named by function. Every command takes `--output text|json` where it prints a result, `--no-color`, and `--accessible` (also `TAKECARE_ACCESSIBLE=1`), which replaces full-screen screens with line prompts for screen readers (Huh's accessible mode, §8). Without a terminal on standard input, a command never prompts: it reads its flags and files, and a missing answer is an error naming the flag.

Exit codes, the same for every command:

| Code | Meaning |
|---|---|
| 0 | done; for `status` and `validate`, everything Ready or valid |
| 1 | a finding: something not Ready (`status`), a fault in the files (`validate`), a review whose result does not validate (`review`) |
| 2 | the command could not run: a usage error, a cluster or file it could not read, a dirty working tree (§7) |

Every text a command prints in text output that comes from the cluster, a model or a file the user passes (a name, a condition's reason or message, a blind spot, a run's reason, a validation fault, an API server's error) reaches the terminal without control sequences: C0 and C1 control characters (ANSI colour and cursor sequences, OSC hyperlinks and clipboard writes) and Unicode format characters (bidirectional overrides, zero-width characters) are dropped, and a field printed on one line or in a table cell has its line breaks and tabs turned into spaces, so that a value cannot draw a row or a column of its own. `--output json` is data for a program, not a screen: it carries the values as the cluster holds them, encoded by JSON.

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

T2 comes before T1 because `review` replaces the most used hand procedure. The screens of T0 and T2 are plain text output and Huh forms; Bubble Tea's full-screen views come with T1, when there is a flow long enough to need them.

## 13. The training ground: `takecare training`

A person learns TakeCare on a cluster of their own, on their laptop, before it meets a real ground: the demo of spec 03, installed from the released images and charts, driven from the command instead of the repository's `make demo-*` targets and `hack/demo.sh`. Spec 06 §11 calls it the training ground; spec 14 gives it its scenarios.

### 13.1 What it may write, and where

- **Only into the k3d cluster it created.** `training up` creates a k3d cluster named `takecare-training` (`--name` to change it), and records it in its state directory (`$XDG_STATE_HOME/takecare/training/<name>/`, the user's state directory on macOS and Windows). Every other `training` command refuses to run when the cluster is not one it created and recorded there, or when the cluster's k3d label does not match the record.
- **With its own kubeconfig.** It writes the cluster's kubeconfig into its state directory (`k3d kubeconfig write`), and uses that file only, for itself and for Helm. It never reads the user's kubeconfig for a training command, never merges into it, and never changes its current context (`--kubeconfig-update-default=false --kubeconfig-switch-context=false`, as `hack/demo.sh` does). `--kubeconfig` and `--context` are refused on `training` commands.
- Nothing else is written: no file outside the state directory, no Docker object but those k3d makes for its cluster.

### 13.2 `training up`, `down`, `reset` (TR1)

- **Prerequisites**, checked first, each missing one named with its install page, the run stopping with exit 2: Docker running with at least 6 GiB of memory (`AGENTS.md`, Docker memory); `k3d` and `helm` (Helm 4) binaries in `PATH`, at least the versions pinned in `hack/versions.env` at the CLI's release, a lower one refused; `cosign` v3 for the signature check (§13.4). **The `helm` binary is a prerequisite**: the command does not embed Helm's Go SDK, which would add a large dependency tree and a second Helm to keep in step with the charts' tests.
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
