Fixed

- The Intendant's survey reads the Map within bounds: 10,000 entries, 4 MiB for one entry's answer, the entries that point to it included, and half the pass timeout for the whole. Past one, or when the Map's list holds a key that is not an entry's, the survey is `Failed` and its `status.reason` says which, with the key of an entry that is too large; it never takes a part of the Map for the whole.
