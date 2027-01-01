# Equipping the roles from the equipment list

The equipment list says what may equip an agent: the MCP servers, each by the digest of its tool set, and TakeCare's instructions, by the digest of each role's instruction set ([spec 18](../specs/18-base-camp-list.md), [ADR 0029](../adr/0029-equipment-list-kind-and-tool-set-digest.md)). It is one cluster-scoped `TakeCareEquipmentList` named `main` (short name `tcequipment`), kept in your Git and applied by your GitOps. The operator reads it and writes only its status.

**Without a list nothing is filtered.** Every role is equipped as before: every bound connector and the instructions the operator carries. The platform's `EquipmentList` condition says `NoList`.

## 1. Write a first list in Audit

`Audit`, the default, equips every role as without a list and only reports what `Enforce` would leave out. Start there:

```yaml
apiVersion: takecare.agaetis.fr/v1alpha1
kind: TakeCareEquipmentList
metadata:
  name: main
spec:
  enforcement: Audit
  mcpServers:
    - name: kubernetes
      addon: kubernetes                     # a TakeCare add-on, by its name in the chart
      toolsDigests: ["sha256:<64 hex>"]
    - name: tickets
      url: https://tickets.example.com/mcp  # a server of yours, as its TakeCareConnector names it
      toolsDigests: ["sha256:<64 hex>"]
  instructions:
    - role: Doc
      digests: ["sha256:<64 hex>"]
```

Where the digests come from:

- **The instructions and the add-ons of the demo profile**: `config/equipment/digests.yaml` at the release's tag.
- **Any other add-on or server**: the connector's own `status.toolsDigest`, which the operator writes after discovering its tools:

  ```bash
  kubectl -n takecare-system get takecareconnectors \
    -o custom-columns=NAME:.metadata.name,DIGEST:.status.toolsDigest
  ```

An entry holds up to four digests, so that an old and a new tool set can be listed together.

Rather than writing it by hand, you can let the Intendant propose it and accept its proposals with `takecare review` (below). `takecare validate --equipment base-camp/equipment.yaml` checks a file offline, with the CRD's schema and CEL rules and the operator's own checks, before a commit or in your CI.

### The Intendant's proposals and `takecare review`

At each survey, the Intendant's operator code (no model) compares the list with the connectors of its namespace, report connectors included, and with the instruction sets of the role kinds that have a resource there. It proposes:

- `Add`: a connector no entry names, with its tool-set digest; a role kind's instruction set with no entry.
- `Update`: a server whose tool-set digest changed, or a role kind whose entry lacks the digest this operator carries. The new digest is appended; the evidence names the tools added, removed and changed, by name only. When an entry already holds four digests, the oldest one nothing uses is dropped; when all four are in use, the proposal is marked `entryFull` and cannot be accepted until you free a digest.
- `Remove`: an entry no connector names, or a digest nothing uses, found unused by two surveys in a row.

The survey shows the first 20 in its status and keeps the full set in a ConfigMap of its own:

```bash
kubectl -n takecare-system get takecaresurvey <survey> -o jsonpath='{.status.equipmentProposals}'
```

A list that does not validate gives no proposal; the survey's `equipment` layer says why. Then, in your Git working copy:

```bash
takecare review                                              # Map proposals first, then the equipment's
takecare review --accept <id,...> --equipment-file base-camp/equipment.yaml
```

