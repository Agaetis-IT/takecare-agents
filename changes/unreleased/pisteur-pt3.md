Added

- `takecare status` shows the Pisteur: its row with the other roles, and under it the last sweep's start and outcome and the open findings by severity (spec 13 §3.2, spec 17).
- The Pisteur's bench (spec 17 §13, `make pisteur-bench`): on k3d and with no model, the chart's default profile and the demo profile give no finding, swept twice, with the kubernetes add-on's `readRBAC` off and on, their blind spots asserted check by check and reason by reason, and each of 17 deliberately vulnerable fixtures (`test/pisteur/fixtures/`, one directory per check), applied alone, gives exactly its finding, severity and evidence keys. It runs in CI on every change to the Pisteur, its catalogue or its fixtures.
