Upgrade note

- Each role's agent restarts once at the upgrade, when its `ModelConfig` gets the header that closes the model connection after each answer. An investigation or a conversation turn running at that moment can fail. Upgrade when none is running, and start none in the moments just after: the restart can come some seconds after the upgrade ends.
