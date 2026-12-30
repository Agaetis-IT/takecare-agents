Upgrade note

- Upgrade `takecare-crds` before `takecare`, as its README says: without the new `TakeCareConversation` CRD, every new question to the Guide is answered with an internal error, and the operator's log names the chart to upgrade.
- A conversation with the Guide opened before the upgrade can be continued or read through the Guide by nobody, since its record does not say whose token opened it: start a new one. An assistant's call in flight during the upgrade is asked again with a new message. The records stay in the cluster until their retention (30 days by default).
- A `TakeCareGuide` stored with a dot in its name stays, can be edited and deleted, and now says `Ready` False with reason `NameInvalid`: create it again under a name without a dot.
