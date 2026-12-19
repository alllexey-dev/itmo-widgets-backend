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

The choice is global for this account, not per device. The owner edits
it on a phone. An agent separately authorised for `watch:sheets` may poll
the current read-only watch list through the connections module. All
such agents see the same inputs to the chosen formula. There is no
per-agent settings queue, acknowledgement or history. Disabling sync
also revokes the grant under the owner lock when connections is present.

| Method and route | Input |
|---|---|
| `GET /api/sheets/connections` | None |
| `PUT /api/sheets/connections/sync` | JSON `{enabled, generation?}` |
| `PUT /api/sheets/connections/{subjectId}/{periodKey}` | `If-Match` and JSON `{connection}` |
| `DELETE /api/sheets/connections/{subjectId}/{periodKey}` | `If-Match`, no body |

No route accepts query parameters. Every HTTP 200 returns the full
`SheetConnections` snapshot in the envelope's `data`:

- Off is exactly `{"enabled":false,"generation":null,"revision":0,"entries":[]}`.
- On has `enabled:true`, a nonzero UUID `generation`, a nonnegative int64
  `revision` and all active `entries`, ordered by numeric subject ID then period.
  Each entry is `{subjectId, periodKey, connection}`. Absence means deletion.
- While on, the response header `ETag` is the quoted generation and revision
  of the entire snapshot, for example `"00000000-0000-4000-8000-000000000791:3"`.
  Off has no tag. All successful responses have `Cache-Control: no-store`.

## Consent and conflict handling

- A deliberate enable with `enabled:true` and absent or null generation
  creates a random generation at revision 0 if off. Repeating while on keeps
  the generation, revision and entries. A supplied generation must be current.
- Disable with `enabled:false` and the current generation. This does not depend
  on the latest revision: the owner can always erase the entire generation,
  including unreadable configurations. Revoking sheet watching and deleting
  the row are one transaction. A later opt-in starts empty with a fresh UUID.
- Never enqueue or automatically retry an enable. The server cannot tell a
  replay of a generation-less enable from a new opt-in. Read the current
  state after an uncertain result and ask again if needed. Ordinary edits
  never enable sync.
- To edit one key, send exactly one `If-Match` header equal to the current
  strong tag, quotes included. Use lowercase UUID text, a colon and the
  unsigned decimal revision without leading zeros. Neither weak tags,
  lists nor `*` are accepted. Every accepted PUT or DELETE consumes that
  revision, even if the value was already the same or absent.
- The owner lock serializes changes, opt-out and account deletion. A GET
  reads one snapshot. Concurrent writers, even on different keys, cannot
  both advance the same revision. On a conflict or a lost response, GET
  again and adopt the server snapshot. Do not retry the old operation with
  a fresh tag. Discard old pending edits on a generation change.
- GET passes unknown connection versions through. Clients must not turn
  unreadable entries into deletes. This server accepts only format 2 and
  refuses all individual edits if any stored entry uses another version.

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
128 active keys and 1 MiB for the complete settings object as rendered by
PostgreSQL (`octet_length(settings::text)`), including its keys and separators
but excluding the API envelope. Deleting a key frees its slot and bytes.

## Errors

- 400 `invalid_request`: invalid parameters, body or submitted shape, including
  missing, malformed or repeated `If-Match`. JSON bodies require
  `application/json` (415 otherwise).
- 401 `unauthorized`, 403 `not_enrolled`, `access_denied` or `client_session`
  per the normal authentication rules.
- 409 `conflict`, with one of these messages and no partial changes:
  - `sheet_sync_revision`: the tag is stale or syncing is off;
  - `sheet_sync_generation`: missing or stale generation on the switch;
  - `sheet_sync_limit`: the result exceeds an owner limit;
  - `sheet_sync_format`: a stored connection uses an unsupported format.
