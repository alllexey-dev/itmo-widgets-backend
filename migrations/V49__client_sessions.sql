-- ITMO.ID sessions minted for connected clients, kept after the connection forgets them: an access token of a closed
-- session stays valid for minutes, and a session the phone failed to close lives on. The hash covers the session id
-- and the ISU number of its owner, so a row names nobody and concerns only that person's tokens. Rows go by expiry.
CREATE TABLE connection_client_sessions (
    session_hash char(64) PRIMARY KEY,
    expires_at timestamptz NOT NULL
);
CREATE INDEX idx_connection_client_sessions_expiry ON connection_client_sessions (expires_at);

INSERT INTO connection_client_sessions (session_hash, expires_at)
SELECT encode(sha256(convert_to(s.sid || ':' || u.isu, 'UTF8')), 'hex'), max(s.expires_at) + interval '1 hour'
FROM (
    SELECT user_id, itmo_sid AS sid, itmo_expires_at AS expires_at FROM connections
    UNION ALL
    SELECT c.user_id, d.sid, d.sid_expires_at FROM connection_session_deliveries d JOIN connections c ON c.id = d.connection_id
) s JOIN users u ON u.id = s.user_id
WHERE s.sid IS NOT NULL AND s.expires_at IS NOT NULL
GROUP BY 1;
