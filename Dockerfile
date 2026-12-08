# syntax=docker/dockerfile:1

# Base images are pinned by digest. Update tag and digest together, e.g. with
#   crane digest golang:1.26.11-alpine3.24
ARG GO_IMAGE=golang:1.26.11-alpine3.24@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build

WORKDIR /workspace
ENV CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local

COPY go.mod go.sum ./
RUN go mod download

COPY main.go ./
COPY pkg/ pkg/

ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
# -trimpath and -buildvcs=false keep local paths and VCS state out of the
# binary, so the same source and VERSION give the same binary.
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
      -ldflags "-s -w -X main.version=${VERSION}" -o /out/webhook .

# distroless/static: no shell, no package manager, CA certificates included.
FROM ${RUNTIME_IMAGE}

COPY --from=build /out/webhook /webhook

# nonroot (65532). The webhook listens on 8443, so it needs no capabilities.
USER 65532:65532
EXPOSE 8443

ENTRYPOINT ["/webhook"]
