# 0046 Backend is rewritten in Go; the Kotlin code stays as a frozen reference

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

**The Kotlin code stays for now.** `src/` remains in the tree as a frozen
reference until production has run Go for a while: fixes go to Go, Kotlin
changes only where the reference itself was wrong. Its build keeps running on
pull requests (job `build` of `ci.yml`), since it generates `docs/openapi.json`
and checks the golden fixtures both implementations follow, but `deliver.yml`
no longer runs it: a red reference test does not hold back a Go deploy.

**Consequence.** While Kotlin is a rollback target, nothing in the server's
stack files may be Go-only (no compose healthcheck through the Go binary, no
read-only root, smoke URL `version-info` rather than `/api/health`), and the
JVM memory settings stay there. Deleting the reference, the Gradle job,
`deploy/Dockerfile` and those leftovers is a later change listed in the
runbook.
