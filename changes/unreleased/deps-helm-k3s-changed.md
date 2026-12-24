Changed

- The demo, `takecare training`, the end-to-end tests and the chart smoke create their k3d clusters on k3s v1.36.8+k3s1 (was v1.36.5+k3s1): Kubernetes 1.36.8, containerd 2.3.8 and runc 1.6.0. A training cluster created by an earlier version keeps its k3s until `takecare training down` and `up`.
