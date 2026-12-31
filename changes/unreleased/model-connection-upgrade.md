Upgrade note

- Each role's agent restarts once at the upgrade, when its `ModelConfig` gets the header that closes the model connection after each answer. An investigation or a conversation turn running at that moment can fail: upgrade when none is running.
