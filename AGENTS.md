# ITMO.Widgets Backend

Go (`cmd/`, `internal/`), PostgreSQL 17 through pgx, migrations by a
Flyway-compatible runner. `src/` is the Kotlin/Spring Boot implementation it was
ported from, kept as a frozen reference until production has run Go for a
while: fixes go to Go, Kotlin changes only if the reference itself was wrong.
How to work on it is in [CONTRIBUTING.md](CONTRIBUTING.md), local setup in
[docs/development.md](docs/development.md), everything else in
[docs/README.md](docs/README.md).

## Build and test

```bash
gofmt -l cmd internal migrations.go      # must print nothing
go vet ./... && go test ./...            # every test, the package rules included
go test ./internal/feature/<f>/ -run '<pattern>'
./gradlew build                          # the Kotlin reference, as CI builds it (JDK 21)
```

The PostgreSQL tests need Docker (testcontainers-go); with colima set
`DOCKER_HOST=unix://$HOME/.colima/default/docker.sock` and
`TESTCONTAINERS_RYUK_DISABLED=true`. Do not skip them.

## Rules

- Backend is the authority for authorization and privacy: every route needs
  a credential unless `internal/platform/auth` lists it as anonymous, and
  every new route has a test for the allowed and the denied path. It never trusts the client to enforce access.
- Responses about other users carry viewer-scoped capabilities, never their
  raw privacy settings.
- Requests are authenticated with the ITMO.ID access token or a connection
  token (`iwc_` bearer or the web's `iw_client` cookie,
  [connected clients](docs/contracts/connections.md)); the user's refresh token
  is never sent to or stored by Backend, nor any ITMO token of a connected
  client: only its session id.
- Applied migrations are immutable, comments included; a change is a new
  `V<n>__*.sql`. Rules: [docs/ops/database.md](docs/ops/database.md#migrations).
- Never mutate production data for testing; logs carry no tokens or user data.
- Never commit `.env`, Firebase keys, dumps or user data.
