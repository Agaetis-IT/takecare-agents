Fixed

- A verdict given right after a run's end always counts: the operator could still hold an older copy of the run, record the verdict `TargetNotEnded` or `TargetNotFound`, and never look at it again. It now reads the run again from the API server before it refuses a verdict (ADR 0023).
