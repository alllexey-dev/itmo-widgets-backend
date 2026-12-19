# 0049 Match public spreadsheets against verified flows

**Decision.** The link editor can preview a public sheet and the server
recomputes the match for the submitted revision. A link remains the
author's choice. Only a moderator or the established approval policy
can publish it. A match never grants access or chooses a wider audience
on its own.

**Evidence.** A student can upload an arbitrary schedule. Use it only to
bound candidate flows to one subject and period. The server takes names
and numbers from the existing on-demand ISU cache only if a fresh list
includes the caller. A name and initial can be ambiguous; prefer student
numbers and never guess between namesakes. The names expire with the
membership rows. This amends the numbers-only cache in
[0010](0010-review-verification.md).

**Boundary.** Never fetch an arbitrary submitted URL. For a spreadsheet,
construct anonymous Google export requests from a validated id; this is
the exception to the no-download policy in
[0008](0008-community-moderation.md). No request for a private save.
Process the workbook in memory and discard it. Only aggregates go to
the author and moderators. Suppress small samples and incomplete unions
and limit both frequency and concurrency. Exact aggregates can still
be compared across different sheets: they are available only for the
author's own verified flows, not a way to query another flow by id.

The [contract](../contracts/subject-links.md#sheet-matching) specifies
the thresholds, fixed limits and behavior when the evidence is missing.
