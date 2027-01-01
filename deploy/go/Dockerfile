# The Go image of Backend. Build from the repository root, which holds go.mod and the migration scripts the binary
# embeds:
#   docker build -f deploy/go/Dockerfile -t itmo-widgets-backend:go .
# Only the files the root .dockerignore lets through enter the context, so the secrets in the root never do.
# Works with BuildKit and with the legacy builder.
#
# Alpine brings the CA bundle for outbound TLS and a shell for looking around in a running container. The binary
# needs no tool of the base: the healthcheck is its own `backend healthcheck`, and the time zones (Europe/Moscow and
# the rest) are embedded through time/tzdata, so the base needs no zoneinfo.

ARG GO_VERSION=1.26
ARG ALPINE_VERSION=3.22

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
# sportqueue builds the closed sport queues in, where they are checked out (docs/development.md, "Sport queues").
ARG GO_TAGS=
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN go build -tags "$GO_TAGS" -ldflags='-s -w -buildid=' -o /out/backend ./cmd/backend

FROM alpine:${ALPINE_VERSION}
# The numeric user the Kotlin image ran as: the read-only Firebase key and the sheet-analyzer socket group
# (group_add) are set up on the host for 10001.
COPY --from=build /out/backend /usr/local/bin/backend
USER 10001:10001
EXPOSE 8080
# SIGTERM starts the ordered shutdown, which takes up to about 45 s; the container's stop grace period must be at
# least that (docs/go-rewrite/multi-node.md, Shutdown).
STOPSIGNAL SIGTERM
# Readiness, not activity: /api/ready is 200 whenever the process is up and its database answers, whatever the
# role, so a warm standby counts as healthy. The probe reads SERVER_PORT itself and exits 1 on anything but 200.
HEALTHCHECK --interval=10s --timeout=6s --start-period=30s --retries=3 \
    CMD ["/usr/local/bin/backend", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/backend"]
