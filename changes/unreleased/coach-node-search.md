Fixed

- The Coach's search for a place on the nodes that autoscaling may add (spec 19 §5.5) skips a node size that one of the pods does not fit, and stops at half of the time the collection has left: the peak then carries `NodeAutoscalingUnknown`, never `Ready`. In a cluster of many nodes that differ by a few bytes, it now tries a size of each type before their near copies, so a peak that nodes of one type hold is no longer left `Unknown` for it.
