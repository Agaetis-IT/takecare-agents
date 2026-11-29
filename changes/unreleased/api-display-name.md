Added

- Every role (`TakeCareDoc`, `TakeCareIntendant`, `TakeCareKine`, `TakeCareMecano`) and the `TakeCareRanger` accept an optional nickname, `spec.displayName`: at most 32 printable characters on one line. It is shown as "nickname · role" in the header of the role's Slack posts and reports, in the Ranger's alert events, in `takecare status` and in the `Nickname` column of `kubectl get -o wide`; the resource's name, labels, trace attributes and identity do not change. Pick a nickname, never a real colleague's first name.
