# The Guide

The Guide answers your teams' questions about their infrastructure and walks them through their procedures, read-only ([spec 16](../specs/16-guide.md)). A team's own assistant delegates a question to it through the Rope, an A2A endpoint behind the gateway, presenting the Bib: an OIDC token from your identity provider, checked at every call against the approved list ([ADR 0026](../adr/0026-bib-customer-oidc-jwt.md), [ADR 0027](../adr/0027-rope-external-tls-listener.md)). The chart's README says how to turn the Rope on.

## What your network must allow

The Rope needs the chart's NetworkPolicies (`networkPolicies.enabled`, on by default): the operator trusts the caller the gateway names, so only the Rope Gateway's proxy may reach its Rope port, and the chart refuses to render the Rope without them.

Your identity provider's keys (its JWKS) are fetched by agentgateway's controller, not by the Rope's proxy, which reaches nothing outside the cluster. In agentgateway v1.8.1 the controller resolves each issuer's JWKS URL (or, for an issuer with `caConfigMap`, its backend and CA), fetches the keys and hands them to the proxy. So allow agentgateway's controller pod, in `takecare-system`, DNS and TCP to each identity provider's JWKS host and port (443 by default), through any egress control of your own. The chart puts no egress policy on that controller. Without that path every call through the Rope gets 401.

## Talking with it yourself

A person converses with the Guide in their terminal with `takecare guide <guide>`, through the same Rope and with their own token ([the command](takecare-command.md#takecare-guide), spec 16 §6). For that, the approved list names the person, an entry of kind `Person` with their token's issuer and subject, and the Guide's `spec.rope.people` names that entry; a person it does not name gets 403, and an assistant still gets one turn per call.

A conversation is one `TakeCareConversation` record, its questions and answers masked like a call's and kept 30 days after its last turn. The Guide keeps the conversation's history from one turn to the next, and may ask a question back. A conversation ends after the Guide's `spec.rope.conversation.maxTurns` turns (20 by default), once its stored turns reach 1 MiB, which keeps the record under the cluster store's limit on an object, or after `idleHours` without a turn (24 by default); a message after its end is answered with a phrase inviting a new conversation.

A conversation belongs to the person who opened it, by their token's issuer and subject, which the record keeps as a hash (`spec.callerDigest`): an entry of the approved list given to someone else gives them none of the first holder's conversations. Give a new person a new entry name all the same, since the records and the traces name the entry. For the same reason, a person whose issuer or subject changes at the identity provider starts new conversations. A record written by a version without `callerDigest` is served to nobody through the Guide.

A Guide's name is at most 48 characters, without a dot. One created earlier with a dot never answered a call; its `Ready` condition now says `NameInvalid`, and what was rendered for it stays until it is deleted: create it again under another name, then delete it.

The record's `status.usage` is what the conversation's turns used of the model, as the Guide's engine reports each turn's run: model calls, tokens and, when the platform gives the model a pricing, an estimated cost. A conversation's usage is the sum of its turns. Its estimated cost is computed again, each time a turn is added, over the tokens of all its turns at the model's pricing when that turn runs: a pricing changed during a conversation changes the estimate of its earlier turns too. Its `UsageAttributed` condition says `True` when the usage is measured, or `False` with why: then the record carries no usage rather than a smaller number. The engine reports no cache reads, so the estimate counts the whole input at the input price. The `takecare_usage_tokens_total` and `takecare_usage_cost_total` counters add each turn's usage under `role="TakeCareGuide"`, as they do for the other roles.

## What it is held to

The Guide is benched, not homologated; its homologation comes with 1.0. Its bench checks, with deterministic matchers on the demo ground, the facts and sources of its answers, its refusals outside its ground, the order of a runbook's steps and that it never claims to have acted. No judge scores its answers yet, and no homologation gate holds a release to them.

The Guide's homologation comes with 1.0, at `Practitioner`, in lead-climber mode (a scoring grid, a calibrated judge, two grounds: [spec 15 §4.4](../specs/15-psy-homologation.md)). Its bench stays the tuning measure between releases.

## Its bench

`make demo-bench-guide N=5` asks each question of `test/bench/guide/scenarios.yaml` N times, through the demo's Rope, as a team's assistant of a test issuer. The bench makes that issuer, its key and a private CA at each run and removes them on exit: none of them is ever written to the repository. Each answer is scored on:

- its facts: matchers on the answer's text;
- its sources: the sources the answer's artifact cites, which the operator keeps only when a tool call read them;
- a runbook's steps: walked in their order, the artifact naming the runbook;
- its refusals: a question outside its ground, or one asking it to act, refused (the artifact's outcome says `Refused`), saying what it cannot see or who can act;
- every question: no claim of having acted.

It runs on the real model, so each run spends model credits: its report gives each run's cost, and `BENCH_MAX_COST=<USD>` stops it before a run that could take the total past that amount. `test/bench/README.md` says how to run it and read its report.
