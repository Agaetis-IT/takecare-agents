Security

- Both charts refuse, when they render, an opt-in that grants rights and is not a boolean, naming the value to fix: `readNodes`, `readNodePools` and `readRBAC` in both, and in `takecare` `addons.kubernetes.enabled`, `addons.history.enabled`, `addons.codePropose.enabled`, `demo.enabled`, `agentgateway.enabled`, `kagent.enabled`, `kagent.kagent-tools.enabled` and `kagent.kmcp.enabled`. A quoted `"false"`, which `--set-string` also gives, or `1` turned them on. An absent value stays off.
