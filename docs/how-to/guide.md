# The Guide

The Guide answers your teams' questions about their infrastructure and walks them through their procedures, read-only ([spec 16](../specs/16-guide.md)). A team's own assistant delegates a question to it through the Rope, an A2A endpoint behind the gateway, presenting the Bib: an OIDC token from your identity provider, checked at every call against the approved list ([ADR 0026](../adr/0026-bib-customer-oidc-jwt.md), [ADR 0027](../adr/0027-rope-external-tls-listener.md)). The chart's README says how to turn the Rope on.

## What it is held to

In 1.0 the Guide is benched, not homologated. Its bench checks, with deterministic matchers on the demo ground, the facts and sources of its answers, its refusals outside its ground, the order of a runbook's steps and that it never claims to have acted. No judge scores its answers, and it is not part of the release's homologation gate.

The Guide's homologation (a scoring grid, a calibrated judge, two grounds, [spec 15](../specs/15-psy-homologation.md)) comes after 1.0.

## Its bench

`make demo-bench-guide N=5` asks each question of `test/bench/guide/scenarios.yaml` N times, through the demo's Rope, as a team's assistant of a test issuer. The bench makes that issuer, its key and a private CA at each run and removes them on exit: none of them is ever written to the repository. Each answer is scored on:

- its facts: matchers on the answer's text;
- its sources: the sources the answer's artifact cites, which the operator keeps only when a tool call read them;
- a runbook's steps: walked in their order, the artifact naming the runbook;
- a question outside its ground: refused, saying what it cannot see;
- every question: no claim of having acted.

It runs on the real model, so each run spends model credits. `test/bench/README.md` says how to run it and read its report.
