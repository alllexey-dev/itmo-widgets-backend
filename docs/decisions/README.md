# Decisions

Backend decisions that were argued once. The app keeps its own in
[ITMO.Widgets `docs/adr`](https://github.com/alllexey-dev/ITMO.Widgets/blob/master/docs/adr/README.md).
Numbers up to 0036 are shared; later ones may name different decisions (0037
and 0049 do), so say which repository you mean. A changed decision gets a new
record.

- [0002 Flyway V1 is immutable; schema changes are new migrations](0002-immutable-v1.md) - accepted
- [0004 Independent privacy audiences without reciprocity](0004-privacy-audiences.md) - accepted
- [0005 Explicit friendships; a crossed request accepts](0005-friendships.md) - accepted
- [0006 People search through MyITMO plus Backend lookup](0006-people-search.md) - accepted
- [0007 Push delivery is guarded by the recipient ISU](0007-push-guard.md) - accepted
- [0008 Subject links: schedule-flow audiences, premoderation only for everybody](0008-community-moderation.md) - accepted, amended: flow links are premoderated too; amended by 0049
- [0010 Own teacher reviews verified through ISU flows](0010-review-verification.md) - accepted, amended by 0037 and 0049
- [0011 AI summaries of teacher reviews](0011-ai-review-summaries.md) - accepted, amended: the provider is replaceable
- [0037 Reviews of sport coaches are trusted by the sport catalog](0037-sport-teacher-reviews.md) - accepted, amends 0010
- [0038 AI rules for open Google Sheets through a host analyzer](0038-sheet-rules.md) - accepted, amends the app's 0014
- [0040 Connections become a platform: a registry of client apps and grants](0040-client-platform.md) - accepted, Backend side of the app's 0040
- [0046 Backend is rewritten in Go](0046-go-rewrite.md) - accepted
- [0049 Match public spreadsheets against verified flows](0049-link-sheet-matching.md) - accepted, amends 0008 and 0010
- [0050 Private sheet connection sync](0050-sheet-connections.md) - accepted, amends the app's 0014
