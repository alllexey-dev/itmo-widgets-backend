# Year recap

What ITMO.Widgets knows of a student's 2026, for the year recap of the apps. The
rest of the recap (hours, places, grades, points) never reaches Backend: the app
reads it from ITMO itself.

The feature is temporary. Everything of it is in the module `recap`
(`internal/feature/recap`), whose package comment lists what to delete.

## Routes

| Route | Who |
|---|---|
| `GET /api/recap/2026` | a signed-in user; not a connected agent or MCP server |
| `GET`, `PUT /api/admin/system/recap` | an admin ([admin API](admin.md#system)) |

```
Recap        {visible: boolean, me: RecapMe|null, totals: RecapTotals|null}
RecapMe      {number: long, facultyStudents: long|null, sport: RecapSection[], friends: RecapFriend[]}
RecapSection {sectionName: string, autoSign: long, freeSign: long}
RecapFriend  {name: string, familyName: string|null, givenName: string|null, commonLessons: long}
RecapTotals  {students: long, sportSignUps: long}
```

- `visible` is the answer to "show the recap to this user". While it is false,
  `me` and `totals` are null and nothing is counted. The app hides every entry
  point to the recap then, and also when the route fails or is missing.
- `number` is which account in order of registration the caller is, from 1.
- `facultyStudents` counts the accounts whose current group (the highest course,
  then the name) is of the caller's faculty, the caller included; null when no
  group of the caller is stored.
- `sport` is the places the caller got through the auto-sign and the free-place
  queue: entries created in the period that ended `SATISFIED`, by section, most
  first. `sportSignUps` is the same count over everybody.
- `friends` are accepted friends with at least one lesson in common, most first:
  the same pair on the same date in both uploaded schedules. A friend whose
  schedule audience does not admit the caller is left out
  ([privacy](privacy.md)). What was never uploaded is not counted.
- `students` is all accounts now.

The period is 2026-01-01 to 2026-12-23, Europe/Moscow days, both inclusive.

## Who sees it

`PUT /api/admin/system/recap` with `{mode}`, one of:

| Mode | `visible` |
|---|---|
| `OFF` (until an admin stores a mode) | nobody |
| `ADMINS` | users with the `ADMIN` role |
| `ALL` | everyone |

It applies at once and needs no release. `FEATURE_RECAP_ENABLED=false` removes
the routes.
