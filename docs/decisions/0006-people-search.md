# 0006 People search through MyITMO plus Backend lookup

**Decision (2026-09-15).** Searching people by name uses MyITMO's personality
search on the device. Backend only answers `POST /api/users/lookup` with the
registered subset of up to fifty ISUs. Backend has no name search.

**Why.** MyITMO already indexes every student and employee; duplicating that
index on Backend would be worse and stale. Lookup is authenticated, bounded and
served by one indexed query.

**Limits (2026-12-30).** The first version had no rate limiter, "without a real
threat". On 2026-12-27 one student walked a million subject ids in an hour; the
same script over lookup would have copied every user with the groups and the
friends. So lookup and profiles have [hourly limits](../contracts/friendships.md#limits),
far above what the search needs.

**Consequence.** The schedule picker's `Все` scope and the people-search screen
share `PeopleSearchRepository`; unregistered people get an invite share sheet;
phone and e-mail from the directory never leave the data layer.
