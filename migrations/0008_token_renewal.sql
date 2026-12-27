-- M4: an agent can renew its own token until an end that an operator set.
-- An older binary issues tokens without that end, and offers no renewal.
-- aegis:compatible-from 5

ALTER TABLE aegis.credentials
    -- No token of this chain is valid after renewable_until. Without it nobody but
    -- an operator can replace the token.
    ADD COLUMN renewable_until timestamptz,
    ADD COLUMN lifetime interval,
    ADD CONSTRAINT credentials_renewal CHECK (CASE WHEN renewable_until IS NULL THEN lifetime IS NULL
        ELSE principal_type = 'agent' AND lifetime IS NOT NULL AND lifetime BETWEEN interval '1 hour' AND interval '24 hours'
            AND expires_at IS NOT NULL AND expires_at <= renewable_until AND renewable_until <= created_at + interval '2160 hours' END);

-- A renewal looks for the other valid tokens of its agent. Old tokens stay for
-- their calls, so without the index it would read all that ever existed.
CREATE INDEX credentials_in_use ON aegis.credentials (tenant_id, agent_id, expires_at) WHERE revoked_at IS NULL;

-- Disabling an agent ends its chain, also if an older release does it. Enabling
-- it brings back what is left of the last token, and no renewal.
CREATE FUNCTION aegis.end_renewal() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    UPDATE aegis.credentials c SET renewable_until = NULL, lifetime = NULL
        WHERE c.tenant_id = NEW.tenant_id AND c.agent_id = NEW.id AND c.revoked_at IS NULL AND c.renewable_until IS NOT NULL;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION aegis.end_renewal() FROM PUBLIC;
CREATE TRIGGER agents_end_renewal AFTER UPDATE OF status ON aegis.agents
    FOR EACH ROW WHEN (NEW.status = 'disabled') EXECUTE FUNCTION aegis.end_renewal();

CREATE OR REPLACE VIEW aegis.agent_credentials AS
    SELECT c.tenant_id, c.id, c.agent_id, c.key_id, c.epoch, c.created_at, c.expires_at, c.revoked_at, c.renewable_until
    FROM aegis.credentials c
    WHERE c.principal_type = 'agent' AND c.tenant_id = aegis.current_tenant();

-- The enforcement role can change no credential itself. This function replaces a
-- valid token of an active agent by one of the same epoch and the same end. The
-- old one works for five more minutes, so an answer that was lost can be asked for
-- again. Every other token of the agent ends at once: two parties that renew the
-- same token cannot both go on. An agent gets at most one token in a minute, and
-- before that the answer is a row without a time.
CREATE FUNCTION aegis.renew_credential(p_old uuid, p_new uuid, p_key_id text, p_digest bytea)
RETURNS TABLE (expires_at timestamptz, renewable_until timestamptz)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    old aegis.credentials;
    moment timestamptz;
BEGIN
    -- Renewals of one agent follow each other. A rotation and a disabling hold the
    -- configuration lock and wait for this transaction.
    PERFORM 1 FROM aegis.agents a WHERE a.tenant_id = aegis.current_tenant()
        AND a.id = (SELECT c.agent_id FROM aegis.credentials c WHERE c.tenant_id = aegis.current_tenant() AND c.id = p_old)
        FOR NO KEY UPDATE;
    moment := clock_timestamp();
    SELECT c.* INTO old FROM aegis.credentials c JOIN aegis.agents a ON a.tenant_id = c.tenant_id AND a.id = c.agent_id
        WHERE c.tenant_id = aegis.current_tenant() AND c.id = p_old AND c.principal_type = 'agent' AND a.status = 'active' AND a.epoch = c.epoch
            AND c.revoked_at IS NULL AND c.expires_at > moment AND c.renewable_until > moment;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    IF EXISTS (SELECT 1 FROM aegis.credentials c WHERE c.tenant_id = old.tenant_id AND c.agent_id = old.agent_id AND c.revoked_at IS NULL
            AND c.expires_at > moment AND c.created_at > moment - interval '1 minute') THEN
        RETURN QUERY SELECT NULL::timestamptz, NULL::timestamptz;
        RETURN;
    END IF;
    UPDATE aegis.credentials c SET revoked_at = moment
        WHERE c.tenant_id = old.tenant_id AND c.agent_id = old.agent_id AND c.principal_type = 'agent' AND c.id <> old.id
            AND c.revoked_at IS NULL AND (c.expires_at IS NULL OR c.expires_at > moment);
    UPDATE aegis.credentials c SET expires_at = least(c.expires_at, moment + interval '5 minutes')
        WHERE c.tenant_id = old.tenant_id AND c.id = old.id;
    RETURN QUERY INSERT INTO aegis.credentials AS c (tenant_id, id, principal_type, agent_id, key_id, digest, epoch, created_at, expires_at, renewable_until, lifetime)
        VALUES (old.tenant_id, p_new, 'agent', old.agent_id, p_key_id, p_digest, old.epoch, moment, least(moment + old.lifetime, old.renewable_until), old.renewable_until, old.lifetime)
        RETURNING c.expires_at, c.renewable_until;
END $$;
REVOKE ALL ON FUNCTION aegis.renew_credential(uuid, uuid, text, bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION aegis.renew_credential(uuid, uuid, text, bytea) TO aegis_enforce;
