Fixed

- When a call to the agent engine fails, the operator's logs and an investigation's `StartFailed` reason say what failed in fixed words: the connection was refused, the engine could not be reached, no answer in time, the answer could not be read, the engine answered an error, or its HTTP status.
- The metrics server's address (`observability.metrics.prometheusURL`) is shown as its scheme, host and path only in the statuses of the platform and the Ranger, in the reasons of an unknown usage and in the logs, and not at all when it cannot be read as an address. A request that got no answer says why in fixed words.
- An investigation runs once: the operator starts, retries or ends one only while it is still in the phase that was decided on, and one that was taken or ended meanwhile stays as it is. A conversation with the Guide follows the same rule when the operator ends a turn nobody will end.
- After a restart, the Kiné's reviews left `Running` all resume: one that was deleted or that cannot be written no longer holds the others back.
