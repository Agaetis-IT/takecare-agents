Fixed

- An engine object is trusted as a role's only when its name and owner namespace match: the owner namespace is the operator's, and the `Agent` is named with the role's prefix and its owner's name (`takecare-doc-<name>`…). The Pisteur sweeps any other agent of the engine namespace as a third-party one, whatever its labels say, and a sweep no longer fails on one whose labels name another namespace; the Intendant's attestation of the Bib leaves such an agent out.
- A survey's digest named a Coach's instructions proposal with `?` in place of its kind: it now prints `Coach`.
