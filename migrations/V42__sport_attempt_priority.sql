-- Sport attempt reports learn the FCM priority (docs/contracts/sport-automation.md, Attempt reports): what the message
-- arrived with (priority) and what it was sent with (original_priority), as Android's RemoteMessage reports them. FCM
-- may deliver a high-priority message as normal, which reaches a dozing phone only at a maintenance window. NULL when
-- the platform has no such notion (iOS) or the app does not send it.
-- Expand-only: two nullable columns; the previous image ignores them, so a rollback stays image-only.
ALTER TABLE sport_attempt_reports
    ADD COLUMN priority varchar(8),
    ADD COLUMN original_priority varchar(8),
    ADD CONSTRAINT ck_sport_attempt_reports_priority CHECK (priority IN ('HIGH', 'NORMAL', 'UNKNOWN')),
    ADD CONSTRAINT ck_sport_attempt_reports_original_priority CHECK (original_priority IN ('HIGH', 'NORMAL', 'UNKNOWN'));
