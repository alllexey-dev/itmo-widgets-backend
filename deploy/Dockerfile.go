# The Go image of Backend. Build from the repository root, which holds go.mod and the migration scripts the binary
# embeds:
#   docker build -f deploy/Dockerfile.go -t itmo-widgets-backend:go .
# Only the files the root .dockerignore lets through enter the context, so the secrets in the root never do.
# Works with BuildKit and with the legacy builder.
#
# Alpine rather than distroless: the healthcheck needs a shell and wget, because the binary has no probe command of
# its own. Alpine brings the CA bundle for outbound TLS; the time zones (Europe/Moscow and the rest) are embedded in
# the binary through time/tzdata, so the base needs no zoneinfo.

ARG GO_VERSION=1.26
ARG ALPINE_VERSION=3.22

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download
COPY migrations.go ./
COPY cmd ./cmd
COPY internal ./internal
COPY src/main/resources/db/migration ./src/main/resources/db/migration
RUN go build -ldflags='-s -w -buildid=' -o /out/backend ./cmd/backend

FROM alpine:${ALPINE_VERSION}
# The same numeric user as the Kotlin image: the read-only Firebase key and the sheet-analyzer socket group
# (group_add) are set up on the host for 10001.
COPY --from=build /out/backend /usr/local/bin/backend
USER 10001:10001
EXPOSE 8080
# SIGTERM starts the ordered shutdown, which takes up to about 45 s; the container's stop grace period must be at
# least that (docs/go-rewrite/multi-node.md, Shutdown).
STOPSIGNAL SIGTERM
# Readiness, not activity: /api/ready is 200 whenever the process is up and its database answers, whatever the
# role, so a warm standby counts as healthy. busybox wget exits non-zero on 503.
HEALTHCHECK --interval=10s --timeout=5s --start-period=30s --retries=3 \
    CMD wget -q -O /dev/null -T 4 "http://127.0.0.1:${SERVER_PORT:-8080}/api/ready" || exit 1
ENTRYPOINT ["/usr/local/bin/backend"]
