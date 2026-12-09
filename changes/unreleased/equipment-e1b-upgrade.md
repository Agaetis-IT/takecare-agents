Upgrade note

- The equipment list filters nothing until a list exists: without a `TakeCareEquipmentList` named `main`, every role is equipped exactly as before, and the platform's `EquipmentList` condition says `NoList`. A list in `Audit` (the default) only reports. With a list in `Enforce`, add this release's digests from `config/equipment/digests.yaml` at its tag to the list before upgrading: an instruction set or add-on tool set the list does not hold is left out, and the roles' `Equipped` conditions name each digest needed. No CRD and no operator right changes.
