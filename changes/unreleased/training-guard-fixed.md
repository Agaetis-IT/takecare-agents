Fixed

- `takecare training up` ends once the demo is Ready. Its own fence refused the read of the `TakeCarePlatform`, so it waited 10 minutes and failed on a cluster where everything was Ready.
