Changed

- The Rope Gateway's journal lines now carry the caller's token issuer and subject (`iss sub`) under a key of their own, `takecare.caller_identity`; `takecare.caller` now holds only the approved list's entry name, on the Guide's turn traces. The upgrade notes say what a log query or an alert on the journal must change.
