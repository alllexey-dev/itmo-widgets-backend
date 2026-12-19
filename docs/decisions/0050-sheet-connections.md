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

**Offline edits.** A generation fences writes after opt-out. Timestamps
resolve concurrent edits, with a tombstone winning ties so a late upload
cannot silently restore a deletion. Never automatically replay the separate
enable action: there is intentionally no generation to check while off.
Erasure on opt-out and account deletion includes tombstones.
