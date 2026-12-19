# Private sheet connections

Wire changes follow the [compatibility rule](compatibility.md). See
[ADR 0050](../decisions/0050-sheet-connections.md) and [privacy](privacy.md).

The phone synchronizes eligible existing and new choices automatically
while the owner has at least one connected self-hosted ITMO.Widgets agent.
There is no sync switch. A previously connected agent qualifies too. The
phone must confirm that exactly one row contains the owner's ISU. A name
match, another student, an ambiguous ISU or a manually selected row without
that confirmation stays local.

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

The choice is global for this account, not per device. A connected agent
does not by itself have permission to read even a projection. The connections
module separately checks the agent's current `watch:marks` grant and its
prerequisites. All authorised agents see the same inputs to the chosen
formula. There is no per-agent settings queue, acknowledgement or history.

| Method and route | Input |
|---|---|
| `GET /api/sheets/connections` | None |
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

## Membership and conflict handling

- Membership means a claimed, non-revoked `AGENT` connection of the active
  self-hosted `itmo-widgets-agent` registry entry. The legacy null registry
  id counts only for membership. An unclaimed QR, MCP server, web session
  or different client does not count. A heartbeat, a working ITMO session
  and a watch grant are not required to keep settings.
- The first phone GET with an agent creates an empty snapshot at revision 0
  with a random generation. This works for existing accounts without a bulk
  import. An agent read before this first GET returns an empty plan; neither
  that read nor an edit creates a row. Without an agent GET returns off.
- Disconnecting one of several agents leaves the snapshot alone. The last
  departure, registry suspension or loss of self-hosted status erases it in
  the same transaction. Reconnecting starts with a fresh generation. A
  temporary `AGENT_ENABLED=false` is not a disconnect. With the connections
  module switched off, GET returns off and edits are refused without erasing
  existing rows. Account deletion always erases the snapshot.
- To edit one key, send exactly one `If-Match` header equal to the current
  strong tag, quotes included. Use lowercase UUID text, a colon and the
  unsigned decimal revision without leading zeros. Neither weak tags,
  lists nor `*` are accepted. Every accepted PUT or DELETE consumes that
  revision, even if the value was already the same or absent.
- The owner lock serializes edits and account deletion. Membership is
  locked for each operation. Concurrent writers cannot both advance the
  same revision, even if they edit different keys. After a conflict or a
  lost response, GET again. Never blindly repeat a write with a fresh tag.
  Discard pending edits on a generation change.
- On the same key, use the accepted server choice. For example, if two
  phones select different columns for physics at revision 4, only one
  write succeeds. The other phone gets 409 and reads the winner.
- A rejected explicit edit to a different key may be replanned once.
  The phone must have both complete snapshots from the same generation,
  exactly one revision apart. The edited key must be unchanged and a
  different key must have changed. For example, if only physics changed
  between revisions 4 and 5, a rejected save for maths can use version 5
  after a fresh check. Do not infer this from a lost response, a no-op
  or a gap of several revisions. Never restart an initial import this way.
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
Both formulas share one column mapping per tab. They may reuse a cell, but
not give one column two header hashes or assign the same hash to different
columns on that tab. Neither formula may read `keyColumn` on `tabGid`.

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
  - `sheet_sync_limit`: the result exceeds an owner limit;
  - `sheet_sync_format`: a stored connection uses an unsupported format.
