Fixed

- The `takecare` command no longer prints `[controller-runtime] log.SetLogger(...) was never called` and a goroutine stack on stderr, which looked like a crash: `takecare training up` printed it right after creating its cluster, and any command opening a cluster more than 30 seconds after it started could. The command now gives controller-runtime a logger that discards its logs before it builds any client.
