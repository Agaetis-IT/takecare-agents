Fixed

- The Intendant's survey reads the alerting rules whatever their names and durations: one alert named with a dash, a space, a colon or an accent, one rule group named with a space, or one `for` of half a second or of twelve days and more, made the whole answer unrecognized, and no alert was proposed. A rule on a service or workload of the Map whose alert name the Map does not admit (letters, digits and underscores, first a letter) is not proposed; the alerting layer counts these rules in a `notSeen` line (spec 10 §4).
- The Ranger no longer repeats its `A2AExclusionSkipped` Warning when the platform's Gateway goes missing and comes back while the A2A routes are still too many to name: `Enforcing` keeps that reason in the meantime, as the policy on the gateway does (spec 09 §4).
- `takecare` prints a run's phase on one line, without control characters, when it asks for a verdict.
