-- A successful claim alone does not advertise support. A client may confirm that it kept the pairing
-- during a short window after its protocol-2 ITMO claim. A new approval resets this opt-in.
ALTER TABLE connection_pair_challenges ADD COLUMN delivery_claimed_at timestamptz;
ALTER TABLE connections ADD COLUMN delivery_pairing_id uuid;

-- One slot, owned through its connection. On ACK the old session moves here for the phone to end;
-- on cancellation the proposed one stays here instead. Only the receipt survives cleanup. Keep the
-- version across QR renewals: a delayed publish cannot recreate an older generation.
CREATE TABLE connection_session_deliveries (
    connection_id uuid PRIMARY KEY REFERENCES connections (id) ON DELETE CASCADE,
    delivery_id uuid NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    phase text NOT NULL CHECK (phase IN ('PENDING', 'ACKED', 'CANCELLED')),
    sid varchar(64),
    sid_expires_at timestamptz,
    expected_approved_at timestamptz,
    pairing_id uuid,
    itmo_grants text[],
    published_at timestamptz,
    expires_at timestamptz,
    sealed_blob bytea,
    CHECK ((sid IS NULL) = (sid_expires_at IS NULL)),
    CHECK (sid IS NULL OR sid ~ '^[A-Za-z0-9._:-]{1,64}$'),
    CHECK (CASE WHEN phase = 'PENDING' THEN
        sid IS NOT NULL AND pairing_id IS NOT NULL AND expected_approved_at IS NOT NULL
        AND itmo_grants IS NOT NULL AND itmo_grants IN (ARRAY['itmo:refresh:student-personal-cabinet'],
            ARRAY['itmo:refresh:student-personal-cabinet', 'itmo:sso'])
        AND published_at IS NOT NULL AND expires_at IS NOT NULL AND expires_at > published_at
        AND expires_at <= published_at + interval '168 hours' AND expires_at <= sid_expires_at
        AND sealed_blob IS NOT NULL AND octet_length(sealed_blob) BETWEEN 48 AND 16384
    ELSE
        pairing_id IS NULL AND expected_approved_at IS NULL AND itmo_grants IS NULL
        AND published_at IS NULL AND expires_at IS NULL AND sealed_blob IS NULL
    END)
);
CREATE INDEX idx_session_delivery_sid ON connection_session_deliveries (sid) WHERE sid IS NOT NULL;
CREATE INDEX idx_session_delivery_expiry ON connection_session_deliveries (expires_at) WHERE phase = 'PENDING';
CREATE INDEX idx_session_cleanup_expiry ON connection_session_deliveries (sid_expires_at) WHERE sid IS NOT NULL;
CREATE INDEX idx_install_session_sid ON client_installs (itmo_sid) WHERE itmo_sid IS NOT NULL;
