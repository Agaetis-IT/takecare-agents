Fixed

- The operator writes on a conversation with the Guide only while it is still the record, the turn and the attempt the write is for: its run's task, its end and its usage, the end of an abandoned turn, and the deletion of a record past its retention. What was written meanwhile stands, a turn just added included.
- After a restart, the Guide's turns to resume are read from the API server, in the operator's namespace, and one that was deleted or that cannot be written no longer holds the others back.
- A conversation's first message, sent again after its turn could not be recorded and another message took its place, is always refused as already used. A conversation or a turn that another replica of the operator has just written is found instead of answered as not found.
- `takecare guide` waits two seconds before it sends a question once more after a dropped connection or the gateway's 502, 503 or 504. The second call counts in the caller's rate.
