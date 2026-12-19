# Notifications

Wire changes follow the [compatibility rule](compatibility.md).

Backend sends FCM messages (data-only on Android, alerts or explicit
background checks on iOS) to every
registered device of a user. There is no durable outbox: delivery is best effort
after commit, and a process crash between commit and send can lose one message.

## Message shape

Two string keys, three on a sport queue push:

- `data` — the JSON envelope `{ "type": "<TYPE>", "payload": { ... } }`
  (`wire.FcmTypedWrapper`), written by `jsonx.MarshalOmitNull`, which omits
  `null` fields (HTTP responses still write them); date-times are ISO-8601 with
  offset, and the payload's type stays out of the payload;
- `recipient_isu` — the ISU of the account the message is for. Android drops a
  message whose recipient is not the signed-in user;
- `attempt`: only on `SPORT_FREE_SIGN_LESSONS_PAYLOAD` and
  `SPORT_AUTO_SIGN_LESSONS_PAYLOAD`: the key of the reserved attempt the push is,
  `sport-<auto|free>:<entryId>:<attempt>` (for example `sport-free:42:3`), which
  the device sends back in its [attempt report](sport-automation.md#attempt-reports).
  Like `recipient_isu` it is a top-level key outside the `{type, payload}`
  envelope; released apps read only `data` and `recipient_isu` and ignore it
  ([compatibility](compatibility.md#allowed)).

| Type | Payload | Sent when |
|---|---|---|
| `SPORT_FREE_SIGN_LESSONS_PAYLOAD` | `sportLessons: List<SportLessonDto>` | a free-queue attempt is reserved for a lesson with a free place |
| `SPORT_AUTO_SIGN_LESSONS_PAYLOAD` | `sportLessons: List<SportLessonDto>` | an auto-queue attempt is reserved for a matched real lesson |
| `FRIENDSHIP_EVENT_PAYLOAD` | `event`, `user`, `occurredAt` | a friend request was received or accepted |
| `SPORT_AGENT_BOOKED_PAYLOAD` | `sportLessons: List<SportLessonDto>` (one), `agentName` | the user's self-hosted agent reported a booking ([connected clients](connections.md#agent-booked-push)) |
| `SPORT_AGENT_REJECTED_PAYLOAD` | `sportLessons: List<SportLessonDto>` (one catalog lesson only) | the agent reported a [refused attempt](sport-automation.md#agent-refusals) and that entry was cancelled |
| `DEVICE_CONNECTED_PAYLOAD` | `connectionId`, `client`, `name`, `connectedAt` | a new connection was claimed ([connected clients](connections.md#after-a-new-connection)) |
| `MODERATION_NOTICE_PAYLOAD` | `ModerationNotice` | a moderation decision on the user's link or review became final ([moderation notices](#moderation-notices)) |
| `CHECK_REQUEST_PAYLOAD` | `kinds: List<CheckKind>` | [Background checks](#background-checks), agent signals |

`FriendshipEventPayload.event` is `REQUEST_RECEIVED` or `REQUEST_ACCEPTED`;
`user` is the actor as `UserData` with capabilities computed for the recipient;
`occurredAt` is the transition time. Core decodes it strictly and fails on
unknown events.

## Background checks

`ports.CheckRequestSender.SendCheckRequest(ctx, userID, kinds)` is an
internal delivery port for [agent signals](connections.md#check-signals).
The route derives the owner from the authenticated connection, authorises
every kind, enforces limits and coalesces repeated signals before calling
outside a transaction. No credential, URL, hash, sheet contents,
score, pass or change description goes into a check.

The FCM data map has exactly two string values, for example:

```json
{
  "recipient_isu": "100001",
  "data": "{\"type\":\"CHECK_REQUEST_PAYLOAD\",\"payload\":{\"kinds\":[\"marks\",\"qr\"]}}"
}
```

The sender accepts one to five entries: `schedule`, `marks`, `bars`,
`sheets`, `qr`. A single unknown kind rejects the whole batch before
delivery. Repeats are removed in first-occurrence order. The regular
`SendTyped` and `SendData` ports reject this reserved type and keep
requiring an alert. The push feature switch, device filter and
[recipient guard](../decisions/0007-push-guard.md) are unchanged.
Only aggregate outcomes by FCM type are counted; check failures do
not log the provider response or the device id.

A check expires five minutes after the batch starts. On Android a
QR-only check has normal priority; every other batch, including a mixed
one, has high priority. On iOS the entire APS dictionary is
`{"content-available":1}`, with `apns-push-type: background`,
`apns-priority: 5` and the same deadline in `apns-expiration`. No
alert, sound, mutable content or collapse id. A check is only a hint:
the recipient must check the current account and opt-in and re-read its
own data. Periodic checks remain necessary when delivery is delayed or
dropped.

## Transport

The Go Firebase Admin SDK (`firebase.google.com/go/v4/messaging`) sends with
its own transport (`internal/feature/push/sender.go`); the gzip workaround of
the Kotlin implementation's JDK transport is not needed.

## Android delivery options

The push module (`internal/feature/push/messages.go`) builds the Firebase Admin SDK message for each device. Every
Android message is data-only: no `notification` block at the top level or in
`android`, because 2.0.1 would display it itself and 2.1/2.2 would not receive
it in `onMessageReceived` in the background. Each Android message except
a QR-only check carries `android.priority = high`. Each has a TTL until the moment it stops being actionable,
measured from the injected `Clock`, clamped to zero and to FCM's 28-day maximum:

| Type | Expires at |
|---|---|
| `SPORT_AUTO_SIGN_LESSONS_PAYLOAD` | end of the matched real lesson |
| `SPORT_FREE_SIGN_LESSONS_PAYLOAD` | the entry's eligibility deadline: one hour before start, or lesson end for force entries |
| `FRIENDSHIP_EVENT_PAYLOAD` | 12 hours after `occurredAt` |
| `SPORT_AGENT_BOOKED_PAYLOAD` | end of the booked lesson |
| `SPORT_AGENT_REJECTED_PAYLOAD` | lesson end |
| `DEVICE_CONNECTED_PAYLOAD` | 12 hours after `connectedAt` |
| `MODERATION_NOTICE_PAYLOAD` | 3 days after the notice became due |
| `CHECK_REQUEST_PAYLOAD` | 5 minutes after the batch starts |

The deadlines are those of [sport automation](sport-automation.md) § Deadlines
and cadence; a TTL of zero means FCM tries once and does not store the message.

## iOS delivery options

Except for [background checks](#background-checks), an `IOS` device gets an alert instead: iOS throttles silent pushes and never
delivers them after a force-quit, while an alert with `mutable-content` wakes the
Notification Service Extension (NSE). The message has no `androidConfig` and no
top-level `notification`; FCM passes `data`, `recipient_isu` and a sport push's
`attempt` as custom keys of the APNs payload, identical to the Android message. `apnsConfig` carries:

| Field | Value |
|---|---|
| `apns-push-type` | `alert` |
| `apns-priority` | `10` |
| `apns-collapse-id` | `sport-<entryId>`, `friend-<actor isu>`, `connection-<id>` or `moderation-<decision id>` |
| `apns-expiration` | the Android deadline above in epoch seconds; `0` once it has passed |
| `aps.mutable-content` | `1` |
| `aps.thread-id` | `sport`, `friends`, `connections` or `moderation` |
| `aps.interruption-level` | `time-sensitive` for sport (`active` on a build without the entitlement), `active` for the rest |
| `aps.alert` | `title-loc-key`, `loc-key` and `loc-args`, no title or body copy |

Sport attempts are still sent as alerts on all iOS versions. As long as
an alert can reach any iPhone on the account, [repeat attempts](sport-automation.md#retry-intervals)
by push for the same entry are spaced at least five minutes apart. Changing
this to a passive alert requires first verifying escalation by the extension
on a device and releasing a compatible build.

Each key is a frozen key of the app's string catalog
(`scripts/strings-frozen-keys.txt` in ITMO.Widgets, `wire.PushLocKeys*` here), so iOS
renders the Russian text from its own `Localizable`:

| Type | `title-loc-key` | `loc-key` | `loc-args` |
|---|---|---|---|
| `SPORT_*_SIGN_LESSONS_PAYLOAD` | `notification_sport_place_free` | `notification_sport_lesson` | section name, lesson start as `dd.MM HH:mm` in Europe/Moscow |
| `FRIENDSHIP_EVENT_PAYLOAD`, `REQUEST_RECEIVED` | `notification_channel_friends` | `notification_friend_request` | actor's name, the ISU when blank |
| `FRIENDSHIP_EVENT_PAYLOAD`, `REQUEST_ACCEPTED` | `notification_channel_friends` | `notification_friend_accepted` | the same |
| `SPORT_AGENT_BOOKED_PAYLOAD` | `notification_sport_success` | `notification_sport_lesson` | section name, lesson start as `dd.MM HH:mm` in Europe/Moscow |
| `SPORT_AGENT_REJECTED_PAYLOAD` | `notification_sport_failure` | `notification_sport_lesson` | section name, lesson start as `dd.MM HH:mm` in Europe/Moscow |
| `DEVICE_CONNECTED_PAYLOAD`, an agent or MCP server | `notification_device_connected_title` | `notification_device_connected_agent` | the connection's name |
| `DEVICE_CONNECTED_PAYLOAD`, the web | `notification_device_connected_title` | `notification_device_connected_web` | none |
| `MODERATION_NOTICE_PAYLOAD`, a link | `notification_moderation_link_<outcome>` | `notification_moderation_link_body`, `_body_note` for a rejection with a note | the link's title (its host when blank), the subject, the note |
| `MODERATION_NOTICE_PAYLOAD`, a review | `notification_moderation_review_<outcome>` | `notification_moderation_review_body`, `_body_note` for a rejection with a note | the teacher's name (the review's subject when unknown), the note |
| `MODERATION_NOTICE_PAYLOAD`, a review with neither | `notification_moderation_review_<outcome>` | `notification_moderation_review_note` for a rejection with a note, else `_unnamed` | the note, else none |

`<outcome>` is the lowercase `ModerationOutcome`: `approved`, `rejected`, `hidden` or `restored`.

The device books a sport place after the push, so Backend cannot know the
outcome: the sport alert is a neutral "a place is free", which the NSE shows as
is when it cannot book and retitles with `notification_sport_success` or
`_failure` otherwise. An alert whose estimated APNs payload exceeds 4096 bytes
is not sent; the estimate counts `data`, the `loc-args` and every extra key such
as `attempt`, and one lesson or one actor stays far below it. Real delivery needs the APNs key in Firebase; tests assert
the built `Message`.

## Delivery

- The push module's `SendData` (`internal/feature/push/service.go`) loads immutable device targets and calls
  FCM with no database transaction open. An `UNREGISTERED` device is removed only
  when its id and token still match, so cleanup cannot delete a replacement.
- Sport: the sport queue module (`internal/feature/sport/queue/notify.go`) rechecks that the reserved attempt is
  still current before sending; see [sport automation](sport-automation.md).
  When the owner's [self-hosted agent](connections.md#who-books-a-sport-place) was live
  for `sport` at the reservation, the attempt goes to its event log instead and
  the devices get no attempt push. Only a device attempt carries the top-level
  `attempt` key. The agent result pushes never instruct the receiving device
  to book. Android 2.3.x ignores the new refusal type; iOS 2.3.x can show
  the localised alert but does not map that type to the sport channel.
- Friendships also go to the event log of an agent live for `friends:read`,
  next to the push.
- Friendships: the social module returns notices; the users module's profile
  action hands them, after the commit, to a goroutine of their own (never the
  request's), bounded by 10 seconds, so the answer does not wait for FCM. The
  social notifier (`internal/feature/social/notifier.go`) builds the payload in
  a short read transaction and drops it when the relationship no longer matches
  the event, and sends outside any transaction. Rollbacks never send; failures
  only log the error type.

## Moderation notices

The author of a subject link or a teacher review learns the outcome of a moderation decision on it: Backend writes a
`moderation_notices` row in the decision's transaction (`internal/feature/moderation`), the app's bell lists the notices and a
push tells of each one.

| Decision | `ModerationOutcome` |
|---|---|
| A moderator's `APPROVE` of a pending revision; the ISU check's approval of a pending `FLOW` link | `APPROVED` |
| `REJECT` of a pending or an approved revision | `REJECTED` |
| `HIDE` of a shown link or review | `HIDDEN` |
| `RESTORE` of a hidden one | `RESTORED` |

Nothing is told for an `APPROVE` that keeps an approved revision (a report case), `DISMISS`, `RESTRICT_USER`,
`HIDE_ALL_BY_USER`, an automatic approval without premoderation, or a decision a moderator takes on their own
content. Only `REJECTED` carries `note`, the moderator's note the author also sees as `reviewNote`; the notes of other
decisions are for moderators and the ISU check's note is technical.

A moderator's decision is due when its revert window has passed (10 minutes, a fixed value in
`internal/platform/config`) plus one minute; a revert deletes the row first, so a reverted decision is never told. The ISU check's
approval cannot be reverted and is due at once. The moderation module's notice job checks every minute for due notices, marks
them sent in a short transaction (`FOR UPDATE SKIP LOCKED`) and pushes them outside it, at most 100 at a time; a
notice due more than 3 days ago is marked without a push. A notice whose link or review was deleted is neither pushed
nor listed. Rows go 30 days after they became due and with the account
([account deletion](../ops/account-deletion.md)).

`GET /api/users/me/moderation-notices` answers `ApiResponse<List<ModerationNotice>>`: the caller's notices that
became due in the last 30 days, the newest decision first, at most 50. Authenticated callers only; a connection needs
the `user` scope (the web).

| Type | Fields |
|---|---|
| `ModerationNotice` | `id` (the decision's id), `outcome: APPROVED\|REJECTED\|HIDDEN\|RESTORED`, `note?`, `decidedAt`, `link?`, `review?`; exactly one of `link` and `review` |
| `ModerationNoticeLink` | `id` (the link), `subjectId`, `subjectName`, `periodKey`, `title?` and `host` of the decided revision |
| `ModerationNoticeReview` | `id` (the review), `teacherIsu`, `teacherName?` (null when no name is known), `subjectTitle?` of the decided revision |

Backend has no per-type push preference: the app decides whether to show the push
([ITMO.Widgets notifications](https://github.com/alllexey-dev/ITMO.Widgets/blob/master/docs/features/notifications.md)).

## Device registration

Both routes require authentication and answer `ApiResponse<String>`.

| Route | Body |
|---|---|
| `POST /api/device/register-device` | `RegisterDeviceRequest {fcmToken, deviceName, platform?, alertsAllowed?, appVersion?}` |
| `DELETE /api/device/current` | `UnregisterDeviceRequest {fcmToken}` (a `DELETE` with a body) |

Registration stores the FCM token (trimmed) with a device name for the
authenticated user; a token that is already known moves to that user. A new
token takes over the user's device of the same platform that has no token yet:
one Backend created from the build's `X-App-Version` reports
([devices without push](app-version.md#devices-without-push)). The
optional fields describe the device: `platform` (`"ANDROID"` or `"IOS"`,
absent means `ANDROID`), `alertsAllowed` (absent means `true`) and `appVersion`
(the version name, at most 32 characters; a longer or blank one is ignored).
Released clients send none of them. Every registration applies them to the
device, including a known token, with absent fields reset to their defaults, so
an iOS build that once registered against a Backend without these fields (and
was stored as `ANDROID`) is corrected by its next registration. An absent
`appVersion` keeps the stored one. An `IOS` device with `alertsAllowed: false`
gets no pushes and does not count as a registered device for sport attempts,
and neither does a device without a token
([sport automation](sport-automation.md)); on Android the flag is stored only,
because data messages update widgets whether alerts show or not. `DELETE /api/device/current`
removes the token only when it belongs to the authenticated user and otherwise
changes nothing. Android registers on sign-in and on enabling services and
unregisters on sign-out and on disabling services. Registration also stores the
request's `X-App-Version` on the registered device
([client version header](app-version.md#client-version-header)); without the
header the device keeps the build it reported before; a header's version name
wins over the body's `appVersion`.
