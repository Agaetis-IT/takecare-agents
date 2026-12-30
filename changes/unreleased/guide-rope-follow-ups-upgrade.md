Upgrade note

- Upgrade `takecare-crds` before `takecare`, as its README says: without the new `TakeCareConversation` CRD, every new question to the Guide is answered with an internal error, and the operator's log names the chart to upgrade.
- A conversation with the Guide opened before the upgrade has finished, every replica of the operator included, can be continued or read through the Guide by nobody, since its record does not say whose token opened it: start a new one. An assistant's call in flight during the upgrade is asked again with a new message. The records stay in the cluster until their retention (30 days by default).
- A `TakeCareGuide` stored with a dot in its name stays, can be edited and deleted, and now says `Ready` False with reason `NameInvalid`. What an earlier version rendered for it (its agent, its routes and their policies) stays until the Guide is deleted: create it again under a name without a dot, then delete it.
- After a rollback, conversations are matched by the entry's name only, as before, and one opened since the upgrade goes on without the engine's memory of its earlier turns.
