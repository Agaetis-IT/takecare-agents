<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/takecare-logo-white.svg">
    <img src="docs/assets/takecare-logo.svg" alt="TakeCare Agents by Agaetis" width="360">
  </picture>
</p>

<p align="center"><b>The AI that helps you take care of your production.</b><br>
<i>Always there, never in your place.</i></p>

<p align="center"><a href="https://agaetis-it.github.io/takecare-agents/"><b>Product site</b></a></p>

---

TakeCare Agents is a collection of specialised roles (AI agents and guardrails) that take care of your production alongside your teams: Kubernetes and the managed cloud services around it. They govern every AI agent, prepare for the peaks and heal incidents down to their cause. It installs at the customer's site as a **Kubernetes operator**, on an open source stack (agentgateway for every model, tool and agent call, kagent to run the agents, MCP servers as connectors), with the model of their choice. A built-in **demo mode** runs the same product on a local cluster, with a scenery and replayable incidents.

> **Status: 0.10.0-rc.1**, the release candidate of 0.10.0. Eight roles ship: five up to `Practitioner`, the Ranger up to `Expert` in part (a budget per agent and your own Markers; an identity for your own agents after 1.0), the Pisteur and the Coach stay at `Apprentice`:
>
> - the **Doc** (incident diagnosis): an alert in, a sourced diagnosis published, with its trace and its cost;
> - the **Ranger** (AI agent governance): the same rules on every agent at the gateway: a journal, masking, filtering, caps and allowed models, and at `Expert`, in part, a budget per agent from 0.9.0 and your own Markers;
> - the **Intendant** (infra inventory and mapping): it surveys the ground and proposes what the Map lacks and, from 0.9.0, the entries of the equipment list;
> - the **Kiné** (problem management): after each incident, it finds the recurrences and the corrective actions still undone, and at `Practitioner` drafts the post-mortem;
> - the **Mécano** (lifecycle management): it surveys versions, end of support, removed APIs and certificates on the clusters and in your Git, and at `Practitioner` proposes its plan as draft pull requests, which your teams review and merge;
> - the **Guide** (team upskilling): it answers your teams' AI assistants through the Rope, read-only, with its sources, and at `Practitioner` walks them through a runbook's steps, in lead-climber mode ([how-to](docs/how-to/guide.md)); from 0.8.0, it also holds a person's own conversations through `takecare guide`, in full mode;
> - the **Pisteur** (vulnerability management), from 0.8.0, at `Apprentice` only: without a model and read-only, it checks the agent platform (MCP servers, agents, Kubernetes rights, the gateway, images, traces) of the cluster it runs in, and says where it gives way ([how-to](docs/how-to/pisteur-findings.md));
> - the **Coach** (peak readiness), from 0.10.0, at `Apprentice` only and on Kubernetes: for the peaks your team declares, it reads the cluster's objects and its Prometheus metrics and says what gave at the past ones, what would give at the next ones, the changes to make and the capacity to keep; after a peak, it keeps a durable record of it ([spec 19](docs/specs/19-coach.md), [its connectors](docs/how-to/coach-connectors.md)).
>
> From 0.9.0, each TakeCare agent wears its **Bib**, an identity the gateway checks at every call ([ADR 0030](docs/adr/0030-bib-sidecar-for-takecare-agents.md)), and the **equipment list**, kept in your Git, pins the MCP servers and the instructions that may equip an agent ([how-to](docs/how-to/equipment-list.md)).
>
> The [`takecare` command](docs/how-to/takecare-command.md), the teams' console, ships with each release: `init`, `status`, `discover`, `review`, `validate` and `version`, read-only on the cluster; from 0.6.0, `verdict`, `pause` and `resume`, which write only a person's own verdict on a run and a role's pause, with their own identity ([ADR 0023](docs/adr/0023-human-actions.md)), and `training`, the demo on a k3d cluster of your own from the released and signed images and charts; from 0.7.0, `completion`, and `guide`, a client of a Guide's Rope (a person's conversations from 0.8.0). From 0.10.0, `verdict` and `pause` also take the Coach, and `training` covers the demo's other roles and its guardrails. The Nutri and the Psy are not built yet. The nine images (the operator; the report, Map, front, history, code, releases and corpus MCP servers; the demo application) and the three charts are on `ghcr.io/agaetis-it`; the [CHANGELOG](CHANGELOG.md) says what each release brings.

## Installation

### The operator

TakeCare installs with **Helm 4** from OCI charts at `oci://ghcr.io/agaetis-it/charts`, in the namespace `takecare-system`, in this order:

1. [`takecare-crds`](charts/takecare-crds/README.md): the CRDs, TakeCare's and the building blocks'. Install it first, upgrade it first, and never uninstall it while TakeCare runs.
2. [`takecare`](charts/takecare/README.md): the operator, the gateway and agent engine it configures, and the MCP add-ons. Copy [`values-prod.yaml`](charts/takecare/values-prod.yaml) and fill every value marked `# REQUIRED`; the chart refuses to render until they are set.

```bash
helm install takecare-crds oci://ghcr.io/agaetis-it/charts/takecare-crds -n takecare-system --create-namespace
helm install takecare      oci://ghcr.io/agaetis-it/charts/takecare      -n takecare-system -f my-values.yaml
```

Upgrade in the same order, with your own values file again. With an equipment list in `Enforce`, list the new digests between the two commands:

```bash
helm upgrade takecare-crds oci://ghcr.io/agaetis-it/charts/takecare-crds -n takecare-system
helm upgrade takecare      oci://ghcr.io/agaetis-it/charts/takecare      -n takecare-system -f my-values.yaml
```

From 0.7.0, the Guide's Rope, the only entry exposed outside the cluster, is off by default (`rope.enabled`); it needs the chart's NetworkPolicies and the bundled agentgateway, and an upgrade from 0.6.x upgrades `takecare-crds` first for its kinds ([the Guide](docs/how-to/guide.md), [CHANGELOG](CHANGELOG.md)).

From 0.8.0, an upgrade from 0.7.x upgrades `takecare-crds` first for the `TakeCarePisteur` kind; the engine's agent pods get an egress NetworkPolicy that lets them reach only DNS, the gateway, kagent's controller and your collector (named in `networkPolicies.engineAgentsEgress.otlp` if kagent exports traces); and the released charts name the images by digest, so a mirror copies each image's index as is.

From 0.9.0, an upgrade from 0.8.x upgrades `takecare-crds` first for the `TakeCareEquipmentList` kind. Before it, label the Secrets your url connectors send as headers, and list the files the Mécano may change in each repository of `addons.codePropose`; the upgrade rolls every role's agent, whose pod gains the Bib's sidecar, an image a mirror must hold. Read the upgrade notes in the [CHANGELOG](CHANGELOG.md) before upgrading.

From 0.10.0, an upgrade from 0.9.x upgrades `takecare-crds` first, for every install: the operator watches the Coach's kinds, `TakeCareCoach` and `TakeCarePeakReview`, from its start, and the Guide answers no new question without the new fields of `TakeCareConversation`. Before it, move any agent object of yours that uses a role's name in the engine namespace out of your GitOps sources (`takecare-coach-*` included): these names are the operator's. Check `addons.prometheus.url` and the charts' switches too, which the charts now refuse when they are not what they expect, and your connectors' `mcp.url`, which the operator now refuses with a credential, a query or a fragment in it, or with a host or a port that is not valid. Pass your own values file rather than `--reuse-values`. After it and before `takecare`, with an equipment list in `Enforce`, list the new digests, the Prometheus add-on's and the Coach's ([how-to](docs/how-to/equipment-list.md#5-upgrade-takecare-under-enforce)). The upgrade restarts every role's agent, maybe several times in a row, and changes the names of its tool servers. Read the [CHANGELOG](CHANGELOG.md) before upgrading, its upgrade notes first.

From 0.6.0, the release workflow signs the images and the charts keyless with [cosign](https://docs.sigstore.dev/cosign/verifying/verify/), through GitHub's OIDC token: no key to fetch, the signature names the workflow and the tag that built it. Check one before you install it, by tag or by digest, with cosign v3 (or v2.6+ with `--new-bundle-format`), against the exact identity of the version you install: the release workflow at its tag (each release page shows the commands for its version):

```bash
cosign verify --certificate-identity 'https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/v0.10.0-rc.1' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/agaetis-it/charts/takecare:0.10.0-rc.1
cosign verify --certificate-identity 'https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/v0.10.0-rc.1' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/agaetis-it/takecare-agents-operator:0.10.0-rc.1
```

To accept any release of this repository without naming the version, replace `--certificate-identity '…'` with `--certificate-identity-regexp '^https://github\.com/Agaetis-IT/takecare-agents/\.github/workflows/release\.yaml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'`: it matches the release workflow at a version tag, and nothing else.

A cluster that an administration cluster supervises installs [`takecare-cluster`](charts/takecare-cluster/README.md) instead: the read-only `kubernetes` MCP server behind its mTLS front, with no operator and no CRD ([ADR 0016](docs/adr/0016-workload-cluster-front-and-registration.md)). Read each chart's README before installing: the prerequisites on your side (a model provider, a PostgreSQL database for kagent, Prometheus, Slack), the security requirements and every value are there, not here.

### The `takecare` command

On macOS, install it with [Homebrew](https://brew.sh), from the Agaetis tap, from 0.6.2 on:

```bash
brew install agaetis-it/tap/takecare
takecare version
```

The formula installs the release's own binary, for Apple silicon or Intel, and checks it against the SHA-256 of the release's signed checksums file: the release workflow verifies that signature before it writes the formula. `brew upgrade takecare` follows each final release; release candidates are not in the tap.

From 0.7.0 on, the formula also installs the shell completions for zsh, bash and fish; elsewhere, `takecare completion zsh|bash|fish` prints the script ([how to load it](docs/how-to/takecare-command.md#shell-completion)).

On Linux and Windows, each [release](https://github.com/Agaetis-IT/takecare-agents/releases) attaches the command on `amd64` and `arm64`: archives (`.tar.gz`, `.zip` for Windows), one SBOM per binary and `takecare-<version>-checksums.txt` (the macOS archives are attached too, for the formula). Check the archive against the checksums file before you unpack it, then put the binary on your `PATH`; for example, version 0.10.0-rc.1 on Linux amd64:

```bash
gh release download v0.10.0-rc.1 --repo Agaetis-IT/takecare-agents -p 'takecare-0.10.0-rc.1-linux-amd64.tar.gz' -p 'takecare-0.10.0-rc.1-checksums.txt'
sha256sum -c --ignore-missing takecare-0.10.0-rc.1-checksums.txt
tar -xzf takecare-0.10.0-rc.1-linux-amd64.tar.gz
install -m 0755 takecare-0.10.0-rc.1-linux-amd64/takecare ~/.local/bin/takecare   # any directory on your PATH
takecare version
```

From 0.6.0, the checksums file is signed too, keyless with cosign, and its signature is attached as `takecare-<version>-checksums.txt.sigstore.json`. Download it with the checksums file, check the signature with cosign v3 (or v2.6+ with `--new-bundle-format`), then the archive against the checksums file:

```bash
cosign verify-blob --bundle takecare-0.10.0-rc.1-checksums.txt.sigstore.json \
  --certificate-identity 'https://github.com/Agaetis-IT/takecare-agents/.github/workflows/release.yaml@refs/tags/v0.10.0-rc.1' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  takecare-0.10.0-rc.1-checksums.txt
sha256sum -c --ignore-missing takecare-0.10.0-rc.1-checksums.txt
```

On any system, Go builds it from source (the module path is lower case):

```bash
go install github.com/agaetis-it/takecare-agents/cmd/takecare@v0.10.0-rc.1
```

Its settings, the model key of `takecare training` among them, come from the environment, a file named with `--env-file`, or your user file `~/.config/takecare/env` (`~/Library/Application Support/takecare/env` on macOS), kept at mode `0600`; a `.env` in the current directory is not read ([settings](docs/how-to/takecare-command.md#settings-and-the-model-key)).

First use (`status` reads the cluster of your current kube context with your own rights; `init` works on files only):

```bash
takecare status   # the platform, each role with its level, the connectors, the newest surveys and investigations
takecare init     # asks about your ground and writes the first files of an install into your Git working copy
```

[`docs/how-to/takecare-command.md`](docs/how-to/takecare-command.md) gives every command, the rights each one reads with, and its exit codes.

## The staff

Ten roles, each with its own job, in three pillars: seven agents and three guardrails, the Ranger, the Psy and the Pisteur. Each role has a nickname you remember and a job name that says what it does in operations. A role can run several agents, each with its own scope (one Doc per cloud, for instance). Every agent starts as an apprentice, touching nothing.

<p align="center">
  <img src="docs/assets/takecare-staff.jpg" alt="The TakeCare staff: nine role cards in three pillars (govern, prepare, heal)" width="100%">
</p>

The picture predates the Pisteur: it shows the nine other roles.

| Pillar | Role | Job name | The question it answers |
|---|---|---|---|
| **Govern**<br><sub>The agentic foundation</sub> | **Intendant** | Infra inventory and mapping | Agents and tools coming from everywhere? |
| | **Ranger** | AI agent governance | Your agents tempted to go off-piste? |
| | **Psy** | AI agent quality control | Agents that make up paths or go round in circles? |
| | **Pisteur** | Vulnerability management | Your agents facing an attack? |
| **Prepare**<br><sub>Incident anticipation</sub> | **Coach** | Peak readiness | A peak of activity ahead? |
| | **Nutri** | FinOps | A cloud bill that climbs without warning? |
| | **Guide** | Team upskilling | Your team needs to level up? |
| **Heal**<br><sub>Assisted operations</sub> | **Doc** | Incident diagnosis | An incident in the middle of the night? |
| | **Kiné** | Problem management | A pain that comes back with every incident? |
| | **Mécano** | Lifecycle management | A version upgrade everyone keeps postponing? |

Agents: Intendant, Coach, Nutri, Guide, Doc, Kiné, Mécano. Guardrails, which are not agents and apply to every agent, vendors' agents included: Ranger, Psy and Pisteur.

Delivered so far: the **Doc**, which on every alert investigates read-only and posts a sourced diagnosis to Slack (the root cause, the ruled-out leads, who should act), and you decide on the treatment; the **Ranger**; the **Intendant**; the **Kiné**, which reviews each incident against the history; the **Mécano**, which keeps versions, end of support and certificates in check and proposes its upgrade plan as draft pull requests; and the **Guide**, which answers the teams' assistants through the Rope, read-only, in lead-climber mode (and, from 0.8.0, a person's conversations through `takecare guide`). Each goes up to `Practitioner`. From 0.8.0, the **Pisteur** too, at `Apprentice` only: it checks the agent platform, read-only and without a model, and reports its findings and the Markers it would propose in its status. From 0.10.0, the **Coach**, at `Apprentice` only: it replays the past peaks your team declares and projects the next ones, and gives each coming peak a verdict, with what it could not read; it changes nothing. From 0.9.0, each of these agents wears its Bib, and the equipment list decides what may equip them.

## The principle: the level is declared

Every role is a Kubernetes resource that carries its **intervention level**. The operator derives from it what the role is allowed to do. A role is put into service as a Practitioner once it has proven itself as an Apprentice; it becomes an Expert action by action, only where you decided.

| Level | Value | What the role does |
|---|---|---|
| Apprentice | `Apprentice` | It observes, on your history or dry-run, touching nothing |
| Practitioner | `Practitioner` | It works daily and proposes; you approve and launch |
| Expert | `Expert` | It acts alone, action by action, only where you decided (the Ranger, in part, since 0.9.0) |

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareDoc
metadata:
  name: doc
  namespace: takecare-system
spec:
  level: Practitioner         # Apprentice | Practitioner | Expert
  displayName: Rescue One     # optional nickname, shown "Rescue One · Doc"; never a real colleague's first name
  scope:
    namespaces: [demo-apps]
  contentTools: [pods_log]    # tools whose result carries payload the Doc may read (ADR 0014)
  connectors:                 # MCP connectors behind the gateway, by type
    cluster: [kubernetes]
    metrics: [prometheus]
    knowledge: [runbooks, incidents]
    map: [map]                # the Map of the ground (spec 08)
    report: report            # the report connector (here: Slack)
  report:
    apprentice: review        # where diagnoses go at each level
    practitioner: on-call
```

Changing level means changing this resource: a reviewed PR, a traced change. `kubectl get takecare -A` lists the whole staff, with each role's level and state.

## Architecture

```text
Alertmanager ──webhook──▶ takecare-operator ──A2A task──▶ kagent agent "doc"
                                │  ◀────── diagnosis ──────────┘    │
                                │                                   │ only the tools its level allows
                                ▼                                   ▼
                  report connector ──▶ Slack        ┌───────── agentgateway ─────────┐
                                                    │  models · MCP tools · A2A      │
                                                    └────────────────────────────────┘
                                                        │                    │
                                        OpenAI-compatible model     connectors (MCP servers):
                                        (customer's choice)         kubernetes, prometheus,
                                                                    runbooks, post-mortems…

every investigation = one OpenTelemetry trace (GenAI semantic conventions) ──▶ OTLP
```

The diagram follows the Doc; the Intendant, the Kiné, the Mécano, the Guide and the Coach run the same way, on kagent behind the gateway. A2A calls, tool calls and model calls all go through agentgateway. The Guide is also reached from outside: your teams' assistants, and the people it names through `takecare guide`, call it through the Rope, an A2A endpoint of the operator behind a Gateway of its own, in TLS, each call carrying its Bib, an OIDC token checked against the approved list ([ADR 0026](docs/adr/0026-bib-customer-oidc-jwt.md), [ADR 0027](docs/adr/0027-rope-external-tls-listener.md)). Inside the cluster, TakeCare's own agents carry theirs too, their ServiceAccount's token, presented by a sidecar and checked by the gateway at every call ([ADR 0030](docs/adr/0030-bib-sidecar-for-takecare-agents.md)). The Pisteur runs no agent: the operator itself checks the agent platform, read-only and without a model, and reads your namespaces through a `kubernetes` connector ([ADR 0028](docs/adr/0028-pisteur-role.md)).

- **`takecare-operator`** (Go, kubebuilder) translates TakeCare resources into building-block configuration and RBAC, triggers investigations and publishes their results. It installs nothing and does not reason itself.
- **kagent** runs the agents ([ADR 0007](docs/adr/0007-agent-engine-kagent.md), confirmed by [spike 001](docs/spikes/001-kagent-doc-engine.md)). Agents talk to each other over **A2A** ([ADR 0009](docs/adr/0009-agents-talk-over-a2a.md)).
- **Connectors**: everything an agent reads or writes is an MCP server behind the gateway; the level decides which tools are allowed ([ADR 0008](docs/adr/0008-everything-is-an-mcp-connector.md)).
- **The charts**: `takecare-crds` installs the CRDs, `takecare` the operator and the third-party building blocks, with a `prod` or `demo` profile (see [Installation](#installation)).
- **agentgateway** is the single control point: every model call (provider key never exposed, cost measured), every tool call (authorized tool by tool), every agent-to-agent call.
- **OpenTelemetry** from day one, following the [GenAI semantic conventions](https://github.com/open-telemetry/semantic-conventions-genai): the groundwork for the Psy, which will check the agents' answers.

The choices and their reasons are in the [ADRs](docs/adr/).

## Demo mode

The same product on a local k3d cluster, with the `billing-api` scenery and three replayable incidents (`proxy-timeout`, `bad-config-rollout`, `missing-secret-key`; [spec 03](docs/specs/03-demo.md), [spec 14](docs/specs/14-scenarios.md)). The demo never changes your kube context.

### With the `takecare` command

[`takecare training`](docs/how-to/takecare-command.md#takecare-training) installs the demo without a checkout, from the signed images and charts of the command's own version, on a k3d cluster of its own with its own kubeconfig. Install the command first ([The `takecare` command](#the-takecare-command)); it needs Docker with at least 6 GiB of memory, k3d 5.9.0 or later, Helm 4.3.3 or later (Helm 4 only) and cosign v3, and checks them first: an older k3d or Helm is refused, and one older than the version the release is tested with gets a warning.

```bash
export TAKECARE_MODEL_API_KEY=...   # or in your user settings file, at mode 0600; a .env in the current directory is not read
takecare config view                # where each setting comes from, secrets masked
takecare training up                # checks the signatures, then the cluster, TakeCare with the demo profile, the scenery and the roles
takecare training incident          # triggers the failure and prints when its alerts are expected
takecare training follow            # the alert, the investigation, the Doc's diagnosis and its publication, then the Kiné's review, as they happen
takecare training verdict           # the diagnosis scored against the scenario, then your own verdict on it and on the review, recorded in the training cluster
takecare training maintenance       # asks the Mécano for a maintenance, scores it, then your verdict on it; it spends the model key, and asks first
takecare training survey            # the Intendant's newest survey and its proposals; --new asks for one
takecare training ranger            # the Ranger's Markers and caps, and what it masked, refused and limited since the incident
takecare training pisteur           # the Pisteur's last sweep, its findings and its blind spots; --plant MCP-01 gives it a flaw to find
takecare training reset             # puts the scenery back in shape; incident --scenario <id> switches to another incident
takecare training down              # deletes the cluster and its state directory, after asking
```

`takecare training` does not post to Slack: diagnoses stay in the report server's log, and `follow` shows them. The screens, the Coach's peak, the benches and Slack are run from a checkout, below. A training cluster made by a version before 0.10.0 is refused by every command but `down`: run `takecare training down`, then `up`.

### From a checkout (contributors)

From a clone of this repository, `make` runs the same demo from the code. Its kubeconfig is `bin/takecare-demo.kubeconfig`.

```bash
export TAKECARE_MODEL_API_KEY=...   # or in a .env file (git-ignored), never written to the repository
make demo-up DEMO_IMAGES=build      # k3d cluster, TakeCare with the demo profile, the scenery and the Doc
make demo-incident                  # triggers the failure and prints the expected alert window (about 2 min 30 later)
make demo-verdict                   # waits for the Doc's diagnosis and its usage (read 30 s after the end), then the Kiné's review of it, prints them
make demo-screens                   # Prometheus, Alertmanager, Jaeger and Grafana on localhost; demo-screens-stop
make demo-reset                     # puts the scenery back in shape, ready for another incident
make demo-down                      # deletes the cluster and the demo's working files
```

The demo also runs an Intendant ([spec 10](docs/specs/10-intendant.md)), which surveys the scenery and proposes what the demo's Map lacks. It surveys on each new Map revision and on demand: create a `TakeCareSurvey` naming it (`intendantRef: {kind: TakeCareIntendant, name: intendant}`), then read `kubectl -n takecare-system get takecaresurveys` and the survey's status. The first proposals are in its status, the full set in the ConfigMap that `status.proposalsConfigMap` names. After the import, the Intendant's agent reads the cluster and the runbooks and adds what a listing cannot see (dependencies, owners, runbooks); its proposals carry the source `Agent`. Each survey with proposals is also posted as a digest (counts and keys) to the review destination, in Slack or in the report server's log. [`docs/how-to/review-proposals.md`](docs/how-to/review-proposals.md) shows how to review the proposals and turn them into a Map pull request.

And it runs a Kiné ([spec 11](docs/specs/11-kine.md)) at `Apprentice`: two minutes after the Doc's investigation ends, it reviews the incident against TakeCare's history, the post-mortems, the runbooks and the support tickets, and records in the review's status the root cause, whether the incident happened before, and the earlier corrective actions still undone. `make demo-verdict` prints it after the diagnosis; `kubectl -n takecare-system get takecarereviews` lists the reviews. At `Apprentice` nothing is posted. `make demo-bench-kine N=5` runs its bench at `Practitioner` with a real model (see `test/bench/README.md`).

And a Mécano ([spec 12](docs/specs/12-mecano.md)) at `Apprentice`: `make demo-maintenance` asks it to take stock of `demo-apps`, comparing what runs with what a demo Git repository declares (an HPA on a removed apiVersion, cert-manager out of support, an image behind what runs) and with the end-of-support dataset shipped with the release. The repository and a fake forge run in the cluster, over HTTPS with a CA `make demo-up` makes; nothing reaches a real forge. `make demo-bench-mecano N=5` runs its bench at `Practitioner` with a real model (see `test/bench/README.md`).

And a Pisteur ([spec 17](docs/specs/17-pisteur.md)) at `Apprentice`, which sweeps the demo's agent platform every five minutes and calls no model; `kubectl -n takecare-system get takecarepisteur main -o yaml` shows its findings.

The demo runs no Coach by itself, but it plays a peak for one ([spec 19](docs/specs/19-coach.md)): `make demo-scenario SCENARIO=peak-ceiling`, then `make demo-incident`, 15 minutes of load on a service whose autoscaler and quota stand in the way. `make demo-bench-coach N=5` creates a Coach, plays that peak and scores its reviews with a real model (see `test/bench/README.md`).

The Guide is not part of the default demo: `make demo-bench-guide N=5` sets up its Rope and a test issuer on the demo cluster and asks its questions through the Rope, as a team's assistant ([the Guide](docs/how-to/guide.md#its-bench)).

`DEMO_IMAGES=build` builds the images from this tree and imports them into the cluster. Without it, `demo-up` pulls the images of the version the charts name, the latest release, from the registry. A second `make demo-up` changes nothing and takes seconds. With `TAKECARE_SLACK_BOT_TOKEN` and `TAKECARE_SLACK_ONCALL_CHANNEL` (and optionally `TAKECARE_SLACK_REVIEW_CHANNEL`), diagnoses are posted to Slack; without them they go to the report server's log, and `make demo-verdict` reads them from the investigation. `make demo-bench N=5` runs the accuracy bench on the ongoing incident (see `test/bench/README.md`).

Prerequisites from a checkout: Docker with at least 6 GiB of memory (the stack uses about 4 GiB idle and up to 4.89 GiB during the Guide's bench, the heaviest, measured on k3d with Grafana's dashboards and the Intendant's agent pass), k3d, kubectl, make; Helm 4 is downloaded by the Makefile.

The demo caps each role's route to its model at 2,000,000 tokens an hour (`ranger.caps.models` in `charts/takecare/values-demo.yaml`), so that a run the engine cannot cancel stays bounded; the benches stay far below it.

## Documentation

| Document | Content |
|---|---|
| [`docs/specs/00-vision-milestone-1.md`](docs/specs/00-vision-milestone-1.md) | Vision, principles, scope and exit criteria of milestone 1 |
| [`docs/specs/01-platform.md`](docs/specs/01-platform.md) | `TakeCarePlatform`, the core: models, gateway, observability; production vs demo |
| [`docs/specs/02-doc.md`](docs/specs/02-doc.md) | `TakeCareDoc` and `TakeCareInvestigation`: alert intake, kagent agent, tools by level, publishing, cost, traces |
| [`docs/specs/03-demo.md`](docs/specs/03-demo.md) | Demo mode and `TakeCareDemo`: the `proxy-timeout` scenario, `make demo-*` |
| [`docs/specs/04-quality-ci.md`](docs/specs/04-quality-ci.md) | Layout, tests, accuracy bench, CI, definition of done |
| [`docs/specs/05-connectors.md`](docs/specs/05-connectors.md) | `TakeCareConnector` and add-ons: MCP servers behind the gateway, tool classes |
| [`docs/specs/06-role-model.md`](docs/specs/06-role-model.md) | The role model: agents, guardrails, exercises; triggers, records and `RunStatus`; concept → build mapping |
| [`docs/specs/07-role-sheets.md`](docs/specs/07-role-sheets.md) | One page per role of the concept |
| [`docs/specs/08-map.md`](docs/specs/08-map.md) | The Map: ontology, entries, storage in the customer's Git, the `map` connector |
| [`docs/specs/09-ranger.md`](docs/specs/09-ranger.md) | The Ranger: the same rules for every agent through the gateway (masking, filtering, budgets, allowed models), its Markers by level |
| [`docs/specs/10-intendant.md`](docs/specs/10-intendant.md) | The Intendant: the survey, discovery through the connectors, proposals for the Map, the inventory of agents and connectors |
| [`docs/specs/11-kine.md`](docs/specs/11-kine.md) | The Kiné (shipped in 0.5.0): reviews after each incident, recurrences and corrective actions tracked across reviews, the `history` connector |
| [`docs/specs/12-mecano.md`](docs/specs/12-mecano.md) | The Mécano (shipped in 0.6.0): the inventory of what runs live and what Git declares, drift, end of support, and at `Practitioner` the upgrade plan as a draft pull request, the product's first write |
| [`docs/specs/13-tui.md`](docs/specs/13-tui.md) | The TUI: the `takecare` command (init, status, review, discover, validate, verdict, pause, resume, training, completion, guide): it reads the cluster, works on files and a local commit in the user's Git, and writes only a person's own actions (ADR 0023) |
| [`docs/specs/14-scenarios.md`](docs/specs/14-scenarios.md) | Scenarios (draft): one format for the demo, the benches and the training ground |
| [`docs/specs/15-psy-homologation.md`](docs/specs/15-psy-homologation.md) | The Psy for 1.0: scoring grids, a calibrated judge, test grounds, homologation and the release gate |
| [`docs/specs/15b-psy-kind.md`](docs/specs/15b-psy-kind.md) | The Psy in the customer's cluster for 1.0: the `TakeCarePsy` kind samples the roles' runs and scores them on their grids' live criteria with the calibrated judge, flags drift and never acts |
| [`docs/specs/16-guide.md`](docs/specs/16-guide.md) | The Guide (lead-climber mode shipped in 0.7.0): lead climber through the Rope, full mode in the `takecare` command (Slack after 1.0), the Bib, the conversation record and the bench; lot G6, the Bib of TakeCare's own agents (ADR 0030, shipped in 0.9.0) |
| [`docs/specs/17-pisteur.md`](docs/specs/17-pisteur.md) | The Pisteur: vulnerability management, model-free checks of the agent platform at Apprentice from 0.8.0, the watch of advisories on the agent platform planned for 0.14.0 (ADR 0040), attacks on a copy of an agent from Practitioner |
| [`docs/specs/18-base-camp-list.md`](docs/specs/18-base-camp-list.md) | The base camp's equipment list (shipped in 0.9.0): the MCP servers and instructions an agent may be equipped with, pinned in the customer's Git, applied by the operator, proposed by the Intendant |
| [`docs/specs/19-coach.md`](docs/specs/19-coach.md) | The Coach: peak readiness on Kubernetes, at Apprentice from 0.10.0, past peaks replayed and next peaks projected from a deterministic collector, the Plan and the floor the Nutri never goes below |
| [`docs/specs/20-nutri.md`](docs/specs/20-nutri.md) | The Nutri: Kubernetes cost control, Apprentice in 1.0, requests against usage and forgotten resources from a deterministic collector, in quantities and priced by OpenCost when bound, against the Ration and above the Coach's floor |
| [`docs/how-to/takecare-command.md`](docs/how-to/takecare-command.md) | The `takecare` command: install, the rights it reads and acts with, `init`, `status`, `discover`, `review`, `validate`, `verdict`, `pause`, `resume`, `training`, `completion`, `guide` and `version` |
| [`docs/how-to/guide.md`](docs/how-to/guide.md) | The Guide: the Rope, what your network must allow, its bench |
| [`docs/how-to/pisteur-findings.md`](docs/how-to/pisteur-findings.md) | The Pisteur's findings: running it, reading your namespaces, its blind spots, and how to close each of its 15 checks |
| [`docs/how-to/equipment-list.md`](docs/how-to/equipment-list.md) | The equipment list: writing a first one in `Audit`, reading what `Enforce` would leave out, switching, and the Intendant's proposals |
| [`docs/how-to/coach-connectors.md`](docs/how-to/coach-connectors.md) | Binding a Coach's connectors: one for `metrics`, another for the other slots |
| [`docs/how-to/review-proposals.md`](docs/how-to/review-proposals.md) | Reviewing the Intendant's proposals and turning them into a Map pull request |
| [`docs/spikes/001-kagent-doc-engine.md`](docs/spikes/001-kagent-doc-engine.md) | Spike 001: can kagent run the Doc as well as HolmesGPT? |
| [`docs/specs/90-agent-output-localization.md`](docs/specs/90-agent-output-localization.md) | Localized agent output (deferred) |
| [`docs/adr/`](docs/adr/) | Architecture decisions |
| [`docs/release.md`](docs/release.md) | Releasing: the tag, what the release workflow publishes, the checks after, fixing forward |
| [`docs/licensing.md`](docs/licensing.md) | License rules: SPDX headers, provenance of copied code, allowed dependency licenses |
| [`AGENTS.md`](AGENTS.md) | How to work on this repository: ground rules, conventions, known pitfalls |

## Development

```bash
make help        # every target
make generate    # deepcopy, CRDs, RBAC manifests
make chart-sync  # copy the CRDs and the pinned versions into the charts
make lint        # golangci-lint, shellcheck, markdownlint, SPDX headers
make chart-docs  # regenerate the charts' README value tables (helm-docs)
make chart-lint  # chart drift checks (CRDs, pins, READMEs) + helm lint, both charts, both profiles
make chart-template  # render both profiles, validate with kubeconform
make test        # unit + golden + envtest + chart tests
make licenses    # dependency license check, regenerates NOTICE
make gitleaks    # secret scan
make vulncheck   # known vulnerabilities the Go code calls (govulncheck)
make chart-scan  # misconfigurations of the rendered charts (Trivy), against hack/chart-scan/triage.txt
make docker-buildx   # operator image, amd64 + arm64
```

Prerequisites: Go (version in `go.mod`), Docker, make. Every pinned version lives in [`hack/versions.env`](hack/versions.env); the linters run from pinned images, the Go tools, Helm 4, kubeconform and Trivy are installed into `./bin` (Helm runs with its own repository config there, never yours).

The charts live in [`charts/`](charts/) ([Installation](#installation) says the order). `values-prod.yaml` is the template a customer fills, every value to set marked `# REQUIRED`; `values-demo.yaml` is complete.

## How we work

Specs and decisions are written and reviewed before the code. Every spec leads to a PR, reviewed before merging. A decision that changes gives a new ADR, never a rewrite of the old one. Everything in this repository is written in English; only the role names keep their French flavour.

## Contributing

Contributions are welcome. [`CONTRIBUTING.md`](CONTRIBUTING.md) explains the development environment, the conventions, the DCO sign-off and how a pull request is reviewed; [`AGENTS.md`](AGENTS.md) is the rulebook. Issues labelled [`good first issue`](https://github.com/Agaetis-IT/takecare-agents/labels/good%20first%20issue) are a good place to start. Report a vulnerability privately, as [`SECURITY.md`](SECURITY.md) explains. Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

## License

Apache License 2.0, copyright Agaetis: see [`LICENSE`](LICENSE).
Third-party notices are in [`NOTICE`](NOTICE); the rules that keep the provenance clean (SPDX headers, copied code, no strong copyleft) are in [`docs/licensing.md`](docs/licensing.md).

---

<p align="center"><i>Like a cairn on the trail, our agents mark your way.</i><br>
TakeCare Agents by <a href="https://www.agaetis.fr">Agaetis</a></p>
