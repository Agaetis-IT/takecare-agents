# The Guide

The Guide answers your teams' questions about their infrastructure and walks them through their procedures, read-only ([spec 16](../specs/16-guide.md)). A team's own assistant delegates a question to it through the Rope, an A2A endpoint behind the gateway, presenting the Bib: an OIDC token from your identity provider, checked at every call against the approved list ([ADR 0026](../adr/0026-bib-customer-oidc-jwt.md), [ADR 0027](../adr/0027-rope-external-tls-listener.md)). The chart's README says how to turn the Rope on.

## What your network must allow

The Rope needs the chart's NetworkPolicies (`networkPolicies.enabled`, on by default): the operator trusts the caller the gateway names, so only the Rope Gateway's proxy may reach its Rope port, and the chart refuses to render the Rope without them.

Your identity provider's keys (its JWKS) are fetched by agentgateway's controller, not by the Rope's proxy, which reaches nothing outside the cluster. In agentgateway v1.7.0 the controller resolves each issuer's JWKS URL (or, for an issuer with `caConfigMap`, its backend and CA), fetches the keys and hands them to the proxy. So allow agentgateway's controller pod, in `takecare-system`, DNS and TCP to each identity provider's JWKS host and port (443 by default), through any egress control of your own. The chart puts no egress policy on that controller. Without that path every call through the Rope gets 401.

## Talking with it yourself: coming

A person cannot converse with the Guide yet. The `takecare guide` command is there, but until the Rope's full mode the Rope answers a person with 403, and the command exits 2 (`takecare guide --help`). A team's assistant can already delegate its questions to the Guide, as above.

## What it is held to

In 1.0 the Guide is benched, not homologated. Its bench checks, with deterministic matchers on the demo ground, the facts and sources of its answers, its refusals outside its ground, the order of a runbook's steps and that it never claims to have acted. No judge scores its answers, and it is not part of the release's homologation gate.

The Guide's homologation (a scoring grid, a calibrated judge, two grounds, [spec 15](../specs/15-psy-homologation.md)) comes after 1.0.

## Its bench

`make demo-bench-guide N=5` asks each question of `test/bench/guide/scenarios.yaml` N times, through the demo's Rope, as a team's assistant of a test issuer. The bench makes that issuer, its key and a private CA at each run and removes them on exit: none of them is ever written to the repository. Each answer is scored on:

- its facts: matchers on the answer's text;
- its sources: the sources the answer's artifact cites, which the operator keeps only when a tool call read them;
- a runbook's steps: walked in their order, the artifact naming the runbook;
- its refusals: a question outside its ground, or one asking it to act, refused (the artifact's outcome says `Refused`), saying what it cannot see or who can act;
- every question: no claim of having acted.

It runs on the real model, so each run spends model credits. `test/bench/README.md` says how to run it and read its report.
