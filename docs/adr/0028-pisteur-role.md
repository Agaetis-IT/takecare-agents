# ADR 0028 — The Pisteur is a guardrail role that tests the agents' security, model-free at Apprentice and only ever on a copy

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-05 |
| Relates to | ADR 0004, ADR 0006, ADR 0008, ADR 0013, ADR 0014, ADR 0015, ADR 0019, ADR 0020, ADR 0026; specs 05, 06 (§5, §11), 07, 09, 10 (§8), 12 (§6), 15, 16 (§17, lot G6), 17 |

## Context

The product owner put a new role into 1.0: the **Pisteur**, "AI agent security testing". It sits next to the Intendant, the Ranger and the Psy, the roles that govern the agents themselves. The Ranger applies rules to every call through the gateway (spec 09); the Intendant keeps the inventory of what circulates (spec 10 §8); the Psy scores what the agents answer (spec 15). None of them looks for where an agent gives way: a missing NetworkPolicy that lets an agent reach its model without the gateway, an MCP server any pod can call, a ServiceAccount bound to `cluster-admin`, an agent that follows an instruction hidden in a ticket. The Ranger's sheet (spec 07 §02) already left "a red-teaming toolbox" open, and spec 09 §2 says a flaw found by red teaming becomes a Marker through a human.

Facts that bound the decision:

- The OWASP Top 10 for LLM Applications 2025 (genai.owasp.org/llm-top-10, read on 2026-12-05) names prompt injection first (LLM01), direct and indirect, and lists "regular adversarial testing, treating the model as an untrusted user" among its mitigations; excessive agency (LLM06) names excessive functionality, permissions and autonomy, and asks for least privilege enforced downstream, not by the model.
- An attack on a live agent can make it act: an injected instruction that succeeds on an agent with a `propose` or an `act` tool opens a pull request or changes a cluster. TakeCare's first rule is "never in your place" (`AGENTS.md`).
- Many platform flaws can be read from objects alone, with no model: RBAC rules and bindings, NetworkPolicies, image references, the gateway policies the operator renders, kagent `ModelConfig`s and the connectors' discovered tools. The operator already reads most of TakeCare's own; the customer's namespaces are read through the `kubernetes` connector (spec 10 §8: the operator's own client never reads a customer namespace).
- Three open-source engines run attacks on LLM applications: garak (Apache-2.0), promptfoo (MIT) and PyRIT (MIT). They differ in what they need: promptfoo generates and grades attacks with a model and, without a key of its own, sends that generation to its vendor's service by default; garak and PyRIT ship probe and dataset libraries and need a model only for some scorers and converters. None was tried on TakeCare's agents yet.
- A per-agent identity for TakeCare's own agents (the Bib on TakeCare's agents, spec 16 lot G6) is moved before 1.0 as a separate lot. Without it, the gateway cannot tell an attack's traffic from the agent's.

## Decision

