Fixed

- An Intendant's agent pass whose send is refused at connect, right after its agent rolls, is now sent once more without a lookup, as the Kiné's, the Doc's and the Guide's runs are; it used to end "the agent pass did not finish". Any other send without an answer is looked up first, and sent once more only when the engine holds no task for it; two sends at most.
