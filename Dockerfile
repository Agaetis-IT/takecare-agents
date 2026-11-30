# check=skip=InvalidDefaultArgInFrom
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0

# Base images are pinned in hack/versions.env and passed by the Makefile
# (make docker-build, make docker-buildx); there is no default on purpose.
# COMPONENT names the command under cmd/: one Dockerfile, one image per
# component. make docker-build builds operator, mcp-report-slack, demo-app,
# mcp-corpus, mcp-map, mcp-front, mcp-history, mcp-code and mcp-releases;
# make docker-build-e2e builds the end-to-end tests' fake-llm and
# fake-slack. cmd/takecare, the command line, ships as a binary, not as
# an image.
ARG GO_BUILD_IMAGE
ARG RUNTIME_IMAGE
ARG GO_LICENSES_VERSION
ARG COMPONENT=operator

FROM --platform=$BUILDPLATFORM ${GO_BUILD_IMAGE} AS go-base
WORKDIR /workspace

FROM go-base AS modules
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

# Keep the pinned tool in its own layer so source changes only rerun the scan.
FROM go-base AS license-tool
ARG GO_LICENSES_VERSION
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go install github.com/google/go-licenses/v2@${GO_LICENSES_VERSION}

FROM modules AS source
COPY . .

# Every image ships the union of the third-party license texts and NOTICE
# files for all commands (docs/licensing.md).
FROM source AS licenses
RUN --mount=type=bind,from=license-tool,source=/go/bin/go-licenses,target=/usr/local/bin/go-licenses \
    --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go-licenses save ./cmd/... --ignore github.com/agaetis-it/takecare-agents --save_path /workspace/licenses && \
    mkdir -p /workspace/licenses

# Cross-compile on the build platform instead of emulating the target one.
FROM source AS builder
ARG TARGETOS
ARG TARGETARCH
ARG COMPONENT
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o component ./cmd/${COMPONENT}

FROM ${RUNTIME_IMAGE}
WORKDIR /
COPY --link --from=builder /workspace/component /component
COPY --link --from=licenses /workspace/licenses /licenses
USER 65532:65532
ENTRYPOINT ["/component"]