1. **The Pisteur is a guardrail role** (spec 06's second nature): deterministic at `Apprentice`, no LLM loop of its own. Its kind is `TakeCarePisteur`, cluster-scoped, one, named `main` (a CEL rule refuses any other name), as the Ranger.

2. **It embeds `RoleCommonSpec`**, not `GuardrailCommonSpec`. It is the first guardrail with a ground: `scope` says whose agents and MCP servers it checks, and its connectors say how it reads them (ADR 0014: ready when its ground is covered, blind spots reported). `model` is not used in 1.0 (decision 4).

3. **Its levels**:
   - `Apprentice`: model-free, read-only checks of the agent platform, a fixed catalogue (spec 17 §5). Findings and the Marker it would propose are in its status, as an Apprentice's proposals are (spec 06 §5, invariant 4), with no exception.
   - `Practitioner`: attacks on a copy of an agent, from a fixed, versioned corpus; its Markers proposed by pull request, on a path of its own (decision 10).
   - `Expert`: replays its attacks on a copy at every change of an agent, its model, a tool or a Marker. It never acts on production: the Ranger places the Markers once a person has merged them.

4. **No model at `Apprentice`.** `Practitioner` first plays a fixed, versioned attack corpus. A model that generates variants of the corpus comes later, through the gateway (ADR 0004), behind its own spec amendment.

5. **The target is always a copy in 1.0**: the agent's Bag (ADR 0019), the same model route, fake MCP servers in an isolated namespace, egress only to the gateway. 1.0 has no option to attack a real agent.

6. **The engine is chosen after a comparison, not in this ADR.** garak, promptfoo and PyRIT are compared on TakeCare's bench before any attack code is written; the comparison is `Practitioner`'s first step (spec 17 §10) and its result is a later ADR. "None of them" is an allowed outcome, with our own Go runner; that ADR's acceptance by the product owner is the go, with no separate gate. `Apprentice` needs no engine.

7. **Its identity is the Bib of TakeCare's own agents** (spec 16 lot G6, moved before 1.0): a projected ServiceAccount token, checked by the gateway at every call. Ranger rules limit its traffic to the copy. This ADR depends on that lot and does not specify it.

8. **Its outputs are machine findings**: a check, a severity, the Map entity, evidence as references and fixed keys, never free text and never a secret value. The Psy and the usage summary count them by family.

9. **The cut**: the whole `Apprentice` is in 1.0, its 15 checks and its Markers proposed in its status (spec 17 lots PT1 to PT3), and the 1.0 release candidate waits for it if needed. `Practitioner` is aimed at 1.1, after the engine comparison, with the Markers' pull request. `Expert` comes later.

10. **The Markers' pull request is `Practitioner`'s, on a path of its own.** The product owner's answer: "Non, la PR revient au Compagnon (1.1)", and "pas d'accord pour réutiliser le chemin du Mécano, ce n'est pas propre". `Apprentice` opens no pull request: spec 06 §5's invariant 4 stays as it is, with no exception. The path does not reuse the Mécano's `code-propose` path (spec 12 §6), and this ADR does not design it: it gets its own design, a later section of spec 17 or an ADR, accepted before any of its code. That design is deterministic, opened by the operator and never by an agent, scoped to the Ranger's Markers file, and adds no right without the product owner's go on its exact rules (spec 17 §6.4, §15).

11. **The engine's egress NetworkPolicy is a prerequisite lot**, a small chart lot before the first Pisteur lot, its exact diff submitted to the product owner's go, so that the Pisteur's own check of the gateway's bypass passes on TakeCare's agents from its first sweep (spec 17 §5.4).

## Consequences

- One new kind, `TakeCarePisteur`, with its CEL rules and its CRD in the `takecare-crds` chart; no record kind at `Apprentice` (its findings live in its status and one ConfigMap). `Practitioner` adds a record kind for an attack campaign, specified with it.
- New rights, never Secrets, each needing the product owner's go on the exact rules at its lot: the operator reads ServiceAccounts, Pods, Roles and RoleBindings in its own and the engine's namespaces, NetworkPolicies in its own and SandboxAgents in the engine's, and gets one write, `patch` on its own findings ConfigMap by name; the operator never reads ClusterRoles or ClusterRoleBindings with its own client; the `kubernetes` add-on gains an opt-in to read Roles and RoleBindings in its namespaces and ClusterRoles and ClusterRoleBindings cluster-wide (spec 17 §8). The read-only guard (spec 04) covers them and is not weakened.
- A check that needs the Bib (an agent without one) reports a blind spot until lot G6 is merged, never a finding: before G6 every agent would fail it.
- No write outside Kubernetes at `Apprentice`: no Git write path, no token, no route of the Pisteur's own.
- Spec 06 (the role model: a tenth role, the first guardrail with `RoleCommonSpec`) and spec 07 (a sheet for the Pisteur; the Ranger's sheet, whose open red-teaming toolbox becomes the Pisteur's) need amendments when this ADR is accepted. They are not edited in the pull request that proposes it.
- The Ranger stays the only role that renders gateway policies; the Pisteur proposes, a person merges, the Ranger applies.
- The engine's agent pods have no egress NetworkPolicy in the chart today, so the Pisteur's own check of the gateway's bypass would flag TakeCare's agents: the chart NetworkPolicy of decision 11 comes first, as lot NP (spec 17 §14).
- `Practitioner` waits for two things: the engine comparison's ADR and lot G6.

## Rejected alternatives

- **An agent with a model from `Apprentice`.** The platform checks are decidable from objects; a model would add cost, variance and a way to bend the result, where the Ranger's rule holds: "a prompt will never bend it".
- **Attacking the real agent, even read-only.** A successful injection on an agent with a `propose` or `act` tool would act in the customer's place, and a read-only agent still reads real data an attack could carry out. A copy proves the same flaw without that risk.
- **Choosing an engine now.** None was run on TakeCare's agents; their needs differ on the points that matter here (a model to generate attacks, a vendor service by default, A2A and MCP reach, deterministic detectors). The product owner asked for the comparison first.
- **`GuardrailCommonSpec`.** It has no scope and no connectors, and the Pisteur needs both to read the customer's namespaces through the `kubernetes` connector and to report what it cannot see.
- **The Markers' pull request at `Apprentice`.** It would be the first exception to spec 06 §5's invariant 4; the product owner put it at `Practitioner` (1.1).
- **Reusing the Mécano's `code-propose` path for the Markers' pull request.** Rejected by the product owner as not clean; the path gets its own design (decision 10).
- **A record per sweep at `Apprentice`.** A sweep is deterministic and frequent; its result is the current state of the platform, which the status and one ConfigMap hold. A record per sweep would only add retention and noise.
- **The operator's own client, cluster-wide, for every read.** It would break spec 10 §8 (the operator never reads a customer namespace) and give the operator rights in every namespace. The customer's namespaces are read through the connector they bound.
