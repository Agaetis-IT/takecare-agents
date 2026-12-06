Upgrade note

- Upgrade `takecare-crds` first: it adds the kind `TakeCareEquipmentList` and the field `status.toolsDigest` of `TakeCareConnector`. The operator gains `get`, `list` and `watch` on `takecareequipmentlists` and `patch` on their status, and nothing else.
