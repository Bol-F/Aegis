-- P3: one reviewed write, reconciliation and independent checkpoints.

ALTER TABLE aegis.tenants
    ADD COLUMN frozen_at timestamptz,
    ADD COLUMN frozen_reason text,
    ADD CHECK ((frozen_at IS NULL) = (frozen_reason IS NULL));

ALTER TABLE aegis.calls
    DROP CONSTRAINT calls_state,
    ADD CONSTRAINT calls_state CHECK (
        (state = 'denied' AND decision = 'deny' AND dispatched_at IS NULL)
        OR (state IN ('pending', 'approved', 'rejected', 'expired', 'invalidated') AND decision = 'require_approval' AND dispatched_at IS NULL)
        OR (state IN ('dispatching', 'succeeded', 'failed') AND decision = 'allow' AND dispatched_at IS NOT NULL)
        OR (state = 'abandoned' AND effect = 'read' AND decision = 'allow' AND dispatched_at IS NOT NULL)
        OR (state IN ('unknown', 'reconciled') AND effect = 'write' AND decision = 'allow' AND dispatched_at IS NOT NULL));

-- One review at a time per resource, so a reviewer never compares two answers
-- to the same question.
CREATE UNIQUE INDEX calls_one_open_review ON aegis.calls (tenant_id, integration_id, resource)
    WHERE state IN ('pending', 'approved');
-- A write whose outcome is open blocks the next write to the same resource.
CREATE UNIQUE INDEX calls_one_open_write ON aegis.calls (tenant_id, integration_id, resource)
    WHERE effect = 'write' AND state IN ('dispatching', 'unknown');

CREATE TABLE aegis.approvals (
    tenant_id   uuid NOT NULL,
    id          uuid NOT NULL,
    call_id     uuid NOT NULL,
    binding     bytea NOT NULL CHECK (octet_length(binding) = 32),
    -- The agent's owner when the review was requested.
    owner_id    uuid NOT NULL,
    state       text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'approved', 'rejected', 'consumed', 'expired', 'invalidated')),
    version     integer NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at  timestamptz NOT NULL,
    expires_at  timestamptz NOT NULL,
    reviewer_id uuid,
    vote_reason text CHECK (vote_reason IN ('verified_with_requester', 'matches_ticket', 'wrong_target',
        'not_needed', 'insufficient_context', 'suspicious_request')),
    voted_at    timestamptz,
    closed_at   timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, call_id),
    FOREIGN KEY (tenant_id, call_id) REFERENCES aegis.calls (tenant_id, id),
    FOREIGN KEY (tenant_id, owner_id) REFERENCES aegis.people (tenant_id, id),
    FOREIGN KEY (tenant_id, reviewer_id) REFERENCES aegis.people (tenant_id, id),
    CHECK (expires_at > created_at AND expires_at <= created_at + interval '5 minutes'),
    CHECK ((reviewer_id IS NULL) = (voted_at IS NULL) AND (reviewer_id IS NULL) = (vote_reason IS NULL)),
    CHECK (state <> 'pending' OR reviewer_id IS NULL),
    CHECK (state NOT IN ('approved', 'rejected', 'consumed') OR reviewer_id IS NOT NULL),
    CHECK (reviewer_id IS DISTINCT FROM owner_id)
);
CREATE INDEX approvals_by_state ON aegis.approvals (tenant_id, state, expires_at);

CREATE TABLE aegis.checkpoints (
    tenant_id   uuid NOT NULL REFERENCES aegis.tenants (id),
    id          uuid NOT NULL,
    seq         bigint NOT NULL CHECK (seq >= 0),
    tag         bytea NOT NULL CHECK (octet_length(tag) = 64),
    status      text NOT NULL CHECK (status IN ('verified', 'mismatch')),
    verifier    text NOT NULL,
    reported_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, id)
);
CREATE INDEX checkpoints_by_time ON aegis.checkpoints (tenant_id, reported_at DESC);

DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['approvals', 'checkpoints'] LOOP
        EXECUTE format('ALTER TABLE aegis.%I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE aegis.%I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format('CREATE POLICY tenant_only ON aegis.%I USING (tenant_id = aegis.current_tenant()) WITH CHECK (tenant_id = aegis.current_tenant())', t);
    END LOOP;
END $$;

-- The two listeners share no transition. Management decides and cannot
-- dispatch. Enforcement dispatches and cannot decide.
CREATE POLICY enforce_moves ON aegis.calls AS RESTRICTIVE FOR UPDATE TO aegis_enforce
    USING (true) WITH CHECK (state NOT IN ('approved', 'rejected', 'reconciled'));
CREATE POLICY manage_moves ON aegis.calls AS RESTRICTIVE FOR UPDATE TO aegis_manage
    USING (state IN ('pending', 'unknown')) WITH CHECK (state IN ('approved', 'rejected', 'reconciled'));
CREATE POLICY enforce_moves ON aegis.approvals AS RESTRICTIVE FOR UPDATE TO aegis_enforce
    USING (true) WITH CHECK (state IN ('consumed', 'expired', 'invalidated'));
CREATE POLICY manage_moves ON aegis.approvals AS RESTRICTIVE FOR UPDATE TO aegis_manage
    USING (state = 'pending') WITH CHECK (state IN ('approved', 'rejected'));

CREATE FUNCTION aegis.check_approval_change() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    moving text[] := ARRAY['state', 'version', 'reviewer_id', 'vote_reason', 'voted_at', 'closed_at'];
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.state <> 'pending' OR NEW.version <> 1 THEN
            RAISE EXCEPTION 'a review starts as pending' USING ERRCODE = 'AE004';
        END IF;
        RETURN NEW;
    END IF;
    IF (to_jsonb(NEW) - moving) IS DISTINCT FROM (to_jsonb(OLD) - moving) OR NEW.version <> OLD.version + 1 THEN
        RAISE EXCEPTION 'a review cannot be rewritten' USING ERRCODE = 'AE004';
    END IF;
    IF NOT (CASE OLD.state
            WHEN 'pending' THEN NEW.state IN ('approved', 'rejected', 'expired', 'invalidated')
            WHEN 'approved' THEN NEW.state IN ('consumed', 'expired', 'invalidated')
            ELSE false END) THEN
        RAISE EXCEPTION 'review transition % to % is not allowed', OLD.state, NEW.state USING ERRCODE = 'AE004';
    END IF;
    IF NEW.state IN ('approved', 'rejected', 'consumed') AND clock_timestamp() >= OLD.expires_at THEN
        RAISE EXCEPTION 'the review deadline has passed' USING ERRCODE = 'AE004';
    END IF;
    IF OLD.state = 'approved' AND (NEW.reviewer_id, NEW.vote_reason, NEW.voted_at) IS DISTINCT FROM (OLD.reviewer_id, OLD.vote_reason, OLD.voted_at) THEN
        RAISE EXCEPTION 'a vote cannot be rewritten' USING ERRCODE = 'AE004';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER approvals_forward_only BEFORE INSERT OR UPDATE ON aegis.approvals
    FOR EACH ROW EXECUTE FUNCTION aegis.check_approval_change();

-- A write can only be dispatched after its own review was consumed.
CREATE OR REPLACE FUNCTION aegis.check_call_change() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    moving text[] := ARRAY['state', 'decision', 'reason', 'dispatched_at', 'completed_at', 'receipt_ref'];
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.state NOT IN ('denied', 'pending') AND NOT (NEW.state = 'dispatching' AND NEW.effect = 'read') THEN
            RAISE EXCEPTION 'a % call cannot start as %', NEW.effect, NEW.state USING ERRCODE = 'AE004';
        END IF;
        RETURN NEW;
    END IF;
    IF (to_jsonb(NEW) - moving) IS DISTINCT FROM (to_jsonb(OLD) - moving) THEN
        RAISE EXCEPTION 'a call cannot be rewritten' USING ERRCODE = 'AE004';
    END IF;
    IF NOT (CASE OLD.state
            WHEN 'pending' THEN NEW.state IN ('approved', 'rejected', 'expired', 'invalidated')
            WHEN 'approved' THEN NEW.state IN ('dispatching', 'expired', 'invalidated')
            WHEN 'dispatching' THEN NEW.state IN ('succeeded', 'failed')
                OR NEW.state = CASE OLD.effect WHEN 'read' THEN 'abandoned' ELSE 'unknown' END
            WHEN 'unknown' THEN NEW.state = 'reconciled'
            ELSE false END) THEN
        RAISE EXCEPTION 'transition % to % is not allowed', OLD.state, NEW.state USING ERRCODE = 'AE004';
    END IF;
    IF OLD.state IN ('pending', 'approved') AND NOT EXISTS (
            SELECT 1 FROM aegis.approvals a WHERE a.tenant_id = NEW.tenant_id AND a.call_id = NEW.id
                AND a.state = CASE NEW.state WHEN 'dispatching' THEN 'consumed' ELSE NEW.state END) THEN
        RAISE EXCEPTION 'the review does not support this transition' USING ERRCODE = 'AE004';
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER calls_forward_only ON aegis.calls;
CREATE TRIGGER calls_forward_only BEFORE INSERT OR UPDATE ON aegis.calls
    FOR EACH ROW EXECUTE FUNCTION aegis.check_call_change();

-- Admission also needs the freeze and the newest confirmed checkpoint.
DROP FUNCTION aegis.lock_config_shared();
CREATE FUNCTION aegis.lock_config_shared()
RETURNS TABLE (generation bigint, active_policy_revision integer, binding_key_id text, database_time timestamptz,
    frozen_at timestamptz, checkpoint_seq bigint, checkpoint_at timestamptz)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    PERFORM 1 FROM aegis.tenants t WHERE t.id = aegis.current_tenant() FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'no tenant in scope' USING ERRCODE = 'AE001';
    END IF;
    -- Read only after the lock is held.
    RETURN QUERY
        SELECT t.generation, t.active_policy_revision, t.binding_key_id, clock_timestamp(), t.frozen_at, c.seq, c.reported_at
        FROM aegis.tenants t LEFT JOIN LATERAL (
            SELECT k.seq, k.reported_at FROM aegis.checkpoints k
            WHERE k.tenant_id = t.id AND k.status = 'verified' ORDER BY k.reported_at DESC LIMIT 1) c ON true
        WHERE t.id = aegis.current_tenant();
END $$;

-- Anyone who can report a mismatch may close dispatch. Only the owner reopens.
CREATE FUNCTION aegis.freeze_dispatch(p_reason text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    UPDATE aegis.tenants t SET frozen_at = clock_timestamp(), frozen_reason = p_reason
    WHERE t.id = aegis.current_tenant() AND t.frozen_at IS NULL;
    RETURN FOUND;
END $$;

-- Enforcement rechecks a reviewer without reading names or subjects.
CREATE FUNCTION aegis.reviewer_standing(p_person uuid) RETURNS TABLE (active boolean, roles text[])
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
    SELECT p.status = 'active', array(SELECT m.role FROM aegis.memberships m
        WHERE m.tenant_id = p.tenant_id AND m.person_id = p.id AND m.status = 'active')
    FROM aegis.people p WHERE p.tenant_id = aegis.current_tenant() AND p.id = p_person
$$;

REVOKE ALL ON aegis.approvals, aegis.checkpoints FROM PUBLIC;
REVOKE ALL ON FUNCTION aegis.check_approval_change(), aegis.lock_config_shared(), aegis.freeze_dispatch(text), aegis.reviewer_standing(uuid) FROM PUBLIC;

GRANT SELECT (id, active_policy_revision) ON aegis.tenants TO aegis_enforce;
GRANT SELECT, INSERT ON aegis.approvals TO aegis_enforce;
GRANT UPDATE (state, version, closed_at) ON aegis.approvals TO aegis_enforce;
GRANT EXECUTE ON FUNCTION aegis.lock_config_shared(), aegis.reviewer_standing(uuid) TO aegis_enforce;

GRANT SELECT ON aegis.approvals, aegis.checkpoints TO aegis_manage;
GRANT INSERT ON aegis.checkpoints TO aegis_manage;
GRANT UPDATE (state, version, reviewer_id, vote_reason, voted_at, closed_at) ON aegis.approvals TO aegis_manage;
GRANT UPDATE (state, reason, completed_at) ON aegis.calls TO aegis_manage;
GRANT EXECUTE ON FUNCTION aegis.lock_config_shared(), aegis.freeze_dispatch(text) TO aegis_manage;
