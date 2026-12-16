# The tool image of the replay stand: cmd/replay, which the stand runs as the fake outside world and as the port
# forwarder. Built from the repository root (its .dockerignore lets only the Go sources through):
#   docker build -f deploy/replay/Dockerfile .
# deploy/replay/stand.sh builds it; the driver itself runs on the host with go run.

ARG GO_VERSION=1.26
ARG ALPINE_VERSION=3.22

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN go build -ldflags='-s -w' -o /out/replay ./cmd/replay

FROM alpine:${ALPINE_VERSION}
COPY --from=build /out/replay /usr/local/bin/replay
ENTRYPOINT ["/usr/local/bin/replay"]
