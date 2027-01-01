Added

- In a peak review (spec 19 §9), the operator reads the scope, computes the findings, the changes and the floor, and writes them, then asks the agent to order and explain them; a finding the agent makes up is dropped and counted (`UnknownFindingId`). When the engine fails or its answer cannot be read, the review is `Completed` with the computed facts alone and says so in `status.reason`. One review of a Coach runs at a time, and one collection at a time in the whole operator (`WaitingForSlot`). A restart resumes a review without sending it twice.
