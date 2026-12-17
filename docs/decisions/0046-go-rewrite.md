# 0046 Backend is rewritten in Go

**Decision (2026-12-17).** Backend runs as a Go program (`cmd/backend`,
`internal/`) instead of the Kotlin/Spring Boot application. The port changes
no wire behavior: the same routes, JSON, status codes, error codes, FCM
payloads, schema and migration history. Development switches first, production
after the owner's go-ahead through the usual `release.yml` approval
([cut-over runbook](../ops/go-cutover.md)). The plan, the fixed decisions and
the deliberate differences are in [the Go rewrite](../go-rewrite/README.md).

**Why.** The next step is running Backend on several hosts with automatic
failover ([multi-node](../go-rewrite/multi-node.md)): that needs a leader
lease for background work, a warm standby, health and readiness probes and a
fast start, which the single-process Spring design did not have. An image
of about 50 MB with a static binary that starts in seconds also fits small VPS
nodes. Every feature became a module that can
be switched off and starts without its keys, so one `docker compose up`
with PostgreSQL runs it.

**One schema history.** The Go migration runner writes Flyway's
`flyway_schema_history` rows with Flyway's checksums and ignores applied
versions it does not know, so the Kotlin and the Go image validate each
other's history. The only migration of the port, `V44`, is expand-only.
Rollback either way stays `platform rollback`, by the image.

**Same image name and tags.** `ghcr.io/alllexey-dev/itmo-widgets-backend` with
`sha-<12 hex>` and `v<version>`, so `platform deploy`, `platform history` and
`platform rollback` treat both images alike.

**The Kotlin code leaves the tree with the port.** One repository holds one
implementation. The last Kotlin release is the tag `v1.23.1`: its sources stay
in the git history and its image in the registry, which is what a rollback and
the [replay stand](../go-rewrite/replay.md) use. The migrations moved to
`migrations/` and the golden fixtures to `contract/`, unchanged.

**The contract files are checked in, not generated.** `docs/openapi.json` was
generated and the golden fixtures were recorded by the Kotlin tests. The Go
tests pin the route set against the document and the JSON of the wire types
against the fixtures; both files are edited by hand with the code. Two checks
went with Kotlin and have no replacement here: released Core 1.2.0 and 1.7.0
decoding the fixtures (`compatCore120Test`, `compatCore170Test`), and the
schemas of the document following the types by construction.

**Consequence.** While a Kotlin image is a rollback target, nothing in the
server's stack files may be Go-only (no compose healthcheck through the Go
binary, no read-only root, smoke URL `version-info` rather than
`/api/health`), and the JVM memory settings stay there. Removing those
leftovers is a later change listed in the runbook.
