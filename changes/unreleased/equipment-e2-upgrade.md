Upgrade note

- The CRDs gain two optional status fields, `TakeCareSurvey` `status.equipmentProposals` and `TakeCareConnector` `status.tools[].digest`: upgrade the `takecare-crds` chart before the operator, as for every release, or the operator's writes of these fields are dropped. The generated RBAC is unchanged: the operator writes the new ConfigMap `survey-<survey>-equipment` with the rights it already holds on the survey's ConfigMaps.
