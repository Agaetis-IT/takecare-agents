Added

- The Nutri's API (spec 20): `TakeCareNutri`, which declares the scope to weigh, its connectors and its Ration (in CPU, memory and storage, in money with a cost source, or both), and `TakeCareCostReview`, the record of one review, with its `SAVINGS` and `RATION` columns. Only the API is here so far: the Nutri's controller comes next, and until it does, both kinds are checked and stored, a `TakeCareNutri` gets no status and no review runs.
- The connector type `cost` and the chart's `addons.opencost` (off by default), a connector to an OpenCost you already run. It deploys nothing: set `addons.opencost.url` to OpenCost's MCP server. Its tools `get_allocation_costs` and `get_asset_costs` are declared read. Nothing reads the connector before the Nutri's controller.
