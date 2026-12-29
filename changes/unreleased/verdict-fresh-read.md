Fixed

- A verdict given right after a run's end always counts: the operator could still hold an older copy of the run, record the verdict `TargetNotEnded` or `TargetNotFound`, and never look at it again. It now reads the run again from the API server before it refuses a verdict (ADR 0023).
- An investigation already `Running` no longer goes back to `Queued`, or to `Dropped`, when the operator still holds an older copy of it: the write is refused as a conflict, and the operator decides again.
- An alert that arrives right after a Doc's pause is lifted is investigated: the operator could still hold the paused Doc and drop the investigation for good. It now reads the Doc again from the API server before it drops one for a pause (ADR 0023).
- An investigation no longer fails `DocMissing`, and a conversation with the Guide no longer ends `GuideGone`, `MaxTurns` or `Idle`, on an older copy of the Doc or the Guide: the operator reads it again from the API server before an end that is final. A Doc just created, or a Guide whose `maxTurns` or `idleHours` was just raised, counts at once.
