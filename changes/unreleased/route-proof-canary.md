Changed

- The Intendant and the Mécano prove the gateway's argument rule on their metrics and propose routes with a second call, to a tool that does not exist, `takecare_canary`, as the Coach does. The rule must refuse it with its own 403; without the rule, the route's tool list answers it instead, so a server that answers 403 itself is never read as the rule. The Intendant's rule refuses that one tool name more and admits nothing more.
