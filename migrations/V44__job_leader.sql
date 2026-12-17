-- The guard of the Go Backend (docs/go-rewrite/multi-node.md, Leader lease). Background work runs only in the
-- instance that holds the one job_leader row: it takes the row when it has expired, renews it every 10 s for 30 s
-- and gives it up on shutdown. fencing_token grows by one with every new holder; a write that starts a side effect
-- checks it in its own transaction, so an instance that lost the row without noticing cannot act. Times are the
-- database clock.
-- The three work leases (reviews sync, AI summaries, sheet rules) get a holder and an expiry next to their
-- running_since: a run renews its lease, another instance takes it over only once it has expired, and nothing
-- clears it at startup any more.
-- Expand-only: one new table and nullable columns; the Kotlin image ignores them and keeps using running_since,
-- so a rollback stays image-only.

CREATE TABLE job_leader (
    id smallint PRIMARY KEY,
    -- '<node name>/<random id of the process>' of the holder; empty until the first one.
    holder varchar(128) NOT NULL,
    fencing_token bigint NOT NULL,
    expires_at timestamp(6) with time zone NOT NULL,
    CONSTRAINT ck_job_leader_id CHECK (id = 1),
    CONSTRAINT ck_job_leader_token CHECK (fencing_token >= 0)
);
-- Expired from the start: the first instance takes it at once.
INSERT INTO job_leader (id, holder, fencing_token, expires_at) VALUES (1, '', 0, to_timestamp(0));

-- Nullable columns without defaults change only the catalog: no table rewrite.
ALTER TABLE external_review_sync_state
    ADD COLUMN lease_holder varchar(128),
    ADD COLUMN lease_expires_at timestamp(6) with time zone;

ALTER TABLE teacher_summary_state
    ADD COLUMN lease_holder varchar(128),
    ADD COLUMN lease_expires_at timestamp(6) with time zone;

ALTER TABLE sheet_rule_state
    ADD COLUMN lease_holder varchar(128),
    ADD COLUMN lease_expires_at timestamp(6) with time zone;
