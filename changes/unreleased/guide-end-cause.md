Added

- A conversation with the Guide keeps why it ended: when the operator ends it, the `TakeCareConversation` record gets an `Ended` condition whose reason is the cause (`MaxTurns`, `StoredSize`, `Idle` or `GuideGone`). A message sent into an ended conversation is answered with that reason as `endCause`, and `takecare guide` prints it in plain words ("The conversation ended: it reached the Guide's limit of turns."); `--output json` gives it as `endCause`. A conversation ended before this version keeps no cause.
