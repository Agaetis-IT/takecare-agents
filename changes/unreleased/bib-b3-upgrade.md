Upgrade note

- A role's model path now names its namespace, `/roles/<namespace>/<kind>.<name>/models/<model>`, as its MCP paths do. Each agent rolls once onto it. The route also matches the path of 0.8 until 1.0.0-rc.1, so an agent still on its previous render reaches its model during its roll. Anything of your own that calls a role's model route should move to the new path.
- Anything of your own that calls a role's agent through the gateway's A2A route (`/api/a2a/<engine namespace>/<agent>/`) now gets 401 without a token, 403 with any token but the operator's. Call the agent through its role (an investigation, a review, a survey) instead.
- A Pisteur's sweep now lists an AGT-02 finding for each customer's agent it reads, and none for TakeCare's own agents while their Bib is in force.
- The `TakeCareRanger` CRD gains the field `spec.caps.perAgent`: upgrade the `takecare-crds` chart first, as for every release. The generated RBAC and the NetworkPolicies are unchanged.
