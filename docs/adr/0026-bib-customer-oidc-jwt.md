# ADR 0026 — The Bib of a caller is the customer's OIDC JWT, checked by the gateway at every call

| | |
|---|---|
| Status | Accepted |
| Date | 2026-12-03 |
| Relates to | ADR 0001, ADR 0004, ADR 0006, ADR 0008, ADR 0009, ADR 0019, ADR 0023, ADR 0027; specs 06 (§11), 07 (§01, §02, §06), 09 (§3, §4, §8), 10, 16 |

## Context

The Bib (le Dossard) is an agent's identity at the gateway (spec 06 §11). Until now it is the route: an agent is who its route's path says it is (ADR 0008), which holds because every caller is TakeCare's own, inside the administration cluster, behind NetworkPolicies. Spec 09 planned a per-agent identity for the Ranger's `Expert` and left it to "the Bib, later".

The Guide (spec 16) brings the first callers that are not TakeCare's, calling it through the Rope from outside the administration cluster: the teams' own assistants, in the lead-climber mode, and persons, in the full mode through the `takecare guide` command (spec 16 §6). A path cannot identify them. Each call must say who it comes from, the gateway must check it before anything runs, the customer must be able to remove a caller at once, and the record must say who asked.

Facts that bound the answer:

- agentgateway 1.7.0 (`AgentgatewayPolicy`, `traffic.jwtAuthentication`) validates a JWT per request: providers with an exact `issuer`, `audiences` (a non-empty list makes `aud` required), a JWKS fetched by URL (`jwks.remote.url`) and cached at least 5 minutes, `exp` required by default; `Strict` mode refuses a request without a valid token with 401; the token is removed before the backend unless `preserveToken`. Its `traffic.authorization` reads the claims in CEL (`jwt.sub`, `jwt.iss`); `Allow` refuses what no expression matches, with 403, and takes up to 256 expressions. A local rate limit has one rate (`requests`, `burst`, `unit`) and a `key`, a CEL expression for which each distinct value gets its own bucket with that rate; different rates need one conditional entry each (a CEL `condition` per entry), and both the `local` and the `conditional` lists hold at most 16 entries. Request transformations set headers from CEL.
- A2A 1.0 §7 asks a server to authenticate every request with credentials sent in headers, and its agent card declares an `openIdConnect` scheme by discovery URL (§4.5.5).
- Customers already run an OIDC identity provider for their people and workloads; their assistants already obtain tokens from it (client credentials, workload identity), and their people log in to it with its own login helpers.
- TakeCare has no authentication of its own (ADR 0023): no credential, no login and no identity store of its own; the operator has no Git client and reads Secrets only where a spec says so.
- kagent 0.10.6 sets static headers on its tool calls from a Secret (`headersFrom`) and propagates listed A2A headers (`allowedHeaders`); it does not obtain a short-lived token per call. A Bib on TakeCare's own agents would need one.

## Decision

1. **A caller's Bib is a JWT issued by the customer's OIDC identity provider.** TakeCare mints no token, stores no client secret and no signing key. The token travels in the `Authorization` header as a bearer token, on every call. An assistant obtains it from the provider as it already does; a person's Bib reaches the Rope from `takecare guide`, which runs the person's own token command and holds the token in memory only (spec 16 §6.1).

2. **Issuers and callers are entries of the approved list** (ADR 0019), applied by the customer's GitOps: an issuer is its exact `iss`, its JWKS URL (`https`), its discovery URL and the audience its tokens must carry for the Rope (required); a caller is an issuer, a subject and a required kind, `Assistant` (a team's assistant, served one turn per call) or `Person` (a person, served in conversations). A person appears in the list only as an issuer and a subject the customer's Git approves: TakeCare holds no credential, no login and no identity store for them. The request rate is not a caller's: it is set once per role (`TakeCareGuide.spec.rope.callerLimit`). A role names the callers it serves by name: the Guide its assistants in `TakeCareGuide.spec.rope.callers` and its persons in `TakeCareGuide.spec.rope.people`. The operator serves a caller by the kind of the entry the token matches, never by anything the client sends. Approval is a merged pull request, as for everything else in a Bag.

