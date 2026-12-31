Upgrade note

- Write the charts' switches (`enabled`, `readNodes`, `readNodePools`, `readRBAC`, `addons.map.demo`) as `true` or `false`, without quotes, and set them with `--set`, not `--set-string`: any other value now stops the upgrade before anything is applied, with a message that names it. Do not empty (`null`) `networkPolicies.enabled`, `demo.enabled`, `agentgateway.enabled`, `kagent.enabled` or the `enabled` of a component below `kagent`: remove the line to keep the chart's default. Keep at least one namespace in `kagent.rbac.namespaces`.
