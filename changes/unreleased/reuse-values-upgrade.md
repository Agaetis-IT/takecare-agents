Upgrade note

- Do not upgrade `takecare` to this version with `--reuse-values`: that flag leaves out the values new since your release (`peakReviews.retention` from 0.9.0, more from older ones), so the upgrade stops before anything is applied. Pass your own values file again with `-f`, with every value you set with `--set`, or use `--reset-then-reuse-values`, which keeps the values you set and takes the new defaults.
