Fixed

- A conversation with the Guide, like an assistant's call, belongs to the issuer and subject of the token that opened it, no longer to the entry's name in the approved list: an entry given to someone else gives them none of the first holder's conversations. The record keeps a SHA-256 of the two as `spec.callerDigest`, never in a log, an event or a trace, and someone else's conversation is answered as one that does not exist (spec 16 §6.3).
- The same message sent again into a conversation gets its turn back and adds no second one, during the turn, after it, or once the conversation has ended (`status.turns[].messageDigest`). A first message whose connection drops keeps its turn too. `takecare guide` sends a question once more, as the same message, when the connection drops before the whole answer or the gateway answers 502, 503 or 504.
- Each conversation with the Guide has an engine session of its own, keyed on its record's UID.
- A `TakeCareGuide` whose name holds a dot is refused at creation: it was accepted and could never answer.
- A question refused by the Rope has a trace only when its turn is recorded.
