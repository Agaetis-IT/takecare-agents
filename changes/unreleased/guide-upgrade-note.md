Upgrade note

- Upgrade `takecare-crds` first: it adds the kinds `TakeCareApprovedList`, `TakeCareGuide` and `TakeCareConversation`. The Rope is off by default (`rope.enabled`), and nothing is exposed until you turn it on; the Rope needs `networkPolicies.enabled` (on by default) and the bundled agentgateway, and the chart refuses to render it otherwise.
