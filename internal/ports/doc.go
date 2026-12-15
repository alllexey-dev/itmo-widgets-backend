// Package ports holds the Go interfaces of every call one feature makes into another
// (docs/go-rewrite/features.md, sections 1 and 6). In Kotlin these were direct bean calls; in Go a feature
// package never imports another feature package, so each cross-feature call goes through an interface here.
//
// Rules:
//
//   - A feature package (internal/feature/<name>/...) imports ports, wire and platform/*, never another feature.
//     internal/app/wire_<feature>.go binds each provider's implementation to the consumers that need it.
//   - One file per provider feature: <provider>.go holds the interfaces that feature implements and the plain types
//     that cross them. Only that feature's unit edits its file; a consumer that needs a new method asks the owner
//     (or adds it and tells the owner, who implements it). auth.go only re-exports the security ports of
//     internal/platform/auth; shared.go holds the one row type several providers return.
//   - Interfaces are small and named by what the consumer needs. A provider may implement several with one type.
//   - Types: a wire DTO (internal/wire) where the Kotlin method returns or takes a wire model; otherwise a minimal
//     Go struct here that mirrors the Kotlin signature. ISU numbers are int (as in internal/wire), uuid ids are
//     uuid.UUID, instants are time.Time (UTC), days are jsonx.LocalDate.
//   - Every method takes ctx first and returns error last. "Not found" and business refusals are *apierr.Error
//     values, exactly where the Kotlin method throws the matching ServiceException.
//
// Transactions travel in ctx (internal/platform/db). Each method's doc states what it expects:
//
//   - "joins the caller's tx": runs in the transaction of ctx when there is one, else in its own short one
//     (Kotlin @Transactional REQUIRED or readOnly, or no annotation on a repository read). Callers that read and
//     then write rely on this to see their own writes.
//   - "requires the caller's tx": must be called inside a transaction (row locks with SELECT ... FOR UPDATE, writes
//     that must commit with the caller's); outside one it fails with db.ErrNoTransaction (Kotlin MANDATORY, or a
//     lock whose meaning depends on the caller's transaction).
//   - "own tx": always commits on its own, whatever ctx carries (Kotlin REQUIRES_NEW; db.InNewTx).
//   - "no tx": does network I/O or long work and must not be called inside a transaction (Kotlin NOT_SUPPORTED, or
//     an upstream call guarded by isActualTransactionActive). Call it after commit (db.AfterCommit) or from a job.
//
// What is not here on purpose:
//
//   - The request-recording hooks (client versions of push, client activity of clients, active weeks of activity)
//     are httpx.Hook values each feature hands to internal/app; none of them calls another feature in Kotlin.
//   - Feature usage rows are stats.UsageSource values (internal/platform/stats) each feature registers; admin gets
//     the list from internal/app, not through a port.
//   - The admin audit writer is internal/platform/audit (re-homed from AdminAuditService); AdminAccess is the users
//     port Roles; the admin rows of AdminRows.kt are declared here by the feature that builds them.
package ports
