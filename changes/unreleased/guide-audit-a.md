Fixed

- The sources and the runbook step a Guide's answer cites pass the Ranger's masking before they are recorded or returned, as the answer does: a source whose reference the masking changes (an email or a phone number a tool returned, for example) is dropped and counted in `takecare_guide_sources_dropped_total`, and so is a runbook step whose name it changes.
- A question under 4 KiB that passes 4 KiB once masked is refused as too long, with no text kept, instead of failing with an internal error.
- A Guide's `RopeReady` is False with the new reason `BackendUnresolved` when the gateway cannot resolve the Rope route's backend, the operator's Rope Service, so that no call reaches the endpoint. The condition carries the gateway's message on one printable line, bounded. The message of a ready Rope no longer says that the backend is expected to stay unresolved.
- A changed rendering of a Guide's agent waits while one of its turns is queued or running, at most until that turn's timeout, as the Kiné's waits for its reviews: `EngineReady` stays True with reason `RenderPending`.
- A Guide's turn that a stopped operator abandoned keeps its own reason, which the caller reads, instead of an engine failure's. Once resumed by the next leader, the turn stays in the trace it recorded.
- The operator no longer reads the API server in a loop while a Guide runs as many turns as its `concurrency` allows and another turn waits. A waiting turn keeps its place, oldest first.