`review` writes the file only if the resulting list validates, keeps its comments, creates a missing file in `Audit`, never changes `enforcement`, and commits it on a local branch: push and merge it through your own flow. See [the `takecare` command](takecare-command.md#takecare-review).

## 2. Read what Enforce would leave out

```bash
kubectl get takecareplatform main -o jsonpath='{.status.conditions[?(@.type=="EquipmentList")]}'
kubectl -n takecare-system get takecaredocs,takecarekines,takecaremecanos,takecarecoaches,takecareguides,takecareintendants \
  -o jsonpath='{range .items[*]}{.kind}/{.metadata.name}: {.status.conditions[?(@.type=="Equipped")].reason} {.status.conditions[?(@.type=="Equipped")].message}{"\n"}{end}'
```

Under `Audit`, a role with a piece the list does not hold says `AuditWouldRefuse` and names each piece and its reason:

| Reason | What it means | What to do |
|---|---|---|
| `NotListed` | no entry names the connector's add-on or URL | add an entry |
| `DigestNotListed` | the entry exists, the server's tool set is not one it holds; both digests are named | review the new tool set, add its digest |
| `NotDiscovered` | the connector has no tool-set digest yet | wait for its discovery; check that the connector is `Ready` |
| `NotPinnable` | the server's tool set cannot be pinned (spec 18 §3.2) | see the message |
| `InstructionsNotListed` | the role's instruction set is not listed; the digest needed is named | add it under the role's kind |

Each role also emits one Warning event when it becomes refused and one `EquipmentAccepted` event when it is equipped again. The gauge `takecare_equipment_refused{kind, piece}` counts the roles with a piece left out.

## 3. Switch to Enforce

Once nothing would be refused, set `enforcement: Enforce` in a pull request. Under `Enforce`:

- **A connector left out is treated as not bound.** Its tools are not given to the agent, and the role's own MCP route and call policies to it are pruned, as for an unbound connector. No other object is removed. A route the operator's own code also reads (the Intendant's import, the Mécano's collection) stays, with only the operator's tools on its allow-list. The Coach's `metrics` connector, which the operator alone reads, is never left out; its reviews name a `cluster` connector left out among their blind spots, any other one is named only in the Coach's `ConnectorsReady` and `Equipped` conditions, and a Coach left without any `cluster` connector is not `Ready`.
- **Instructions left out hold the role.** Its agent is not rendered again, and `Ready` (for the Guide and the Intendant, `EngineReady`) goes False with reason `InstructionsNotListed`. The Doc's, Kiné's and Mécano's runs wait `Queued`. The Coach creates no planned review meanwhile: `status.pendingTrigger` says that one is due, and one planned before a peak is lost once the peak has ended. A review already created, or asked on demand, waits `Queued`. So list the Coach's digest before its next peak. A Guide turn fails with "the Guide is not ready to answer", and the Intendant's survey runs its import without the agent pass. Listing the digest resumes the role with no restart.

## 4. What un-equips a role under Enforce

The list pins what was reviewed, so a change on the server's side un-equips the roles bound to it until the list catches up:

- **Recreating a connector** clears its digest: the roles bound to it are un-equipped (`NotDiscovered`) until its discovery reads its tools again and finds a digest the list holds.
- **A server whose tool set changes**, after an add-on's upgrade or a new tool for one, gets a new digest: the roles bound to it are un-equipped (`DigestNotListed`, naming the old and the new digest) until the new digest is listed.
- **Each re-equipping rolls the agent.** When a connector is left out or equipped again, the role renders its agent anew, and the engine replaces the agent's pod. A new run is sent only once the engine runs the new rendering: the operator waits up to five minutes, never past the run's deadline. A run that is still not sent then fails, saying that the engine did not run the agent's current rendering in time. A send that gets no answer, from an old pod still routed to for one, is looked up after a short wait and, when the engine took no task, sent once more, never a third time.
- **A run already `Running` is held, not cut.** The role does not render its agent again until the run ends. The pruning, though, is immediate: the run loses the left-out connector's tools at its next call to them, since the route that call takes is gone.

To change a server without un-equipping anyone, list its new digest beside the old one first, then change the server, then remove the old digest.

## 5. Upgrade TakeCare under Enforce

Each release may change the instruction sets' digests and the add-ons' tool sets. Upgrade `takecare-crds` first: the older CRD refuses a list naming a role it does not know. Then, before upgrading `takecare`, add the new release's digests from its `config/equipment/digests.yaml` to the list, beside the old ones. Then upgrade `takecare`, then remove the old digests. Upgrading `takecare` first holds every role whose instruction set changed, and leaves out every add-on whose tool set changed, until the list is updated.

The instructions of a role kind that is new in the release go in after `takecare`, once the new operator runs, and before you create that role: no install has one yet, so nothing needs the digest earlier. Listed before, they have no effect on what equips the roles, but the operator still running does not know that role kind and shows the list `Ready` False, reason `Invalid`, until the new one takes over (an Intendant's survey gives no equipment proposal meanwhile). From 0.9.x to 0.10.0, that gives this order:

1. Upgrade `takecare-crds`.
2. Add the `prometheus` add-on's new digest to the list, beside the old one.
3. Upgrade `takecare`, and wait for the new operator to run.
4. Add the Coach's digest (role `Coach`), then create your Coach, if you want one. Added at step 2, it makes the 0.9.x operator say "instructions Coach: not a role kind of the list".
5. Remove the `prometheus` add-on's old digest.

The add-on digests of `digests.yaml` hold only for the demo profile. An install whose add-on values differ takes them from a staging cluster with the same values. Otherwise, it opens an Audit window: set `enforcement: Audit`, upgrade, list the digests the roles' `Equipped` conditions name, then set `Enforce` again.

## 6. Stop filtering

Set `enforcement: Audit` to report only, or delete the list: at the next reconcile, every role is equipped as without a list.
