# hytte container image: one static binary on distroless, running as an
# unprivileged user with its data in /data.
#
#   docker run -p 8000:8000 -v hytte-data:/data ghcr.io/hytte-chat/hytte
#
# Build stage runs on the build host's platform and cross-compiles (no QEMU
# for the Go toolchain in multi-arch builds). BUILDPLATFORM defaults for the
# classic builder; buildx sets it.
ARG BUILDPLATFORM=linux/amd64
FROM --platform=$BUILDPLATFORM golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS build

ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
ARG VERSION=dev

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# SQLite is pure Go: CGO off gives a static binary for distroless/static.
RUN GOARM="${TARGETVARIANT#v}" CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/hytte . \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

LABEL org.opencontainers.image.title="hytte" \
      org.opencontainers.image.description="Self-hosted, end-to-end encrypted team chat in a single binary" \
      org.opencontainers.image.url="https://hyttechat.com" \
      org.opencontainers.image.source="https://github.com/hytte-chat/hytte" \
      org.opencontainers.image.licenses="MIT"

COPY --from=build /out/hytte /usr/local/bin/hytte
# An empty /data owned by the runtime user: a new named volume inherits it.
COPY --from=build --chown=65532:65532 /out/data /data

USER 65532:65532
VOLUME /data
EXPOSE 8000
ENTRYPOINT ["/usr/local/bin/hytte", "-d", "/data"]
