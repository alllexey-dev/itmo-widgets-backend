# 0050 Opt in separately to private sheet connection sync

**Decision.** Amend the app's local-only rule (0014) for a narrow [sync
contract](../contracts/sheet-connections.md). New and existing connections
stay local unless the owner explicitly enables sync. Only a row confirmed
by the owner's own ISU qualifies. A name, a row number or a repeated key is
not enough. Neither the user's identity nor a row selector is submitted:
a phone must resolve the owner's ISU again on restore.

**Why.** The configuration can survive a reinstall or a device change
without storing grades, names, headers or a sheet on Backend. The sheet
ID itself still identifies a resource and a header digest is not a promise
of anonymity. Restrict reads and writes to the owner's phone bearer.
This is not consent for an agent, an AI analysis or sharing with a flow.

**Agents.** Project the distinct input cells of the chosen total when
an authorised agent reads the settings. Every such agent sees the same
plan, with no row selector or formula. There is no delivery record or
per-agent revision; the next read sees additions and removals.

**Concurrency.** Store one settings object per opted-in account. The
generation changes on each new opt-in; its revision covers the entire
object. A strong `If-Match` precondition lets one key change without
trusting device clocks, remembering deletions or tracking individual
writers. A concurrent edit anywhere invalidates an older snapshot. After
a conflict or a lost response the server snapshot wins: re-read it
without replaying the old edit. Leave unknown formats untouched.

**Erasure.** Opt-out revokes sheet watching and removes the entire row.
Account deletion also removes it. Never replay a generation-less enable
automatically: while off there is no generation against which to check it.
