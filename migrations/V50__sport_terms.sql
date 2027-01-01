-- The sport terms My ITMO named as current, with their first and last day in Moscow. The catalog's hourly refresh
-- writes the current one; the sport queues predict no lesson after its end.
CREATE TABLE sport_terms (
    id bigint PRIMARY KEY,
    starts_on date NOT NULL,
    ends_on date NOT NULL,
    CONSTRAINT ck_sport_terms_range CHECK (ends_on >= starts_on)
);
