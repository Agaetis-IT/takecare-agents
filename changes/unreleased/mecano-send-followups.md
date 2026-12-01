Fixed

- The Mécano never runs a maintenance twice after a send that got no answer: each send opens an A2A context of its own, and the operator looks the task up by it before sending again. A task the engine took is followed; the maintenance is sent once more only when the engine says it holds none, before the deadline; when it cannot tell, the maintenance ends `Failed` with its own reason and a blind spot naming the agent.
- The Mécano's `ProposeRefusalChanged` warning counts refusals by repository and reason: two reasons on one repository no longer hide a change, and the same reasons in another order no longer raise a false warning.
