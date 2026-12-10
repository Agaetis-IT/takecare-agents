Upgrade note

- On upgrade, the Doc's agent rolls once to gain its Bib sidecar: one more image to pull, `cr.agentgateway.dev/agentgateway` at the gateway's own version, by digest (`bibSidecar.image`). A registry mirror (`global.imageRegistry`) must hold that image by digest. Each Doc agent pod requests 10m CPU and 32Mi more, with a 128Mi limit on the sidecar.
- Anything of your own that calls a Doc's model or MCP route directly now needs that agent's token for the audience `takecare-gateway`, for example `kubectl -n kagent create token takecare-doc-<name> --audience takecare-gateway`. Without it, the call gets 401. The A2A routes and the other roles are unchanged in this release.
- The generated RBAC, the CRDs and the NetworkPolicies are unchanged.
