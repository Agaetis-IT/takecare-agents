Changed

- `takecare_role_info` names the role's kind `role`, like `takecare_usage_tokens_total`, `takecare_usage_cost_total` and the Doc's and the runs' metrics, instead of `kind`; the fleet dashboard reads it so. The metric is new in this version: only a query written against a build of `main` needs the new name.
