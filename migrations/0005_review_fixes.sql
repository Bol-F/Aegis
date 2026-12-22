-- Fixes from the independent review of P1 to P4.

-- One fair lock per tenant for the configuration. A row lock lets new shared
-- holders pass a waiting exclusive one, so steady traffic could keep a freeze
-- or a revocation from ever starting. Advisory locks are granted in order.
CREATE FUNCTION aegis.configuration_key() RETURNS bigint
LANGUAGE sql STABLE
SET search_path = pg_catalog, pg_temp
AS $$ SELECT hashtextextended('aegis.configuration:' || aegis.current_tenant()::text, 0) $$;

CREATE OR REPLACE FUNCTION aegis.lock_config_shared()
RETURNS TABLE (generation bigint, active_policy_revision integer, binding_key_id text, database_time timestamptz,
    frozen_at timestamptz, checkpoint_seq bigint, checkpoint_at timestamptz)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    PERFORM pg_advisory_xact_lock_shared(aegis.configuration_key());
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

CREATE OR REPLACE FUNCTION aegis.lock_config_exclusive()
RETURNS TABLE (generation bigint, active_policy_revision integer, binding_key_id text, database_time timestamptz)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(aegis.configuration_key());
    RETURN QUERY
        UPDATE aegis.tenants t SET generation = t.generation + 1 WHERE t.id = aegis.current_tenant()
        RETURNING t.generation, t.active_policy_revision, t.binding_key_id, clock_timestamp();
    IF NOT FOUND THEN
        RAISE EXCEPTION 'no tenant in scope' USING ERRCODE = 'AE001';
    END IF;
END $$;

-- The lock comes first. Otherwise a mismatch that arrives while the owner ends
-- an earlier freeze would find the tenant still frozen and change nothing.
CREATE OR REPLACE FUNCTION aegis.freeze_dispatch(p_reason text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(aegis.configuration_key());
    UPDATE aegis.tenants t SET frozen_at = clock_timestamp(), frozen_reason = p_reason
    WHERE t.id = aegis.current_tenant() AND t.frozen_at IS NULL;
    RETURN FOUND;
END $$;

-- A confirmed position must name an event that is really stored, and the
-- database sets the time. One forged row could otherwise satisfy every later
-- start and block the verifier. The role can still confirm what is stored now,
-- because the same process serves the verifier and the browser. It returns
-- false if the stored event differs.
CREATE FUNCTION aegis.record_checkpoint(p_id uuid, p_seq bigint, p_tag bytea, p_status text, p_verifier text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF p_status = 'verified' AND NOT EXISTS (
        SELECT 1 FROM aegis.events e WHERE e.tenant_id = aegis.current_tenant() AND e.seq = p_seq AND e.tag = p_tag) THEN
        RETURN false;
    END IF;
    INSERT INTO aegis.checkpoints (tenant_id, id, seq, tag, status, verifier)
    VALUES (aegis.current_tenant(), p_id, p_seq, p_tag, p_status, p_verifier);
    RETURN true;
END $$;
REVOKE INSERT ON aegis.checkpoints FROM aegis_manage;

-- The verifier treats a larger event as tampering, so Aegis never writes one.
ALTER TABLE aegis.events ADD CONSTRAINT events_bounded CHECK (octet_length(payload::text) <= 32768);

-- Turns a time range of the event feed into a sequence range.
CREATE INDEX events_by_time ON aegis.events (tenant_id, at, seq);

REVOKE ALL ON FUNCTION aegis.configuration_key(), aegis.record_checkpoint(uuid, bigint, bytea, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION aegis.record_checkpoint(uuid, bigint, bytea, text, text) TO aegis_manage;

-- Undoing a revocation must not revive what it ended. Every change of status
-- or sign-in identity is timed, and an older request or vote stops counting.
ALTER TABLE aegis.agents ADD COLUMN standing_since timestamptz NOT NULL DEFAULT clock_timestamp();
ALTER TABLE aegis.people ADD COLUMN standing_since timestamptz NOT NULL DEFAULT clock_timestamp();
CREATE FUNCTION aegis.time_standing() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    NEW.standing_since := clock_timestamp();
    RETURN NEW;
END $$;
CREATE TRIGGER agents_standing BEFORE UPDATE ON aegis.agents FOR EACH ROW
    WHEN (OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION aegis.time_standing();
CREATE TRIGGER people_standing BEFORE UPDATE ON aegis.people FOR EACH ROW
    WHEN ((OLD.status, OLD.oidc_issuer, OLD.oidc_subject) IS DISTINCT FROM (NEW.status, NEW.oidc_issuer, NEW.oidc_subject))
    EXECUTE FUNCTION aegis.time_standing();

-- A vote stands while the person has been a reviewer without interruption.
CREATE FUNCTION aegis.vote_stands(p_person uuid, p_voted_at timestamptz) RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
    SELECT EXISTS (SELECT 1 FROM aegis.people p
        JOIN aegis.memberships m ON m.tenant_id = p.tenant_id AND m.person_id = p.id AND m.role = 'reviewer' AND m.status = 'active'
        WHERE p.tenant_id = aegis.current_tenant() AND p.id = p_person AND p.status = 'active'
            AND p.standing_since <= p_voted_at AND m.updated_at <= p_voted_at)
$$;
REVOKE ALL ON FUNCTION aegis.time_standing(), aegis.vote_stands(uuid, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION aegis.vote_stands(uuid, timestamptz) TO aegis_enforce, aegis_manage;
