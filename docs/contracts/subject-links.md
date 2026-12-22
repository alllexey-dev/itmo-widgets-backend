# Subject links and moderation

Wire changes follow the [compatibility rule](compatibility.md).

Authenticated students keep HTTPS links per subject and period and share them
with one of their schedule flows or everybody. Backend never requests the
submitted URL itself; [sheet matching](#sheet-matching) builds requests to
Google from a validated sheet id. MyITMO credentials and refresh tokens are not part of this
feature.

## Link model

A link belongs to one owner and one `(subjectId, periodKey)`. The period key is
`YYYY-S`: `YYYY` is the start of the academic year, `S` is 1 for
September–January and 2 for February–August (`periodKey` in `internal/feature/schedule`).
The subject and period of a link never change; `subjectName` (1–200 characters)
is display text the owner may update.

| Field | Values |
|---|---|
| `category` | `SCORES`, `QUEUE`, `MATERIALS`, `TASKS`, `RECORDINGS`, `NOTES`, `EXAM`, `CHAT`, `OTHER` |
| `visibility` | `PRIVATE`, `FLOW`, `ALL` |
| `flowId` | required with `FLOW`, null otherwise |
| `title` | optional, trimmed, at most 120 characters; blank means none |
| `url` | see [URL policy](#url-policy) |

A chat is an ordinary link with category `CHAT`; clients show it separately.
Enum values are exact name strings: numbers, unknown names and missing fields
are HTTP 400 before any feature code runs.

## Audiences and flow membership

A `FLOW` link goes to exactly one schedule flow (`flow_id`) of the author in
that subject and period, so two intakes with the same group name never share
links. Flows nest by name: `ФИЗ ПИИКТ 3` (lectures), `ФИЗ ПИИКТ 3.2`
(practice), `ФИЗ ПИИКТ 3.2.1` (labs). A link for `3.2.1` reaches only that lab
group; a link for `3` reaches everybody with the lecture flow. The depth of a
flow is the number of parts of the trailing number of its name (`3` is 1,
`3.2` is 2, `3.2.1` is 3; a name without a number is 1).

The author's flows come from `ports.FlowMembership` (`FlowsOf`, `IsMember`),
which the schedule module implements from the schedule the user uploaded: its
schedule sync records each lesson's flow in `schedule_flows`,
and the rows stay after the lessons are removed. A modified client can upload
any flow, so the schedule only picks audiences and the flows to check; reading
a `FLOW` link needs ISU (below).

Saving a `FLOW` link requires its `flowId` to be one of the author's flows of
the subject and period; otherwise it is HTTP 400 `invalid_request_data` with
the message `audience_unavailable`, and nothing is saved. `FLOW` without a
`flowId`, or a `flowId` with another visibility, is 400 as well. The link row
and every revision store the flow. Another viewer sees a `FLOW` link when the
approved revision's flow is among the viewer's schedule flows of the link's
subject and period **and** ISU lists the viewer among the flow's members
(`ports.IsuFlowMembers`, schedule flow ids are ISU potok ids), so a flow link that is
being widened to everybody stays visible to its flow until the review. The owner
always sees their own links. The member list is the ISU cache of
[ISU verification](../ops/isu-verification.md#flow-link-readers): an unknown
flow or a list older than a day is fetched in the background, a list up to two
days old answers meanwhile, and without any list the read waits up to five
seconds for the fetch; when ISU does not answer in time the link stays hidden
until it does.

### Flow options

A save may carry `flowOptions`: the `audiences` the client offered for the
link, in its order. Without it (older clients) everything works as before.
With it, before anything is written:

- a malformed list is 400 `invalid_request_data`: more than 32 entries, a
  repeated or non-positive `flowId`, a `label` blank or over 200 characters
  after trimming, a negative `typeId`, a `depth` outside 1-10; with `FLOW`
  the chosen `flowId` must be in the list (a null entry is a body error, 400
  `invalid_request`, like any unreadable body);
- when the save creates a revision, every entry must be one of the author's
  flows of the subject and period (`FlowMembership.FlowsOf`), otherwise 400
  `audience_unavailable` and nothing is saved.

A `FLOW` or `ALL` revision stores the list as `flow_options` (jsonb) with
Backend's own `label`, `typeId` and `depth` of each flow; a private save, a
save without a content change and a save without the field store none.
Moderators see it as `SubjectLinkRevision.flowOptions` (null when the client
sent none) and may [approve a `FLOW` revision for another of them, or an
`ALL` revision for one of them](#moderation). Account deletion clears the lists of the links the
placeholder keeps, since they name every flow of the deleted author.

## Revisions and review

The link row holds the owner's current content. Every change of a non-private
link's category, URL, title or visibility creates a revision
(`subject_link_revisions`, sequential `number`) whose content only a
moderator's [approval for a flow](#moderation) changes; a pending revision of the same
link is withdrawn first. Content other students see is always the **latest
approved revision**, never the link row:

| New visibility | Revision | Case |
|---|---|---|
| `PRIVATE` | none; a pending revision is withdrawn | its open case is withdrawn |
| `FLOW` or `ALL`, premoderation off | `APPROVED` at once | resolved `SUBMISSION` case with an `APPROVE` decision, `actor=POLICY`, no moderator |
| `FLOW` or `ALL`, premoderation on | `PENDING` | open `SUBMISSION` case |

`FLOW` is premoderated like `ALL`: the flows come from the schedule the author
uploaded, so a self-declared flow must not reach its members unreviewed. A
pending `FLOW` revision (for sheets, only after a positive
[match](#sheet-matching) to the chosen flow) is also queued for the
[ISU check](../ops/isu-verification.md#flow-links): when ISU lists the author
among the members of the flow and the flow has at most
50 members (a fixed value in `internal/platform/config`), the revision
becomes `APPROVED` and its case is resolved by an `APPROVE` decision with
`actor=POLICY`, no moderator and a note with the flow size. In every other case
it waits for a moderator; ISU never rejects, and a case a moderator already
decided stays as decided. The wire types do not change: the app sees `PENDING`,
then `PUBLISHED`.

The approved revision's visibility and flow decide the audience, so a flow link
widened to `ALL` is not public before a moderator approves it. Editing an
approved public link leaves everybody on the old content until the decision; a
rejected edit leaves them there. Switching a link to `PRIVATE` hides it from
everybody at once. Saving identical content creates no revision.

Revision statuses are `PENDING`, `APPROVED`, `REJECTED`, `WITHDRAWN`; at most one
revision per link is pending.

### Status

Owners see the status of their own links; everybody else only receives
`PUBLISHED` content.

| Status | Condition, in this order |
|---|---|
| `HIDDEN` | a moderator hid the link |
| `PRIVATE` | the link is private |
| `PENDING` | the newest revision waits for review |
| `REJECTED` | the newest revision was rejected; `reviewNote` is the decision note |
| `PUBLISHED` | otherwise |

## Lists

`GET /api/subjects/{subjectId}/links?period=` returns `SubjectLinksResponse`:

- `mine` — the viewer's links in any state with their current content;
- `shared` — other owners' links the viewer sees: not hidden, not private, with
  an approved revision whose audience admits the viewer. Links with the same
  normalized URL collapse into the one with the higher `score` (earlier link on
  a tie). `FLOW` links come first, then `score` descending, then age;
- `previous` — at most 10 approved `ALL` links of `MATERIALS`, `TASKS`,
  `RECORDINGS`, `NOTES`, `EXAM` from earlier periods of the subject, by
  `score`, duplicates collapsed;
- `pinnedId` — the viewer's pin for this subject and period if that link is in
  one of the lists, otherwise null;
- `audiences` — every flow of the viewer in the subject and period as
  `LinkAudience(flowId, label, typeId, depth)`, sorted by depth, then name;
- `premoderation` — whether `FLOW` and `ALL` links wait for review.

`audienceLabel` and `LinkAudience.label` are the flow's schedule name
(`group_name`, e.g. `ФИЗ ПИИКТ 3.2.1`); `typeId` is the schedule lesson type of
the flow. For a link the label comes from the author's flows; it is null for
`PRIVATE` and `ALL`.

## Routes

Responses use `ApiResponse<T>`; the actor always comes from authentication and
every route is 401 `unauthorized` anonymously.

| Route | Body | Response data |
|---|---|---|
| `GET /api/subjects/{subjectId}/links?period=YYYY-S` | — | `SubjectLinksResponse` |
| `POST /api/links/match` | `LinkMatchRequest` | `List<LinkMatchOption>`, see [sheet matching](#sheet-matching) |
| `PUT /api/links/{id}` | `SaveSubjectLinkRequest` | `SubjectLink` (owner view) |
| `DELETE /api/links/{id}` | — | empty object |
| `PUT /api/subjects/{subjectId}/links/pin` | `PinSubjectLinkRequest` | `SubjectLinksResponse` |
| `PUT /api/links/{id}/vote` | `ResourceVoteRequest` | `SubjectLink` |
| `POST /api/links/{id}/report` | `ModerationReportRequest` | `SubjectLink` |
| `GET /api/users/me/restrictions` | — | active `UserRestriction[]` |
| `GET`, `POST /api/links/{id}/sheet-rule` | - | `SheetRuleResponse`, see [sheet rules](sheet-rules.md) |

- `PUT /api/links/{id}` creates the link under the client-generated UUID or
  edits the caller's own link. Another owner's link is 403
  `permission_denied`; a different subject or period is 400.
- `DELETE` removes the caller's own link (403 for another owner, no-op when it
  does not exist). Open cases of its revisions are withdrawn and their reports
  removed; votes and pins cascade.
- `pin` accepts only a link from the caller's own lists for that subject and
  period (404 otherwise); an absent `linkId` clears the pin.
- `vote` accepts `-1`, `1` (replaces the previous vote) and `0` (removes it).
  Own links are 409, invisible ones 404. The link's `score` is the sum of votes.
- `report` reports the revision the caller currently sees; own links are 409.

### DTOs

| Type | Fields |
|---|---|
| `SubjectLink` | `id`, `subjectId`, `subjectName`, `periodKey`, `category`, `url`, `title?`, `visibility`, `flowId?`, `audienceLabel?`, `status`, `reviewNote?`, `score`, `myVote` (-1/0/1), `isMine`, `reportedByMe`, `author?` (`UserData`, null on own links), `updatedAt` |
| `SubjectLinksResponse` | `mine`, `shared`, `previous`, `pinnedId?`, `audiences`, `premoderation` |
| `LinkAudience` | `flowId`, `label`, `typeId`, `depth` |
| `SaveSubjectLinkRequest` | `subjectId`, `subjectName`, `periodKey`, `category`, `url`, `title?`, `visibility`, `flowId?`, `flowOptions?` (`LinkAudience[]`, [flow options](#flow-options)) |
| `PinSubjectLinkRequest` | `periodKey`, `linkId?` |
| `ResourceVoteRequest` | `value` |
| `SubjectLinkRevision` | `id`, `linkId`, `number`, `category`, `url`, `title?`, `visibility`, `flowId?`, `status`, `submittedAt`, `decidedAt?`, `note?`, `flowOptions?`, `match?` |
| `SubjectLinkTarget` | `targetType: "SUBJECT_RESOURCE"`, `revision`, `link`, `author`, `reports`, `submitterHistory`, `published` (`PublishedSubjectLink[]`) |
| `PublishedSubjectLink` | `link: SubjectLink`, `sameUrl`, `caseId?` |

For the owner `SubjectLink` carries the current content and `updatedAt` of the
link row; for others the approved revision's content and decision time. Null
optional fields are serialized as `null`.

## Limits and restrictions

- Saving a non-private link requires the `SUBMIT_RESOURCES` capability; voting
  requires `VOTE`, reporting `REPORT`. A restricted action is 403 `restricted`.
  Private links, deletion, saving others' links and pins stay available.
- Every new revision counts against `dailySubmissionLimit` (default 20) over a
  rolling 24 hours; the limit is 409. Saving without a content change does not
  count.
- Reports follow `dailyReportLimit` and are unique per revision and reporter.

## Moderation

Case targets are revisions (`targetType = SUBJECT_RESOURCE`). The links module
implements `ports.ModerationTarget` (`internal/feature/links/target.go`); reports, roles, cases, settings, decisions and
restrictions are the shared machinery and know nothing about links.

| Action | Effect on the revision's link |
|---|---|
| `APPROVE` | a pending revision becomes the shown content; an approved one stays as is. With `flowId` (a `FLOW` or `ALL` revision) the revision is shown to that flow instead, see below |
| `REJECT` | a pending or approved revision is rejected; others fall back to the previous approved content, if any |
| `HIDE` / `RESTORE` | sets / clears `hidden_at`; a hidden link is shown to nobody but its owner (`HIDDEN`) |
| `DISMISS` | dismisses the revision's active reports |
| `RESTRICT_USER` | restricts the author (handled by the moderation module) |
| `HIDE_ALL_BY_USER` | hides every published link of the author and rejects their pending revisions; private links stay; the initiating case stays open, other cases of rejected revisions are withdrawn and name the decision (`withdrawn_by_decision`) |

`ModerationDecisionRequest.flowId` is only valid with `APPROVE` of a `FLOW`
or `ALL` revision that has [flow options](#flow-options), and must be one of
them; anything else is 400 `invalid_request_data` and decides nothing. The
revision's `flow_id` becomes that flow, so its content reaches that flow's
members, not the submitted flow's or everyone's: a `FLOW` revision moves to
another flow, an `ALL` revision is narrowed and becomes `FLOW`. The link row
follows when it still holds that revision's content (the revision is the latest
and the link has the same visibility and flow), so the owner sees the audience
others see. The submitted flow stays in the decision's snapshot
(`prior_flow_id`, null for an `ALL` revision) and the chosen one in
`ModerationDecision.flowId`; the flow the revision already has is a plain
`APPROVE` with a null `flowId`. A pending revision becomes `APPROVED` as with a
plain approval; an approved one only changes its audience. Backend decides: the
moderator only picks from the stored list, which only has the author's flows.

An undo writes the snapshot back: the revision and, by the same rule, the link
return to the submitted flow, or to `ALL` when the snapshot has no flow. The
snapshot needs no visibility of its own: `ck_subject_link_revisions_flow` and
`ck_subject_links_flow` tie `FLOW` to a non-null `flow_id`, so among the two
audiences a decision can move between, the flow decides the visibility.

Terminal decisions resolve the case; `RESTRICT_USER` and `HIDE_ALL_BY_USER`
keep it open, and `HIDE` and `RESTORE` may append to a resolved case: that is
how a moderator takes down an approved link nobody reported. At most one case is
open per revision. A `REPORTS` case opens once `reportThreshold` distinct active
reporters report the shown revision; a `VOTES` case once the link's score falls
to `voteThreshold`. Switching premoderation off approves every open
`SUBMISSION` case whose link is not hidden, recording the acting moderator;
a moderator's own submissions wait for another moderator, because only an
admin decides a case about their own content ([admin](admin.md)).

`SubjectLinkTarget.link` shows the content other students currently see (the
reviewed revision before the first approval) with the owner-side status;
`revision` is the reviewed content. `submitterHistory` counts the author's
approved and rejected revisions, their dismissed reports and active
restrictions. Reporter identities never leave Backend. `published` lists at most 50 other
links of the subject and period that are published now (`FLOW` and `ALL`, not
hidden), so a moderator can spot a repeat: links with the normalized URL of the
reviewed revision first (`sameUrl`), then by category, score and age. The
reviewed link itself is never in it. `caseId` is the case a moderator hides
that link through: the open case of its shown revision, else the latest
resolved one; null when there is neither. Deleted links leave
their cases and decisions with `target = null`.

A moderator's `APPROVE`, `REJECT`, `HIDE`, `RESTORE` or `DISMISS` can be
[undone](admin.md#undo-a-decision) for 10 minutes. `TargetState.after` is the
one rule of what each of them leaves on a revision and its link; the decision
records the state it found (the revision's status, `decidedAt`, note and flow,
the link's `hidden_at` and `updated_at`) and its case's `resolvedAt`, and
`DISMISS` marks the reports it dismissed. `ModerationTarget.revert` writes that
state back and makes those reports active again; the shared machinery checks
first, under the locks of a decision, that the target is still what the
decision left. Any owner edit moves the link's `updated_at`, so a new revision,
a switch to `PRIVATE` or a subject rename refuses the revert, as does a
decision of another case that changed the revision or the hiding.

Mutations take the transaction-scoped advisory lock of the target type before
user and link row locks, which serializes threshold counting and policy
switches. Timestamps use the injected `Clock`.

### Settings

`ModerationSettings(policies)` is keyed by target type; a PUT must contain every
type and is validated before any write. Values are stored as
`<TYPE>.<suffix>` rows in `moderation_settings`; missing keys use the defaults.
Moderators and admins read the settings; only an admin changes them, and each
change is audited ([admin API](admin.md)).

| JSON field | Suffix | Default | Validation |
|---|---|---|---|
| `premoderation` | `premoderation` | true | boolean |
| `reportThreshold` | `report_threshold` | 3 | at least 1 |
| `voteThreshold` | `vote_threshold` | -3 | at most -1 |
| `dailySubmissionLimit` | `daily_submission_limit` | 20 | at least 1 |
| `dailyReportLimit` | `daily_report_limit` | 10 | at least 1 |

Reads cache a policy for 30 seconds; mutations read the committed policy under
the type lock, and updates clear the cache when the transaction completes.

## Sheet matching

`POST /api/links/match` previews the available audiences for a public
spreadsheet. It neither publishes a link nor decides who can see it.
Send `url` (the canonical Google Sheets URL for the workbook ID),
`subjectId` and `periodKey`, never the pasted query or fragment, a title,
the workbook, the viewer's identity or a roster.
The service uses the same [URL policy](#url-policy) and period validation
as a save. Only an enrolled author who can submit links may match. The
web's `user` scope works; a connection with `links:read` cannot post.
A missing subject in the caller's schedule is 403, more than 32 flows or
a malformed URL or period is 400. A private save never performs a match.

The response data starts with ALL (`flowId: null`, [everyone](#everyone)), then one row per flow
in the order of `audiences`. The identifiers come from the caller's own
schedule for the requested subject and period. An upload cannot grant
access: [ISU](../ops/isu-verification.md#flow-link-readers) must list the
caller on a fresh roster of each flow. Unverified flows return no counts.

| Field | Meaning |
|---|---|
| `flowId` | Flow number or null for ALL |
| `audienceSize` | Roster size; for ALL the size of the [sample](#everyone), not of the subject |
| `sheetPeople`, `matched` | Distinct students found in the workbook and how many belong to this option |
| `level` | `STRONG`, `PARTIAL`, `NONE` or `UNKNOWN` |
| `reason` | Null for a verdict; a short code for `UNKNOWN` |
| `suggested`, `tie` | The single proposed choice if any, and whether it tied with an identical flow |

A missing count is null, not zero. With fewer than five members or five
identified people there are no match counts; a small roster also has no
size. Exact counts on larger sets are not anonymous
under repeated comparisons. Previews and matching saves share a limit of
60 checks per user per hour per process (preview returns 429 when spent);
eight checks at most may run together per process. Matching is not a
general membership lookup.

With the service connected, a client compares the sheet as soon as its editor
shows an address, whatever audience is selected: an entered address, a link
opened for editing (a private one too) and an address the editor itself took
from the clipboard. A change of audience does not need another comparison.
The response is transient. Do not change visibility on a suggestion, block
save on the result or reuse it for moderation.

The downloader reads only a public Google sheet. It constructs the
`htmlview` and per-tab CSV export URLs from the parsed sheet id and
numeric tab ids, without cookies or credentials. Up to ten distinct CSV
tabs download concurrently after the tab list. A single 15-second
deadline covers the whole workbook, so with the ISU wait a preview may take
20 seconds: a client waits longer than that. Limits: 100 tabs, 32 MiB accepted in
total, 2,000,000 cells and 4,096 columns per row. Each in-flight response
has its own 8 MiB read cap before it counts against the workbook. Only
HTTPS redirects to the same Google Docs path or to a Google Sheets
export shard are followed (at most five hops per request). A failed
download or parse cancels outstanding requests and discards all partial
counts. Unknown reasons include `NOT_GOOGLE`, `PRIVATE`,
`NOT_TABLE`, `TOO_LARGE`, `TIMEOUT`, `UNAVAILABLE`, `NO_PEOPLE`, `NO_NAMES`,
`NO_AUDIENCE`, `TOO_FEW_PEOPLE` and `RATE_LIMITED`.

An ISU column takes precedence over names across the whole workbook.
Numbers are six digits without a leading zero, in a column with an ISU
header (including `Таб. номер`, `Табельный номер` and `№ таб.`) or two
distinct known numbers. Otherwise recognise names in
one cell or in adjacent surname, first name and optional patronymic
columns. Require a name header, two distinct known people, or five
different capitalised names with at least two using initials or a
patronymic. Compare lower-case names with whitespace collapsed and
`ё` mapped to `е`. Match surname and first initial, using fuller names
to disambiguate. Never assign an ambiguous name to a student. Count
each ISU once and unresolved names once per normalised spelling.

For a flow, at least 80% of the sheet in the flow **and** at least 50% of the flow
in the sheet is `STRONG`, only one is `PARTIAL`, neither is `NONE`.
Only positive matches are suggested. At equal level prefer a flow over
ALL, then more matches, then a smaller audience, then smaller depth and
lower flow id. A tie between identical flows marks the winning row.

### Everyone

ISU lists only the author's own flows, one or two of the dozens a subject may
have, so they say nothing about everyone. ALL is measured on a sample
instead: the people whose uploaded schedule has the subject in the period,
in any flow (`FlowMembership.StudentsOf`), except the members of the author's
confirmed flows. Users of the app gather in a few flows, so with them a sheet
of the author's lecture flow alone looked like one of the whole subject.
`audienceSize` is the size of the sample and `matched` how many of it the
sheet lists, by the same numbers or names; with names, people without one are
left out, and a spelling that also fits a member of the author's flows counts
for nobody of the sample.

There is an estimate only when ISU confirmed the author in a flow of at least
five people and the sample has at least five. Otherwise the reason is `NO_AUDIENCE` and there is no size.
At least 50% of the sample in the sheet is `STRONG`, at least 20% `PARTIAL`,
less is `NONE`; the share of the sheet in the sample means nothing. Anyone
can upload any schedule, so the estimate is a hint: an ALL link always waits
for a moderator.

For each new shared revision of a `SCORES` link (including a Drive file) or
an explicit Google Sheets link in any category, `PUT /api/links/{id}` queues
an independent match. It returns without waiting for ISU rosters or Google.
Repeating an unchanged save creates no new check. The caller cannot supply
a verdict and the server never reuses a preview of a mutable workbook.

The leader job `links.match` starts after commit and also checks the queue
every 30 seconds, including after a restart. If all slots are busy, a later
run picks up the work without charging another check. Each read runs outside
a transaction. Changes to the link, account deletion and moderator decisions
take precedence over an in-flight result. The server stores only aggregates,
not the workbook or parsed people. Moderators see them in
`SubjectLinkRevision.match`, null while queued, on old revisions and on
ordinary links. The normal link response has no match field.

With premoderation on, only `STRONG` or `PARTIAL` for the **chosen** flow
permits the normal ISU check, which still checks author membership and the
50-person cap.
Other sheet cases await a moderator. The suggestion never changes the
submitted audience. Turning premoderation off still publishes at once.

## URL policy

The URL policy (`internal/feature/links/urlpolicy.go`) is syntax only and accepts any HTTPS host. It rejects other
schemes, user info, ports other than 443, whitespace and control characters, and
input or ASCII forms over 2000 characters. Internationalized hosts are converted
to Punycode.

- Google Sheets `docs.google.com/spreadsheets/d/{id}` normalize to the sheet ID;
  the account-specific `/spreadsheets/u/{n}/d/{id}` form does too. Published
  `/spreadsheets/d/e/...` pages are ordinary links, not sheet exports.
  The opened sheet URL keeps a numeric `gid` from the query or fragment as `#gid=`.
- Google Drive files `drive.google.com/file/d/{id}` (also `/file/u/{n}/d/{id}` and
  `/open?id={id}`, an id of 20-128 characters) normalize to the sheet of that ID: an
  `.xlsx` uploaded to Drive exports at the Sheets address. The opened URL is
  `https://drive.google.com/file/d/{id}/view`. `V36__drive_file_links.sql` moved the
  links stored before.
- Other links get a lowercase host and lose the fragment, a trailing path slash,
  `utm_*` and `fbclid` parameters; other query parameters stay.

`normalized_url` drives duplicate collapsing in lists; different owners may
keep the same URL.

## Schema

`V4__subject_links.sql` creates the moderation tables (`user_roles`,
`moderation_cases`, `moderation_decisions`, `user_restrictions`,
`moderation_settings`, `moderation_reports`) and `subject_links`,
`subject_link_revisions`, `subject_link_votes`, `subject_link_saves`,
`subject_link_pins`, `schedule_flows`; `V6__drop_subject_link_saves.sql`
drops `subject_link_saves` again, since saving others' links is gone.
`subject_links` and `subject_link_revisions` carry `flow_id`, set exactly when
the visibility is `FLOW`. Revisions, votes and pins cascade with their link;
flows cascade with their user. Polymorphic case and report targets have no
foreign key: the link service withdraws cases and removes reports when a link
is deleted. `V33__moderation_decision_reverts.sql` adds the `prior_*` snapshot
of `moderation_decisions` (all null for decisions that cannot be reverted and
for those taken before it), the insert-only `moderation_decision_reverts`,
`moderation_reports.dismissed_decision_id` and
`moderation_cases.withdrawn_by_decision`. `V37__link_flow_options.sql` adds
`subject_link_revisions.flow_options` (a JSON array, only on `FLOW` and `ALL`
revisions), `moderation_decisions.flow_id` (a moderator's `APPROVE` with a
snapshot only) and `prior_flow_id` in the snapshot, filled for the snapshots
taken before it from their revision. `V45__link_sheet_match.sql` adds
`subject_link_revisions.sheet_match`, cleared together with the flow
options on account deletion. An empty array on a current shared revision
queues the check; a completed check always has at least the ALL row.
SQL NULL is not work, so old revisions are never backfilled.

## Tests

In `internal/feature/links`, `service_test.go` covers visibility by nested
flows, flow options, approving for another flow and narrowing a public link to
a flow with their undo, premoderation,
edits under review, hiding, duplicates, previous periods, restrictions, limits,
votes, pins, deletion and author-wide hiding on PostgreSQL;
`match_test.go` and `matchqueue_test.go` cover preview, a blocked download
during PUT, leader failover, edits and decisions during matching;
`security_test.go` pins anonymous denial and the exact JSON
keys; `urlpolicy_test.go` the URL syntax; `store_test.go` the queries and
cascades. In `internal/feature/moderation`, `service_test.go`,
`reports_test.go` (concurrent reports included), `settings_test.go`,
`restrictions_test.go` and `http_test.go` cover the shared machinery and
`revert_test.go` undoing decisions against PostgreSQL;
`internal/feature/schedule/flows_test.go` covers flow recording.
