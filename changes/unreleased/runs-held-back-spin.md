Fixed

- The operator no longer reads the API server in a loop while a review waits for its Kiné, a maintenance for its Mécano or a survey for its Intendant, because that role runs another one or is paused. The waiting review, maintenance or survey keeps its place, oldest first, instead of going ahead of every one queued before it.
