Fixed

- The Kiné no longer publishes a review whose agent answered without calling any tool: its message names the incidents and never says what happened, so such an answer was invented. The operator starts the review once more, within the same timeout; when the second answer rests on no call either, the review ends `Failed` with the reason `NoToolCalled`, nothing of the answer recorded and nothing posted. A review whose calls could not be read, or whose connectors were all not `Ready` when it started, is published as before, its blind spots naming them.
