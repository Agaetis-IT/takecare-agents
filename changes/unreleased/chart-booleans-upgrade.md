Upgrade note

- Write the charts' opt-ins that grant rights as `true` or `false`, without quotes, and set them with `--set`, not `--set-string`: any other value now stops the upgrade before anything is applied, with a message that names it.
