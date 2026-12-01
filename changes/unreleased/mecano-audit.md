Fixed

- The Mécano keeps a pull request in a maintenance's plan, in its "opened" publication and in its counts only when a successful `propose_change` result of that maintenance carries its very URL: a pull request the agent claims while the propose server refused is dropped with a blind spot. When the run's `propose_change` results cannot be read, the pull request is kept with a blind spot saying so.
- A maintenance made by hand at a level above its Mécano's now runs at the Mécano's level, the lower of the two, as it is published: a Practitioner maintenance on an Apprentice Mécano asks for no plan and records none.
- After an operator restart, a maintenance whose send got no answer no longer sends again: the task of that send is looked up first and followed when the engine holds it.
- The propose server reuses an existing branch only with its open draft pull request; one marked ready since is refused with `BranchExists`.
- The `ProposeRuleUnproven` warning event is emitted once per change, when the Mécano's previous completed maintenance did not carry the same reason, as `ProposeRefusalChanged` is.
