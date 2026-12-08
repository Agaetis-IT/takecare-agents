Fixed

- The Pisteur can no longer be paused at admission: the new policy `takecare-pisteur-never-paused` refuses the annotation `takecare.agaetis.fr/paused-until` on a `TakeCarePisteur`, for every requester, as `takecare-ranger-never-paused` does for the Ranger. Until now only the controller ignored it, with a Warning event; it still does where the policy is absent. `takecare pause pisteur` and `takecare resume pisteur` now say that a guardrail is never paused, instead of "unknown role" (ADR 0023, spec 17 §17).
