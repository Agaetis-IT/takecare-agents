Fixed

- The Intendant's agent prefers the update of a runbook entry the Map already holds to a new one: before it proposes a new runbook entry, it reads the Map's runbook entries, and when one describes the record a knowledge tool returned (its description names the record's id or the problem it covers), it proposes the record as that entry's `knowledge` source and names that entry in `documentedBy`, never a second entry named after the record. The Intendant's instruction-set digest in the equipment list changes with it.
