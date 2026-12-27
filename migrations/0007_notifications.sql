-- M4: the outbox of notifications about new reviews.
-- An older binary writes nothing here, so nobody is told about its reviews.
-- aegis:compatible-from 5

CREATE TABLE aegis.notifications (
    tenant_id uuid NOT NULL,
    approval_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'sent', 'dropped')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    -- Nobody tries before this time. An attempt moves it, so a second sender does
    -- not take the same row and a crash does not lose it.
    next_attempt_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    closed_at timestamptz,
    PRIMARY KEY (tenant_id, approval_id),
    FOREIGN KEY (tenant_id, approval_id) REFERENCES aegis.approvals (tenant_id, id),
    CHECK ((state = 'waiting') = (closed_at IS NULL))
);
CREATE INDEX notifications_waiting ON aegis.notifications (tenant_id, next_attempt_at) WHERE state = 'waiting';

ALTER TABLE aegis.notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE aegis.notifications FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_only ON aegis.notifications
    USING (tenant_id = aegis.current_tenant()) WITH CHECK (tenant_id = aegis.current_tenant());

GRANT SELECT, INSERT ON aegis.notifications TO aegis_enforce;
GRANT UPDATE (state, attempts, next_attempt_at, closed_at) ON aegis.notifications TO aegis_enforce;
