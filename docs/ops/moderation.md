# Community moderation

Moderators and admins work in the web admin at `https://<domain>/app/admin/`
(development first): sign in on the site with the QR code or code approved from
the app ([connected clients](../contracts/connections.md)), then use the moderation queue,
restrictions, users, dashboard, sport and system, and audit sections. The API
behind it is [`/api/admin/**`](../contracts/admin.md). The curl procedure below
remains for scripted checks and as a fallback. Never mutate production data for
tests; role assignment and moderation actions are separate from deployment.

## Roles

`MODERATOR` works cases, decisions and restrictions. `ADMIN` can do everything
a moderator can, plus the moderation policy, users and roles, the dashboard,
sport and system, and the audit.

The first `ADMIN` is granted only by SQL: an operator with approved database
access binds the ISU of an already registered account through psql (see
[database](database.md)) rather than editing credentials or copying a dump.
The API never grants or revokes `ADMIN`.

```sql
INSERT INTO user_roles (user_id, role, granted_at)
SELECT id, 'ADMIN', CURRENT_TIMESTAMP FROM users WHERE isu = :isu
ON CONFLICT (user_id, role) DO NOTHING;
```

An admin grants and revokes `MODERATOR` in the web admin (Users → the user →
Moderator); each change is recorded in the audit with the admin's ISU. The same
SQL with `'MODERATOR'` still works but bypasses the audit; prefer the web admin.

## Authenticate safely

Obtain an ITMO.ID **access token** from your own authenticated official ITMO
session on your device. Credentials are entered only on official ITMO pages;
do not transfer the refresh token. An access token normally lasts 30 minutes;
when it expires, obtain a fresh access token through that official session.
Never paste tokens in tickets, logs, source files or shell history.

The helper keeps the token out of command-line arguments. Do not use shell
tracing (`set -x`) or verbose HTTP logging. Examples below use development.

```bash
BASE=https://dev.widgets.alllexey.dev
read -r -s -p 'ITMO.ID access token: ' ITMO_ACCESS_TOKEN; printf '\n'
api() {
  printf 'header = "Authorization: Bearer %s"\n' "$ITMO_ACCESS_TOKEN" |
    curl --fail-with-body --silent --show-error --config - "$@"
}
api "$BASE/api/moderation/cases?status=OPEN"
```

403 `permission_denied` means this authenticated account has no moderator role.
403 `restricted` denotes a restricted user action, not a missing moderator role.

## Decide and inspect

A case targets one revision of a subject link (`targetType` `SUBJECT_RESOURCE`,
target `SubjectLinkTarget`): `revision` is the reviewed content, `link` what
other students currently see with the owner-side status, plus the author, active
reports without reporter identities and the author's history. Set `CASE_ID`,
`RESTRICTION_ID` and `ISU` to the intended synthetic development records after
inspecting the queue. These are identifiers, never credentials.

```bash
api -X POST "$BASE/api/moderation/cases/$CASE_ID/decisions" \
  -H 'Content-Type: application/json' -d '{"action":"APPROVE","note":"Проверено"}'
api -X POST "$BASE/api/moderation/cases/$CASE_ID/decisions" \
  -H 'Content-Type: application/json' \
  -d '{"action":"RESTRICT_USER","note":"Повторный спам","restriction":{"capability":"SUBMIT_RESOURCES","days":7}}'
api "$BASE/api/moderation/restrictions?isu=$ISU"
api -X POST "$BASE/api/moderation/restrictions/$RESTRICTION_ID/revoke"
```

APPROVE/REJECT/HIDE/RESTORE/DISMISS resolve the case. RESTRICT_USER and
HIDE_ALL_BY_USER keep the initiating case open for the next decision; perform
these before the resolving decision. `days: null` means permanent.

- APPROVE publishes a pending revision; REJECT declines it and stores the note
  as the owner's `reviewNote`. REJECT on an approved revision (a `REPORTS` or
  `VOTES` case) withdraws it, and other students fall back to the previous
  approved content of the link, if any.
- HIDE hides the whole link from everybody but its owner; RESTORE shows it
  again. Both may append to a resolved case, so an approved link is taken down
  through the case that approved it. New edits of a hidden link stay hidden.
- HIDE_ALL_BY_USER hides every published link of the author and rejects their
  pending revisions; private links and other authors are unchanged.
- DISMISS dismisses the active reports of the revision.

