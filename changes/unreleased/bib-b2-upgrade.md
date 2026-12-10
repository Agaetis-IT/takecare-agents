Upgrade note

- On upgrade, the Kiné's, the Mécano's, the Intendant's and the Guide's agents roll once to gain their Bib sidecar, as the Doc's did in the previous lot: each agent pod requests 10m CPU and 32Mi more, with a 128Mi limit on the sidecar.
- The operator's pod gains a projected token volume (`takecare-bib-token`, audience `takecare-gateway`) and the env var `OPERATOR_SERVICE_ACCOUNT`, read from its own `spec.serviceAccountName`. The chart sets both; an operator `Deployment` rendered by other means must set them too, or the operator refuses to start.
- Anything of your own that calls one of these roles' model or MCP routes directly now needs that agent's token for the audience `takecare-gateway`, for example `kubectl -n kagent create token takecare-kine-<name> --audience takecare-gateway`. Without it, the call gets 401. The A2A routes are unchanged in this release.
- The generated RBAC and the NetworkPolicies are unchanged. The `TakeCareSurvey` CRD gains optional inventory fields: upgrade the `takecare-crds` chart first, as usual.