3. **The gateway checks the Bib at every call, on the route that receives it.** The role's controller renders, on that route: JWT authentication in `Strict` mode, one provider per issuer the role's callers use, with its audience and its JWKS URL; an `Allow` rule with one expression per caller, matching issuer and subject together; one local limit with the role's rate, keyed by issuer and subject (`jwt.iss + " " + jwt.sub`), so that every caller gets its own bucket at that rate and the policy stays one entry whatever the number of callers (a rate per caller would need one conditional entry per distinct rate, beyond agentgateway's 16 for a list of up to 64 callers); and a transformation that sets the caller's issuer and subject in request headers, replacing any value the client sent. A route with no resolved caller renders a rule that refuses every call. The check is the route's own policy: it is rendered at every level of the Ranger, as a role's tool allow-list is (spec 09 §3), and the Ranger can neither lower it nor is needed for it.

4. **The backend checks the identity again.** The operator, behind the route, accepts a call only from the gateway (NetworkPolicy), reads the caller from the headers the gateway set, and checks it against the approved list before it creates a record. A difference is refused and counted: the gateway's policy and the list are never trusted to agree.

5. **Revocation is a pull request, and tokens are short-lived.** Removing a caller from the list re-renders the `Allow` rule; its next call is refused, with no restart. The customer's identity provider issues short-lived tokens for these clients (15 minutes recommended), so that a token stolen before the removal, or an identity disabled at the provider, stops on its own. An urgent block outside Git is not added: the customer disables the client at its identity provider.

6. **Audit is by identity, everywhere it lands.** The gateway's access log carries the caller; the record names the caller in the approved list; the trace carries `takecare.caller`; refusals are counted. The token itself is never logged, stored or traced.

7. **The Bib covers external callers first.** In 1.0 it is checked on the Rope only. The Ranger's Identity Marker, the Bib on TakeCare's own agents, waits for a way to give each agent a short-lived token per call (a spike on kagent, then its own ADR); until then `LevelSupported` keeps saying so at the Ranger's `Expert` (spec 09 §3).

## Consequences

- The customer keeps identities where they already manage them; TakeCare adds no identity store, no secret and no token endpoint.
- The approved list gets its first shape (issuers and callers, spec 16 §8); skills and prompts join it additively later.
- The gateway must reach the customer's JWKS URL from the administration cluster (egress), and refreshes keys at least every 5 minutes: a key rotated at the provider is honoured within that delay.
- A caller whose provider cannot put a stable subject in its tokens cannot be a caller.
- Persons are listed one by one, within the list's bound on entries; entries by group claim are left after 1.0 (spec 16 §16).
- Specs change: spec 09 (§3: the Bib exists for external callers; §8: the Rope's callers are the first external agents with an identity), spec 10 §8 (the inventory lists the callers), spec 06 §11 (the Bib's row), spec 07 §01 (the Intendant does not hand the Bib of an external caller: the customer's provider does; the Intendant inventories it).
- Tests: the Bib's rendering by golden files; the chart smoke on the Rope Gateway proves 401 without a token, with a wrong audience and expired, 403 for an unlisted subject, a forged caller header replaced, a removed caller refused, the limit's 429 (spec 16 §14).

## Rejected alternatives

- **An API key per caller.** The gateway can check one (`apiKeyAuthentication`), but the key is a long-lived secret TakeCare would have to store, rotate and compare, in a Secret the operator reads: a secrets-handling change for each caller, a credential that does not expire, and an identity the customer's provider does not know.
- **A client certificate (mTLS) per caller.** Strong, and used for workload clusters (ADR 0016), but the customer must run a certificate authority for its assistants and distribute certificates to them, and assistants hosted by third parties rarely present one. The TLS listener would also have to terminate client certificates for every caller, where a JWT keeps the listener's TLS plain.
- **Tokens issued by TakeCare.** A token endpoint, signing keys and an identity store of ours: the authentication TakeCare does not have (ADR 0023) and would then have to protect.
- **The identity checked by the operator only.** A call would reach the operator before being refused, the gateway's limits could not be keyed by caller, and the access log would not know the caller.
- **The Bib as a Ranger Marker.** At the Ranger's `Apprentice` it would only be audited, leaving the Rope open; an identity check on an exposed route must hold at every level.
