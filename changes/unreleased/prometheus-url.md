Changed

- `addons.prometheus.url` is checked when the chart renders: a URL on which the add-on's server would exit at its start is refused with a message that does not repeat it. The chart also refuses some that the server takes, such as a path with `%20`, and a `$`, because Kubernetes would replace `$(NAME)` in it.
