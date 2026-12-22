# Sheet rules

Backend asks the host's `sheet-analyzer` for an AI rule of a Google Sheet that
a subject link shares with a flow or everybody, stores it per sheet and serves
it to the app ([contract](../contracts/sheet-rules.md),
[ADR 0038](../decisions/0038-sheet-rules.md)). The analyzer itself (download,
pseudonymisation, the Codex CLI call, its own validation) lives in
`sheet-analyzer/` and has its own docs there.

## Analyzer protocol

One JSON object per connection to the unix socket, UTF-8, `\n`-terminated each
way; the connection closes after the answer. Version 1, shared with
`sheet-analyzer/`, so a change needs both sides.

```json
{"version": 1, "op": "fingerprint", "sheet_id": "<google sheet id>"}
{"version": 1, "op": "analyze", "sheet_id": "<google sheet id>"}
```

```json
{"version": 1, "status": "ok", "fingerprint": "<sha256 hex>", "rule": {}}
{"version": 1, "status": "closed", "code": "<short ascii>"}
```

`fingerprint` answers without `rule`; `analyze` with both. Failure statuses
are `closed`, `too_large`, `not_found`, `network`, `busy`, `model_failed`,
`rejected` and `insufficient`. The socket client
(`internal/feature/sheets/analyzer.go`, a `unix` connection) reads at most 256 KiB up to the
first newline, parses strictly (one value, no duplicate keys) and maps:

| Answer | Code |
|---|---|
| no socket, connection refused | `unavailable` |
| nothing within the fingerprint / analyze timeout | `timeout` |
| another version, an unknown status, a missing or malformed fingerprint or rule, no newline, over 256 KiB, broken JSON | `protocol` |
| a failure status | the status itself |

The analyzer's `code` goes to the log only.

