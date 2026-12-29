Fixed

- A verdict given right after a run's end always counts: the operator could still hold an older copy of the run, record the verdict `TargetNotEnded` or `TargetNotFound`, and never look at it again. It now reads the run again from the API server before it refuses a verdict (ADR 0023).
- An investigation already `Running` no longer goes back to `Queued`, or to `Dropped`, when the operator still holds an older copy of it: the write is refused as a conflict, and the operator decides again.
