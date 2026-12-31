Changed

- The Rope Gateway's log lines and spans no longer carry `agentgateway.session`, a value the caller writes in a header such as `x-session-id` and nobody checks. With a Ranger, their `http.path` no longer carries the query, which a caller without a token could fill with any text. To follow one caller, read `takecare.caller_identity`; to follow one question, the trace.
