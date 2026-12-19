-- Only explicit consent creates this row. Its generation fences a later opt-in from stale writes;
-- revision covers the entire settings object, keyed by "<subjectId>:<periodKey>".
CREATE TABLE sheet_sync (
    user_id uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    generation uuid NOT NULL DEFAULT gen_random_uuid() CHECK (generation <> '00000000-0000-0000-0000-000000000000'),
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    settings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object')
);
