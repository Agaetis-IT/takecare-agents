Changed

- `addons.prometheus.url` is checked when the chart renders. A URL with a user or a password, a query, a fragment, a `$`, a percent sign or a `.` or `..` segment in its path, with another scheme than http and https, or whose host is not made of letters, digits, `.`, `_` and `-` or an IPv6 address in brackets, is refused with a message that does not repeat it. The `prometheus` add-on's server exits at its start on most of them; the chart also refuses some it takes, such as a path with `%20`. A `$` is refused because Kubernetes would replace `$(NAME)` in it.
