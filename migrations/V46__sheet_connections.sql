-- Only an explicit opt-in creates a row. Removing it also erases every tombstone.
CREATE TABLE sheet_connection_sync (
    user_id uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    generation uuid NOT NULL DEFAULT gen_random_uuid()
);

CREATE TABLE sheet_connections (
    user_id uuid NOT NULL REFERENCES sheet_connection_sync (user_id) ON DELETE CASCADE,
    subject_id bigint NOT NULL CHECK (subject_id > 0),
    period_key text NOT NULL CHECK (period_key ~ '^[1-9][0-9]{3}-[12]$'),
    updated_at bigint NOT NULL CHECK (updated_at > 0),
    -- Compact, validated configuration only. SQL NULL is a deletion, never an empty object.
    connection json CHECK (json_typeof(connection) = 'object' AND octet_length(connection::text) <= 65536),
    PRIMARY KEY (user_id, subject_id, period_key)
);
