Added

- The Guide's records carry their usage: each turn's model calls, tokens and estimated cost, as the engine's task reports them, summed over a conversation's turns, with the `UsageAttributed` condition, and counted in `takecare_usage_tokens_total` and `takecare_usage_cost_total` under `role="TakeCareGuide"`. A turn whose usage the engine did not report leaves the conversation's usage unknown, never a smaller number. The Guide bench reports each run's cost and accepts `BENCH_MAX_COST` (spec 16 §12).
