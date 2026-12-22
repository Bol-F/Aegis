-- P2: controlled reads, sign-in through a provider, and configuration changes.

-- A provider identity maps to one provisioned person.
ALTER TABLE aegis.people
    ADD COLUMN oidc_issuer text,
    ADD COLUMN oidc_subject text CHECK (length(oidc_subject) BETWEEN 1 AND 255),
    ADD CHECK ((oidc_issuer IS NULL) = (oidc_subject IS NULL)),
    ADD UNIQUE (tenant_id, oidc_issuer, oidc_subject);
ALTER TABLE aegis.sessions ADD COLUMN mfa boolean NOT NULL DEFAULT false;
ALTER TABLE aegis.agents ADD COLUMN version integer NOT NULL DEFAULT 1 CHECK (version > 0);

ALTER TABLE aegis.calls
    ADD COLUMN dispatched_at timestamptz,
    ADD COLUMN receipt_ref text CHECK (receipt_ref ~ '^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$'),
    DROP CONSTRAINT calls_state,
    ADD CONSTRAINT calls_state CHECK (
        (state = 'denied' AND decision = 'deny' AND dispatched_at IS NULL)
        -- Only reads can be dispatched before reviews exist.
        OR (state IN ('dispatching', 'succeeded', 'failed', 'abandoned') AND effect = 'read' AND decision = 'allow' AND dispatched_at IS NOT NULL));
CREATE INDEX calls_by_agent ON aegis.calls (tenant_id, agent_id, created_at DESC);

-- A call can only move forward, and its identity never changes.
CREATE FUNCTION aegis.check_call_change() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF (to_jsonb(NEW) - ARRAY['state', 'decision', 'reason', 'dispatched_at', 'completed_at', 'receipt_ref'])
        IS DISTINCT FROM (to_jsonb(OLD) - ARRAY['state', 'decision', 'reason', 'dispatched_at', 'completed_at', 'receipt_ref']) THEN
        RAISE EXCEPTION 'a call cannot be rewritten' USING ERRCODE = 'AE004';
    END IF;
    IF NOT (OLD.state = 'dispatching' AND (NEW.state IN ('succeeded', 'failed') OR (NEW.state = 'abandoned' AND OLD.effect = 'read'))) THEN
        RAISE EXCEPTION 'transition % to % is not allowed', OLD.state, NEW.state USING ERRCODE = 'AE004';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER calls_forward_only BEFORE UPDATE ON aegis.calls FOR EACH ROW EXECUTE FUNCTION aegis.check_call_change();

-- Every change of permissions takes this lock, so it cannot interleave with an
-- admission that already read the old configuration.
CREATE FUNCTION aegis.lock_config_exclusive()
RETURNS TABLE (generation bigint, active_policy_revision integer, binding_key_id text, database_time timestamptz)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    RETURN QUERY
        UPDATE aegis.tenants t SET generation = t.generation + 1 WHERE t.id = aegis.current_tenant()
        RETURNING t.generation, t.active_policy_revision, t.binding_key_id, clock_timestamp();
    IF NOT FOUND THEN
        RAISE EXCEPTION 'no tenant in scope' USING ERRCODE = 'AE001';
    END IF;
END $$;

CREATE FUNCTION aegis.activate_policy(p_revision integer) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    -- Revisions only move forward. A rollback is a new revision.
    UPDATE aegis.tenants t SET active_policy_revision = p_revision
    WHERE t.id = aegis.current_tenant()
        AND p_revision = (SELECT max(p.revision) FROM aegis.policies p WHERE p.tenant_id = t.id);
    IF NOT FOUND THEN
        RAISE EXCEPTION 'only the newest revision can become active' USING ERRCODE = 'AE004';
    END IF;
END $$;

-- Management sees which agent credentials exist, never their digests.
CREATE VIEW aegis.agent_credentials AS
    SELECT c.tenant_id, c.id, c.agent_id, c.key_id, c.epoch, c.created_at, c.expires_at, c.revoked_at
    FROM aegis.credentials c
    WHERE c.principal_type = 'agent' AND c.tenant_id = aegis.current_tenant();

CREATE POLICY manage_issue ON aegis.credentials FOR INSERT TO aegis_manage
    WITH CHECK (tenant_id = aegis.current_tenant() AND principal_type = 'agent');

REVOKE ALL ON FUNCTION aegis.check_call_change(), aegis.lock_config_exclusive(), aegis.activate_policy(integer) FROM PUBLIC;
REVOKE ALL ON aegis.agent_credentials FROM PUBLIC;
GRANT UPDATE (state, decision, reason, dispatched_at, completed_at, receipt_ref) ON aegis.calls TO aegis_enforce;
GRANT SELECT ON aegis.agent_credentials TO aegis_manage;
GRANT INSERT ON aegis.agents, aegis.credentials, aegis.policies TO aegis_manage;
GRANT UPDATE (status, owner_id, epoch, version) ON aegis.agents TO aegis_manage;
GRANT EXECUTE ON FUNCTION aegis.lock_config_exclusive(), aegis.activate_policy(integer) TO aegis_manage;
