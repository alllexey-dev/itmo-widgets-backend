# 0050 Keep private sheet choices while an agent is connected

**Decision.** Amend the app's local-only rule (0014) for a narrow [sync
contract](../contracts/sheet-connections.md). Sync existing and new choices
automatically while a claimed self-hosted ITMO.Widgets agent is connected.
Only a row confirmed by the owner's own ISU qualifies. A name, a row number
or a repeated key is not enough. Neither the user's identity nor a row
selector is submitted: a phone must resolve the owner's ISU again on restore.

**Why.** Multiple devices and authorised agents need one current selection.
Backend stores no grades, names, raw headers or workbook. The sheet ID can
still identify a resource and a header digest is not a promise of anonymity.
Only the owner's phone bearer can read or edit the full snapshot.

**Agents.** A connection is not a watch grant. Only an independently
authorised agent with `watch:marks` may read the distinct input cells of
the chosen total. Every such agent sees the same plan, with no row selector
or formula. There is no per-agent revision or event: poll the latest plan.

**Concurrency.** An eligible phone GET creates one empty generation if needed.
A strong `If-Match` on its revision allows an edit to one key. A concurrent
edit anywhere invalidates an older snapshot. After a conflict or a lost
response the server snapshot wins: re-read it without replaying the old edit.
Leave unknown formats untouched.

**Erasure.** V46 enforces cleanup on the connection and registry tables,
including when a previous server image performs the revocation. Neither a
heartbeat nor an ITMO session expiry changes eligibility. Losing the last
agent or deleting the account erases the row. A new generation rejects
edits queued before the disconnect.
