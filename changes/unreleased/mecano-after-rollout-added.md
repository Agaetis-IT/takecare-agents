Added

- The Mécano gets a `ProposeRefusalChanged` warning event when the propose server refuses a repository with another reason than in its previous completed maintenance, or refuses it anew (spec 12 §6.3.3). The event names the reason's code and no repository: the maintenance's blind spots name it.
