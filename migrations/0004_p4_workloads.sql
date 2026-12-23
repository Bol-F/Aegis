-- P4: OAuth clients that act as agents over MCP.

CREATE TABLE aegis.workload_bindings (
    tenant_id  uuid NOT NULL REFERENCES aegis.tenants (id),
    id         uuid NOT NULL,
    issuer     text NOT NULL CHECK (length(issuer) BETWEEN 1 AND 255),
    client_id  text NOT NULL CHECK (length(client_id) BETWEEN 1 AND 255),
    agent_id   uuid NOT NULL,
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    -- Access tokens issued earlier are refused. Tokens carry whole seconds.
    not_before timestamptz NOT NULL DEFAULT date_trunc('second', clock_timestamp()),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, issuer, client_id),
    FOREIGN KEY (tenant_id, agent_id) REFERENCES aegis.agents (tenant_id, id)
);
CREATE INDEX workload_bindings_by_agent ON aegis.workload_bindings (tenant_id, agent_id);
ALTER TABLE aegis.workload_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE aegis.workload_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_only ON aegis.workload_bindings
    USING (tenant_id = aegis.current_tenant()) WITH CHECK (tenant_id = aegis.current_tenant());

-- A call names the credential that it came with: a local token or a binding.
ALTER TABLE aegis.calls
    ADD COLUMN workload_id uuid,
    ADD FOREIGN KEY (tenant_id, workload_id) REFERENCES aegis.workload_bindings (tenant_id, id),
    ADD CONSTRAINT calls_one_credential CHECK (num_nonnulls(credential_id, workload_id) = 1);

CREATE FUNCTION aegis.check_binding_change() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF (NEW.issuer, NEW.client_id, NEW.id) IS DISTINCT FROM (OLD.issuer, OLD.client_id, OLD.id) OR NEW.not_before < OLD.not_before THEN
        RAISE EXCEPTION 'a binding keeps its client and never accepts older tokens again' USING ERRCODE = 'AE004';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER bindings_forward_only BEFORE UPDATE ON aegis.workload_bindings
    FOR EACH ROW EXECUTE FUNCTION aegis.check_binding_change();

-- Rotating or disabling an agent must also end the access tokens which an
-- outside issuer has already given out.
CREATE FUNCTION aegis.retire_workload_tokens() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    UPDATE aegis.workload_bindings b SET not_before = greatest(b.not_before, clock_timestamp())
    WHERE b.tenant_id = NEW.tenant_id AND b.agent_id = NEW.id;
    RETURN NULL;
END $$;
CREATE TRIGGER agents_retire_tokens AFTER UPDATE ON aegis.agents
    FOR EACH ROW WHEN (NEW.epoch <> OLD.epoch OR NEW.status <> OLD.status) EXECUTE FUNCTION aegis.retire_workload_tokens();

REVOKE ALL ON aegis.workload_bindings FROM PUBLIC;
REVOKE ALL ON FUNCTION aegis.check_binding_change(), aegis.retire_workload_tokens() FROM PUBLIC;
GRANT SELECT ON aegis.workload_bindings TO aegis_enforce, aegis_manage;
GRANT UPDATE (not_before) ON aegis.workload_bindings TO aegis_manage;
