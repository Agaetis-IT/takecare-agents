Changed

- The documentation counts ten roles: the Pisteur is the tenth role and the third guardrail, beside the Ranger and the Psy, decided by the product owner. The README, specs 00, 06 and 07 (which gains the Pisteur's sheet) and the site's deck say so; the README lists the Pisteur among the roles that ship, at `Apprentice` only, and its how-to, `docs/how-to/pisteur-findings.md`.
- The Guide's assurance statement says what is true of this version, in `docs/how-to/guide.md`, the chart's README and the site: in 0.8.0 the Guide is benched, not homologated, and its homologation comes with 1.0 (spec 15 §4.4). The headers of specs 15 and 16 record that decision as accepted.
- ADR 0024 (the Psy's judge is our own Go code calling the model through the gateway) is accepted by the product owner; its decisions do not change.
- Spec 17 and the Pisteur's how-to say three things as built: `scope.entities` is accepted and narrows nothing in this version, the blind-spot reason `NotAKagentAgent` is never emitted, and the chart renders the engine's agent pods' egress NetworkPolicy.
