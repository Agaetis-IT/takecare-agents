Upgrade note

- The Rope's caller rule is now one grouped expression, bounded at 16384 characters: after upgrading, check each Guide's `RopeReady` condition. `False` with the reason `RopeRuleTooLarge` means that the Guide's callers no longer fit in the rule and that the Rope refuses every call to that Guide, until its `spec.rope` names fewer callers or their subjects in the approved list are shorter.
