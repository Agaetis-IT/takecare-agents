Changed

- `addons.prometheus.url` is checked when the chart renders. A URL with a user or a password, a query, a fragment, a percent sign or a `.` or `..` segment in its path, or with another scheme than http and https, is refused with a message that does not repeat it. The `prometheus` add-on's server exits at its start on such a URL; it takes some percent-encoded paths, `%20` for one, which the chart now refuses too.
