Changed

- The `takecare` chart pins kagent's agents' image by digest: `kagent.controller.agentImage.tag` is `0.10.6@sha256:…` and `kagent.controller.agentImage.fullDigest` the digest of its `-full` variant, which kagent's controller requires once the tag carries a digest. The agent pods now run `ghcr.io/kagent-dev/kagent/app:0.10.6@sha256:…`, and the Pisteur's SUP-01 no longer reports them on the chart's defaults. A mirror set with `kagent.registry` must keep the upstream digests (copy the image index as is, for example with `crane copy` or `skopeo copy --all`).
