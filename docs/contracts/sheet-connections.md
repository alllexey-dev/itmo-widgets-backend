# Private sheet connections

Wire changes follow the [compatibility rule](compatibility.md). See
[ADR 0050](../decisions/0050-sheet-connections.md) and [privacy](privacy.md).

Sync is off by default for every account. Connecting to ITMO.Widgets, signing
in, connecting a spreadsheet locally and enabling AI rules do not enable sync.
Only a separate, explicit opt-in permits the app to upload eligible existing
and new connections. The phone must confirm that exactly one row contains
the owner's ISU. A name match, a different student, an ambiguous ISU, or a
row chosen manually without that confirmation stays local.

The scope key is the bearer owner's account, positive `subjectId` (int64)
and `periodKey` (four-digit nonzero-leading study year and half, for
example `2026-1` or `2026-2`). The API accepts no owner or row identifier.
Format 2 means the owner by ISU only. The server validates configuration
shape, not sheet contents: it never downloads a workbook for this feature.
A restoring phone must confirm the same unambiguous owner match before use.
The first value on a new device establishes a local baseline, not a notification.

## App-only routes

An enrolled ITMO.ID bearer is required. No connection token or cookie,
including the web's `user` scope, may read or write. The
[client session rule](connections.md#the-client_session-rule) still applies.
These routes are independent of `SHEET_RULES_ENABLED`. They neither create a
shared link nor request analysis, and grant no agent access.

| Method and route | Input | HTTP 200 envelope data |
|---|---|---|
| `GET /api/sheets/connections` | None | `SheetConnections` |
| `PUT /api/sheets/connections/sync` | JSON `{enabled, generation?}` | `SheetConnections` |
| `PUT /api/sheets/connections/{subjectId}/{periodKey}` | JSON `{generation, updatedAt, connection}` | Winning entry |
| `DELETE /api/sheets/connections/{subjectId}/{periodKey}` | Query `generation` and `updatedAt`, once each, no body | Winning entry |

`SheetConnections` has `enabled`, `generation` (UUID or null), and `entries`
ordered by subject then period, including tombstones. Off is exactly
`{enabled:false, generation:null, entries:[]}`. Each entry is
`{subjectId, periodKey, updatedAt, connection}`; a null connection means deleted.

## Consent and conflict handling

- A deliberate enable with `enabled:true` and absent or null generation
  creates a random generation if off. Repeating while on keeps that generation.
  A non-null generation must always be current.
- Disable with `enabled:false` and the current generation. This erases the
  generation, configurations and tombstones together. A subsequent opt-in
  starts empty with a new UUID. Ordinary PUT and DELETE never enable sync.
- A generation-less enable is an explicit user action, not an offline edit.
  The server cannot tell a replay of it from a new opt-in. Never queue it or
  automatically retry it after a failure. Read the current state and ask again
  if necessary. Discard old queued edits on a generation change; do not
  rewrite them with the new generation.
- `updatedAt` is the edit's original positive Unix epoch time in milliseconds,
  no more than five minutes ahead of server time. Do not refresh it on retry.
  Newer edits win. At equal time a delete beats a put; otherwise the stored
  row wins. Even a delete before a put records a tombstone. Apply the returned
  winner, not necessarily the submitted edit.
- The owner row lock serializes changes, opt-out and account deletion. A GET
  reads a single database snapshot. Unsupported connection versions must be
  left untouched by the client: never replace an unreadable row with a delete.
  This server only writes format 2 and refuses to replace or delete a stored
  configuration of another format. Explicit opt-out still erases everything.

## Format 2

- `format`: integer 2. `sheetId`: 20 to 128 ASCII letters, digits, underscores
  or hyphens, not a URL. Optional `linkId` is a nonzero UUID, not a grant.
- `tabGid`: integer 0 through 999999999999. `keyColumn`: zero-based integer
  0 through 18277. `choice`: `AUTO`, `AUTO_CHECK`, `MANUAL` or `AI`.
- `formula` and optional `official`: a `direct` or `computed` kind and a root
  `node`. Direct must be a cell. Computed also requires `blanks`, either
  `PRESERVE` or `IGNORE_BLANK_INPUTS`. Each formula references at least one cell.

| Node op | Fields |
|---|---|
| `cell` | `gid`, `column` with the same bounds as above; `headerHash` is 64 lowercase hexadecimal characters |
| `number` | `value`, a finite numeric constant with absolute value at most 1000000, at most 32 characters on input |
| `sum`, `multiply`, `min`, `max` | `args` of 1 to 64 nodes |
| `subtract`, `divide` | Exactly two `args` |
| `round` | One argument in `args`, `digits` from 0 to 6 |

Optional fields and unused fields of a node may be null. Other keys, duplicate
keys, extra values, type coercions and arbitrary text fields are rejected.
Maximum depth 12 (root 1), 256 nodes and 50 distinct tab IDs including
`tabGid` across both trees. PUT bodies are at most 64 KiB. Per owner,
128 keys including tombstones and 1 MiB of compact live configurations
before envelope and entry metadata. Free space by editing or deleting
live configurations; a tombstone retains its key until explicit opt-out.

## Errors

- 400 `invalid_request`: invalid parameters or payload, unsupported submitted
  shape or local body limit. 400 `invalid_request_data` (`sheet_sync_time`):
  invalid edit time. JSON bodies require `application/json` (415 otherwise).
- 401 `unauthorized`, 403 `not_enrolled`, `access_denied` or `client_session`
  per the normal authentication rules.
- 409 `conflict`: `sheet_sync_generation` when off, missing a required opt-out
  generation or using a stale one; `sheet_sync_limit` when the resulting set
  exceeds either owner limit; `sheet_sync_format` for an unsupported stored
  version. No partial edits on failure.
