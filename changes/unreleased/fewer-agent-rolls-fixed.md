Fixed

- A change of a role's tool servers no longer rolls its agent once for each server and once more for the agent: each kagent `RemoteMCPServer` is now named after its own render, `<agent>-<hash>-<connector>`, written before the `Agent` that switches to it, and the servers no `Agent` names any more are deleted afterwards. The servers and the `Agent` now roll the agent once together; a change of the model configuration or of the instructions, still named after the agent, may each add one roll.
