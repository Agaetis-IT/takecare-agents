Fixed

- A `takecare` command whose standard input is `/dev/null`, as under cron or in a CI job, no longer takes it for a person at a terminal. It asks no question: it says which flag gives the answer, as with any other input that is no terminal.
