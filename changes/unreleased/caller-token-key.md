Changed

- The Rope Gateway's journal lines now carry the caller's token issuer and subject (`iss sub`) under a key of their own, `takecare.caller_identity`; `takecare.caller` now holds only the approved list's entry name, on the Guide's turn traces. A log query or alert that read `takecare.caller` on the Rope Gateway's access log must read `takecare.caller_identity` instead.