With premoderation on, flow (`FLOW`) and public (`ALL`) links wait for review.
While premoderation is off they are approved automatically: those cases are
already resolved with an APPROVE decision by `actor=POLICY` and no
`moderatorId`, and appear under `status=RESOLVED`. A pending flow link may also
be approved by the [ISU check](isu-verification.md#flow-links) while its case is
open: the case is resolved with an APPROVE decision by `actor=POLICY`, no
`moderatorId` and the note `ISU check: the author is in flow <flow> of <n>
members`. A moderator's decision made first wins; the ISU check never rejects. Deleting a link withdraws its
open cases; closed cases keep their decisions with `target: null`.

### What the author is told

Approving a pending submission, rejecting, hiding and restoring reach the author as an entry of the app's bell and a
push, once the 10-minute undo window has passed; an undone decision is never told. A rejection shows its note to the
author, so write it for them; the notes of other decisions stay with moderators. Rules:
[notifications](../contracts/notifications.md#moderation-notices).

### Undo a decision

A moderator may undo their own `APPROVE`, `REJECT`, `HIDE`, `RESTORE` or
`DISMISS` for 10 minutes (a fixed value in `internal/platform/config`), an admin
anybody's; the web admin shows "Отменить" on the decision while
`revertibleUntil` is set. It is the latest decision of the case only; the
target, the reports it dismissed and the case return exactly to what they were,
and the case returns to its place in the queue. A restriction is revoked
instead, `HIDE_ALL_BY_USER` and automatic approvals cannot be undone. The undo
is refused (409) once the author edited or deleted the target, another case
for it opened, or another decision changed it; then take a new decision on the
case instead. Both the decision and its revert stay in the case's history.

```bash
api -X POST "$BASE/api/admin/moderation/cases/$CASE_ID/decisions/$DECISION_ID/revert"
```

A case withdrawn by `HIDE_ALL_BY_USER` names the case that withdrew it
(`withdrawnByCaseId` in the web queue).

### Teacher reviews

A case of `targetType` `TEACHER_REVIEW` targets one revision of an own teacher
review (target `TeacherReviewTarget`): `revision` is the reviewed subject and
text, `review` the content others see now (`shown`, null before the first
approval) with the author-side status, anonymity, score, whether it is hidden
and the state of the ISU check, plus the author (shown to moderators even for
an anonymous review), active reports without reporter identities and the
author's history. The web admin adds the teacher's name from My ITMO and a word
diff of the text against the shown version.

- Every new or edited subject or text waits for review: premoderation of
  reviews is always on and there is no automatic approval.
- Reports on reviews have the reasons `OFFENSIVE` (Оскорбления),
  `WRONG_TEACHER` (Не тот преподаватель), `SPAM` and `OTHER`; `REPORTS` and
  `VOTES` cases open at the thresholds of the `TEACHER_REVIEW` policy. Copies
  from the Reviews project are never moderated here.
- The decisions work as for links: REJECT stores the note as the author's
  `reviewNote`; REJECT on an approved revision withdraws it; HIDE hides the
  whole review; HIDE_ALL_BY_USER hides every published review of the author and
  rejects their pending revisions. Restrict with `WRITE_REVIEWS` to stop an
  author writing reviews.
- Deleting a review withdraws its open cases and removes the reports; closed
  cases keep their decisions with `target: null`.

The review contract is in [teacher reviews](../contracts/teacher-reviews.md).

## Policy changes

Policy changes are admin-only (`PUT /api/moderation/settings` and
`PUT /api/admin/moderation/settings`) and audited with every changed key; a
moderator gets 403 `permission_denied`. Moderators may still read the settings
at `GET /api/moderation/settings`.
Read current settings, preserve every target (`SUBJECT_RESOURCE` and
`TEACHER_REVIEW`) and send the full typed policy. Changing link premoderation
from true to false **approves the pending submission queue** (except hidden
links), recording your identity. This does not dismiss report/vote cases.
Re-enabling does not undo approvals. Review premoderation cannot be turned off:
`TEACHER_REVIEW.premoderation=false` is 400 `invalid_request_data`.

```bash
api "$BASE/api/moderation/settings"
api -X PUT "$BASE/api/moderation/settings" -H 'Content-Type: application/json' \
  -d '{"policies":{"SUBJECT_RESOURCE":{"premoderation":false,"reportThreshold":3,"voteThreshold":-3,"dailySubmissionLimit":20,"dailyReportLimit":10},"TEACHER_REVIEW":{"premoderation":true,"reportThreshold":3,"voteThreshold":-3,"dailySubmissionLimit":20,"dailyReportLimit":10}}}'
api "$BASE/api/moderation/cases?status=RESOLVED"
unset ITMO_ACCESS_TOKEN
```

Thresholds and rolling-day limits are validated on Backend. Do not bypass the
API with direct status/settings updates: that omits authorization, queue
transitions, cache invalidation and audit. SQL is only for granting the first
`ADMIN`.
The link contract is in [subject links](../contracts/subject-links.md).
