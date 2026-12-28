Upgrade note

- A training cluster made by an earlier version of the `takecare` command is refused by every `takecare training` command but `down`, with exit 2: its record lacks the digest the new checks need. Run `takecare training down`, then `takecare training up`.
