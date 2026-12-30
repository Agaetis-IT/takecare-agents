Fixed

- The demo no longer reports a drift of its corpus that nobody made: the corpus was generated from a time finer than the one recorded beside it, so the next reconcile could find it different and write it again.
- `make demo-scenario` waits for its own reset: it could answer that the demo was Ready while the operator had not handled the change yet.
