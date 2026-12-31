Added

- An investigation whose agent answered without calling any tool is no longer published. The operator starts the run once more, within the same timeout; when the second answer rests on no call either, the investigation ends `Failed` with the reason `NoToolCalled`, its text kept in the record. A run whose calls could not be read is published as before, with a line in the operator's log.
- The Guide's answer says when nothing was read for it: `TakeCare: no connector was read for this answer.`, or `TakeCare: the reads behind this answer could not be checked.` The operator writes the line, for a person and for a team's assistant alike.
