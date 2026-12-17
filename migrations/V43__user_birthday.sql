-- The day and month of the ITMO.ID id token's `birthdate` claim, stored by PUT /api/users/me/id-token as `MM-DD`
-- (docs/contracts/privacy.md, Birthday). The year is never stored. user_settings.birthday_visibility is the owner's
-- audience for it: FRIENDS or NOBODY, never ALL; NULL means the owner has not chosen yet and hides it like NOBODY.
-- Expand-only: nullable columns, no backfill; an account fills users.birthday on its next id token. The previous
-- image ignores both, so a rollback stays image-only. Account deletion drops the rows with them; its placeholder
-- keeps nulls.

-- Nullable columns without defaults change only the catalog: no table rewrite.
ALTER TABLE users
    ADD COLUMN birthday varchar(5),
    ADD CONSTRAINT ck_users_birthday CHECK (birthday ~ '^(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$');

ALTER TABLE user_settings
    ADD COLUMN birthday_visibility varchar(16),
    ADD CONSTRAINT ck_settings_birthday_visibility CHECK (birthday_visibility IN ('FRIENDS', 'NOBODY'));
