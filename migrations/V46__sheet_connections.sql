-- Only a phone reading its connected account can create a generation. Settings are keyed
-- by "<subjectId>:<periodKey>". Removing the last agent must also work on an older image.
CREATE TABLE sheet_sync (
    user_id uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    generation uuid NOT NULL DEFAULT gen_random_uuid() CHECK (generation <> '00000000-0000-0000-0000-000000000000'),
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    settings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object')
);

-- The same membership test for the phone and for cleanup. A null registry id is the
-- pre-V39 spelling of the seeded agent; it confers no permission to read the settings.
CREATE VIEW sheet_sync_agents AS
SELECT user_id FROM connections
WHERE client = 'AGENT' AND (client_id = 'itmo-widgets-agent' OR client_id IS NULL)
    AND token_hash IS NOT NULL AND revoked_at IS NULL;

-- Serialise concurrent departures on the snapshot, never by locking sibling connections.
-- The second statement sees the first departure after waiting at READ COMMITTED.
CREATE FUNCTION clear_agent_sheet_sync() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.user_id = OLD.user_id AND NEW.client = OLD.client
        AND NEW.client_id IS NOT DISTINCT FROM OLD.client_id
        AND NEW.token_hash IS NOT NULL AND NEW.revoked_at IS NULL THEN
        RETURN NULL;
    END IF;
    PERFORM 1 FROM sheet_sync WHERE user_id = OLD.user_id FOR UPDATE;
    IF FOUND THEN
        DELETE FROM sheet_sync WHERE user_id = OLD.user_id
            AND NOT EXISTS (SELECT FROM sheet_sync_agents WHERE user_id = OLD.user_id);
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER sheet_sync_agent_removed
AFTER DELETE OR UPDATE OF revoked_at, token_hash, client, client_id, user_id ON connections
FOR EACH ROW WHEN (OLD.client = 'AGENT' AND OLD.token_hash IS NOT NULL AND OLD.revoked_at IS NULL
    AND (OLD.client_id = 'itmo-widgets-agent' OR OLD.client_id IS NULL))
EXECUTE FUNCTION clear_agent_sheet_sync();

-- Only the seeded client can qualify. Run after the registry's bulk revocation, so a
-- concurrent disconnect never holds a connection while waiting for us to release a snapshot.
CREATE FUNCTION clear_disabled_sheet_sync() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM connection_clients WHERE id = 'itmo-widgets-agent'
        AND kind = 'agent' AND deployment = 'self_hosted' AND status = 'active') THEN
        DELETE FROM sheet_sync;
    END IF;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER sheet_sync_client_disabled
AFTER DELETE OR UPDATE ON connection_clients DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW WHEN (OLD.id = 'itmo-widgets-agent')
EXECUTE FUNCTION clear_disabled_sheet_sync();