The analyzer has a third operation, `complete`: a prompt in, the text of the
model out. It has nothing to do with sheets and serves the
[AI summaries](ai-summaries.md#providers), which share the socket, the transport
(`internal/platform/hostsock`) and the Codex login. An analysis and a completion
can run at the same time, and both spend the same Codex limit.

## Storage

`sheet_rules` (V28), one row per sheet id:

| Column | Meaning |
|---|---|
| `status` | `PENDING`, `RUNNING`, `READY`, `INSUFFICIENT`, `FAILED` |
| `rule` | the stored rule (jsonb); set only with `READY`, or with `PENDING`/`RUNNING` while a stale rule is re-checked |
| `fingerprint`, `model`, `analyzed_at` | the stored verdict: a rule, or none for `INSUFFICIENT`; all null without a verdict |
| `attempts`, `last_error` | failed attempts since the last verdict and the last reason code |
| `requested_at`, `checked_at`, `updated_at` | the last request, the last attempt or confirmation, the last write |

`sheet_rule_state` has the only row with the run lease (`running_since`, and
since V44 `lease_holder` and `lease_expires_at`) and
the analyses spent on the current Moscow day (`budget_day`, `budget_used`).
The checks of V28 keep a rule only with its verdict and only in a live status.

## Runs

- A `POST` that queues a sheet (none yet, a verdict checked over
  `SHEET_RULES_STALE_AFTER` ago, a failure older than that) commits the row and
  kicks the job `sheets.rules`. The job runs on the active instance under the
  lease; a kick during a run is dropped and the run, or the next tick, picks the
  sheet up.
- A tick every minute starts a run when a sheet is `PENDING` or `RUNNING`. It
  is how deferred and retried sheets continue.
- Per sheet, oldest request first, each at most once per run:
  1. no budget left today: every pending sheet gets `budget_exhausted` and the
     run stops;
  2. `RUNNING`; no link shares the sheet with a flow or everybody any more:
     `FAILED not_shared`, no analyzer call;
  3. `fingerprint`; the same as the stored one: the verdict stands (`READY` or
     `INSUFFICIENT`, `checked_at` now), nothing spent;
  4. otherwise the old verdict is dropped, one analysis of the budget is
     taken and `analyze` runs; a rule that passes the shape check
     (`internal/feature/sheets/shape.go`) is
     `READY`, `insufficient` is `INSUFFICIENT` with the fingerprint.
- Failures: `busy` and `unavailable` leave the sheet `PENDING` without an
  attempt and stop the run. `closed`, `not_found` and `too_large` fail the
  sheet at once and drop its verdict. Anything else costs an attempt
  (`PENDING`, then `FAILED` at the maximum of 3 attempts), except a failed fingerprint
  check of a stored verdict, which keeps the verdict and its old
  `checked_at`.
- The analyzer is never called inside a transaction; every store write commits
  on its own.
- A start never clears the lease. The lease is renewed before each sheet and is
  taken over after 30 minutes without renewal; the run that takes it turns the
  `RUNNING` rows a lost run left back into `PENDING`, without an attempt.

## Configuration

Read by `internal/platform/config`; a setting without an environment variable
is a fixed value there.

| Setting | Environment | Default |
|---|---|---|
| switch | `SHEET_RULES_ENABLED` | `false` |
| socket path | `SHEET_ANALYZER_SOCKET` | empty; absolute path required when enabled |
| model label | `SHEET_ANALYZER_MODEL` | `claude-sonnet-5-5` (a label stored with rules; the analyzer picks the model) |
| daily budget | `SHEET_RULES_DAILY_BUDGET` | `0`; 1-10000 required when enabled |
| requests per user and hour | `SHEET_RULES_USER_REQUESTS_PER_HOUR` | `5` |
| staleness | `SHEET_RULES_STALE_AFTER` | `1d` |
| max attempts | - | `3` |
| fingerprint and analyze timeouts | - | `120s`, `480s` (above the analyzer's 420 s) |

With `SHEET_RULES_ENABLED=true` but no absolute socket path or no budget,
Backend starts, logs `Sheet rules unavailable: <reason>` at WARN and the
feature behaves as switched off. The budget counts `analyze` calls only, per
Moscow day; the per-user limit is in memory and counts only requests that
queue an analysis. The sheet rules configuration holds no secret.

## Deployment

The analyzer runs on the host as user `alllexey` and listens on
`/srv/data/sheet-analyzer/run/analyzer.sock` (directory mode 0770, a group
shared with the UID of the backend containers). `compose.yaml` forwards the
environment above; to turn the feature on in an environment, the server's
copy also needs the socket directory and the group, in a Compose override or
in `compose.yaml` there:

```yaml
services:
  backend:
    group_add:
      - "<gid of the shared group>"
    volumes:
      - type: bind
        source: /srv/data/sheet-analyzer/run
        target: /run/sheet-analyzer
        bind:
          create_host_path: false
```

and in `.env`: `SHEET_RULES_ENABLED=true`,
`SHEET_ANALYZER_SOCKET=/run/sheet-analyzer/analyzer.sock`,
`SHEET_RULES_DAILY_BUDGET=<n>`. Development and production may share the one
analyzer: it takes one sheet at a time and answers `busy` to the other.
On alllexey.dev both environments use this socket, with the dedicated Codex
login and loopback egress on port 3183. Switching providers affects both, and the
AI summaries with them. The
Backend model label is independent of the actual model selected by the host
analyzer.

## Logs

Status codes, counters and durations only; never the sheet id, the rule or
anything from the workbook. The messages and attributes of the JSON log lines:

```text
Sheet analyzer  op=fingerprint status=ok code=null durationMs=2140
Sheet analyzer  op=analyze status=rejected code=examples durationMs=61022
Sheet analyzer rule rejected: route.kind
Sheet rules run  ready=1 confirmed=0 insufficient=0 failed=0 deferred=0 analyses=1 durationMs=64310
```

Check the state without selecting `rule`:

```sql
SELECT running_since, budget_day, budget_used FROM sheet_rule_state;
SELECT status, last_error, count(*) FROM sheet_rules GROUP BY 1, 2 ORDER BY 1, 2;
```

To retry one failed sheet at once, an admin sets its `updated_at` back by a
day; the next `POST` queues it with fresh attempts.

## Tests

In `internal/feature/sheets`, `service_test.go` covers eligibility errors, the
run state machine, budget, staleness and the fingerprint check, the per-user
limit, the lease, its takeover and an invalid configuration on PostgreSQL
with a fake analyzer; `shape_test.go` the rule allowlist; `analyzer_test.go`
the framing, every status and timeout against an in-process unix socket
server; `http_test.go` both routes, allowed and denied.
