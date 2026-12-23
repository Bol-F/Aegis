-- P1: configuration, sessions, denied calls and the signed ledger.
-- Runs as aegis_owner, which is not a superuser and has no BYPASSRLS.

-- An absent or empty setting yields NULL, which matches no row.
CREATE FUNCTION aegis.current_tenant() RETURNS uuid
LANGUAGE sql STABLE
SET search_path = pg_catalog, pg_temp
AS $$ SELECT NULLIF(current_setting('aegis.tenant_id', true), '')::uuid $$;

CREATE TABLE aegis.tenants (
    id                     uuid PRIMARY KEY,
    slug                   text NOT NULL UNIQUE CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
    generation             bigint NOT NULL DEFAULT 1 CHECK (generation > 0),
    active_policy_revision integer,
    binding_key_id         text NOT NULL CHECK (binding_key_id ~ '^[0-9a-f]{16}$'),
    created_at             timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE aegis.people (
    tenant_id    uuid NOT NULL REFERENCES aegis.tenants (id),
    id           uuid NOT NULL,
    slug         text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
    display_name text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 80),
    status       text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at   timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, slug)
);

CREATE TABLE aegis.memberships (
    tenant_id  uuid NOT NULL,
    person_id  uuid NOT NULL,
    role       text NOT NULL CHECK (role IN ('analyst', 'developer', 'reviewer', 'operator')),
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, person_id, role),
    FOREIGN KEY (tenant_id, person_id) REFERENCES aegis.people (tenant_id, id)
);

CREATE TABLE aegis.agents (
    tenant_id  uuid NOT NULL REFERENCES aegis.tenants (id),
    id         uuid NOT NULL,
    slug       text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
    owner_id   uuid NOT NULL,
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    epoch      integer NOT NULL DEFAULT 1 CHECK (epoch > 0),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, slug),
    FOREIGN KEY (tenant_id, owner_id) REFERENCES aegis.people (tenant_id, id)
);

CREATE TABLE aegis.credentials (
    tenant_id      uuid NOT NULL REFERENCES aegis.tenants (id),
    id             uuid NOT NULL,
    principal_type text NOT NULL CHECK (principal_type IN ('agent', 'reader')),
    agent_id       uuid,
    person_id      uuid,
    key_id         text NOT NULL CHECK (key_id ~ '^[0-9a-f]{16}$'),
    digest         bytea NOT NULL CHECK (octet_length(digest) = 32),
    epoch          integer NOT NULL DEFAULT 1,
    created_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at     timestamptz,
    revoked_at     timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, key_id),
    FOREIGN KEY (tenant_id, agent_id) REFERENCES aegis.agents (tenant_id, id),
    FOREIGN KEY (tenant_id, person_id) REFERENCES aegis.people (tenant_id, id),
    CHECK ((principal_type = 'agent' AND agent_id IS NOT NULL AND person_id IS NULL)
        OR (principal_type = 'reader' AND person_id IS NOT NULL AND agent_id IS NULL))
);

CREATE TABLE aegis.integrations (
    tenant_id       uuid NOT NULL REFERENCES aegis.tenants (id),
    id              uuid NOT NULL,
    slug            text NOT NULL CHECK (slug ~ '^[a-z][a-z0-9-]{1,62}$'),
    active_revision integer NOT NULL,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, slug)
);

-- target_ref and the credential columns are names. The process configuration
-- maps them to addresses and files.
CREATE TABLE aegis.integration_revisions (
    tenant_id        uuid NOT NULL,
    integration_id   uuid NOT NULL,
    revision         integer NOT NULL CHECK (revision > 0),
    connector        text NOT NULL,
    target_ref       text NOT NULL,
    target_label     text NOT NULL,
    read_credential  text,
    write_credential text,
    catalog_digest   text NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, integration_id, revision),
    FOREIGN KEY (tenant_id, integration_id) REFERENCES aegis.integrations (tenant_id, id)
);
ALTER TABLE aegis.integrations
    ADD FOREIGN KEY (tenant_id, id, active_revision)
    REFERENCES aegis.integration_revisions (tenant_id, integration_id, revision)
    DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE aegis.policies (
    tenant_id    uuid NOT NULL REFERENCES aegis.tenants (id),
    revision     integer NOT NULL CHECK (revision > 0),
    policy_id    text NOT NULL,
    schema       text NOT NULL,
    content      text NOT NULL,
    digest       text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    rule_count   integer NOT NULL,
    publisher_id uuid,
    published_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, revision),
    FOREIGN KEY (tenant_id, publisher_id) REFERENCES aegis.people (tenant_id, id)
);
ALTER TABLE aegis.tenants
    ADD FOREIGN KEY (id, active_policy_revision)
    REFERENCES aegis.policies (tenant_id, revision)
    DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE aegis.sessions (
    tenant_id     uuid NOT NULL,
    id            uuid NOT NULL,
    digest        bytea NOT NULL CHECK (octet_length(digest) = 32),
    person_id     uuid NOT NULL,
    credential_id uuid,
    created_at    timestamptz NOT NULL DEFAULT clock_timestamp(),
    last_seen_at  timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at    timestamptz NOT NULL,
    revoked_at    timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, digest),
    FOREIGN KEY (tenant_id, person_id) REFERENCES aegis.people (tenant_id, id),
    FOREIGN KEY (tenant_id, credential_id) REFERENCES aegis.credentials (tenant_id, id)
);

CREATE TABLE aegis.calls (
    tenant_id            uuid NOT NULL REFERENCES aegis.tenants (id),
    id                   uuid NOT NULL,
    agent_id             uuid NOT NULL,
    credential_id        uuid,
    credential_epoch     integer NOT NULL,
    retry_digest         bytea NOT NULL CHECK (octet_length(retry_digest) = 32),
    fingerprint          bytea NOT NULL CHECK (octet_length(fingerprint) = 32),
    binding_key_id       text NOT NULL,
    tool                 text NOT NULL,
    effect               text NOT NULL CHECK (effect IN ('read', 'write')),
    resource             text NOT NULL,
    safe_summary         jsonb NOT NULL,
    integration_id       uuid NOT NULL,
    integration_revision integer NOT NULL,
    policy_revision      integer NOT NULL,
    policy_digest        text NOT NULL,
    generation           bigint NOT NULL,
    state                text NOT NULL,
    decision             text NOT NULL CHECK (decision IN ('deny', 'allow', 'require_approval')),
    reason               text NOT NULL,
    matched_rules        text[] NOT NULL,
    request_id           uuid NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT clock_timestamp(),
    completed_at         timestamptz,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, agent_id, retry_digest),
    FOREIGN KEY (tenant_id, agent_id) REFERENCES aegis.agents (tenant_id, id),
    FOREIGN KEY (tenant_id, credential_id) REFERENCES aegis.credentials (tenant_id, id),
    FOREIGN KEY (tenant_id, integration_id, integration_revision)
        REFERENCES aegis.integration_revisions (tenant_id, integration_id, revision),
    FOREIGN KEY (tenant_id, policy_revision) REFERENCES aegis.policies (tenant_id, revision),
    -- P1 has no permit. Later phases widen this constraint.
    CONSTRAINT calls_state CHECK (state = 'denied' AND decision = 'deny')
);
CREATE INDEX calls_by_state ON aegis.calls (tenant_id, state, created_at);

CREATE TABLE aegis.audit_heads (
    tenant_id uuid PRIMARY KEY REFERENCES aegis.tenants (id),
    seq       bigint NOT NULL CHECK (seq >= 0),
    tag       bytea NOT NULL CHECK (octet_length(tag) = 64),
    key_id    text NOT NULL CHECK (key_id ~ '^[0-9a-f]{16}$')
);

-- The signed payload is the only stored source. Search columns are generated
-- from it, so they cannot disagree with what was signed.
CREATE TABLE aegis.events (
    tenant_id uuid NOT NULL REFERENCES aegis.tenants (id),
    seq       bigint NOT NULL CHECK (seq > 0),
    payload   jsonb NOT NULL,
    tag       bytea NOT NULL CHECK (octet_length(tag) = 64),
    event_id  uuid NOT NULL GENERATED ALWAYS AS ((payload ->> 'event_id')::uuid) STORED,
    at        text NOT NULL GENERATED ALWAYS AS (payload ->> 'at') STORED,
    kind      text NOT NULL GENERATED ALWAYS AS (payload ->> 'kind') STORED,
    call_id   uuid GENERATED ALWAYS AS ((payload ->> 'call_id')::uuid) STORED,
    agent_id  uuid GENERATED ALWAYS AS ((payload ->> 'agent_id')::uuid) STORED,
    tool      text GENERATED ALWAYS AS (payload ->> 'tool') STORED,
    decision  text GENERATED ALWAYS AS (payload ->> 'decision') STORED,
    PRIMARY KEY (tenant_id, seq),
    UNIQUE (tenant_id, event_id),
    CHECK ((payload ->> 'tenant_id') = tenant_id::text),
    CHECK ((payload ->> 'seq') = seq::text)
);
CREATE INDEX events_by_call ON aegis.events (tenant_id, call_id, seq) WHERE call_id IS NOT NULL;
CREATE INDEX events_by_agent ON aegis.events (tenant_id, agent_id, seq) WHERE agent_id IS NOT NULL;

-- Row security. FORCE also covers the owner.
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['people', 'memberships', 'agents', 'credentials', 'integrations',
        'integration_revisions', 'policies', 'sessions', 'calls', 'audit_heads', 'events'] LOOP
        EXECUTE format('ALTER TABLE aegis.%I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE aegis.%I FORCE ROW LEVEL SECURITY', t);
        IF t <> 'credentials' THEN
            EXECUTE format('CREATE POLICY tenant_only ON aegis.%I USING (tenant_id = aegis.current_tenant()) WITH CHECK (tenant_id = aegis.current_tenant())', t);
        END IF;
    END LOOP;
END $$;
ALTER TABLE aegis.tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE aegis.tenants FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_only ON aegis.tenants USING (id = aegis.current_tenant()) WITH CHECK (id = aegis.current_tenant());

-- Each listener sees only its own kind of credential.
CREATE POLICY owner_all ON aegis.credentials TO aegis_owner
    USING (tenant_id = aegis.current_tenant()) WITH CHECK (tenant_id = aegis.current_tenant());
CREATE POLICY enforce_agents ON aegis.credentials FOR SELECT TO aegis_enforce
    USING (tenant_id = aegis.current_tenant() AND principal_type = 'agent');
CREATE POLICY manage_readers ON aegis.credentials FOR SELECT TO aegis_manage
    USING (tenant_id = aegis.current_tenant() AND principal_type = 'reader');

-- Serving roles have no UPDATE privilege on tenants, which FOR SHARE needs.
CREATE FUNCTION aegis.lock_config_shared()
RETURNS TABLE (generation bigint, active_policy_revision integer, binding_key_id text, database_time timestamptz)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    RETURN QUERY
        SELECT t.generation, t.active_policy_revision, t.binding_key_id, clock_timestamp()
        FROM aegis.tenants t WHERE t.id = aegis.current_tenant() FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'no tenant in scope' USING ERRCODE = 'AE001';
    END IF;
END $$;

CREATE FUNCTION aegis.lock_head()
RETURNS TABLE (seq bigint, tag bytea, key_id text, database_time timestamptz)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    PERFORM 1 FROM aegis.audit_heads h WHERE h.tenant_id = aegis.current_tenant() FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'no ledger in scope' USING ERRCODE = 'AE001';
    END IF;
    -- Read the time only after the lock is held.
    RETURN QUERY
        SELECT h.seq, h.tag, h.key_id, clock_timestamp()
        FROM aegis.audit_heads h WHERE h.tenant_id = aegis.current_tenant();
END $$;

CREATE FUNCTION aegis.append_event(p_payload text, p_tag bytea) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    tenant uuid := aegis.current_tenant();
    doc    jsonb := p_payload::jsonb;
    head   aegis.audit_heads%ROWTYPE;
    next_key text;
BEGIN
    SELECT * INTO head FROM aegis.audit_heads h WHERE h.tenant_id = tenant FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'no ledger in scope' USING ERRCODE = 'AE001';
    END IF;
    IF (doc ->> 'schema') IS DISTINCT FROM 'aegis.event.v1'
        OR (doc ->> 'tenant_id') IS DISTINCT FROM tenant::text
        OR (doc ->> 'seq') IS DISTINCT FROM (head.seq + 1)::text
        OR (doc ->> 'prev_tag') IS DISTINCT FROM encode(head.tag, 'hex')
        OR (doc ->> 'key_id') IS DISTINCT FROM head.key_id THEN
        RAISE EXCEPTION 'event does not continue the ledger' USING ERRCODE = 'AE002';
    END IF;
    next_key := head.key_id;
    IF (doc ->> 'kind') = 'audit.key_rotated' THEN
        IF session_user <> 'aegis_owner' THEN
            RAISE EXCEPTION 'only the owner may rotate the audit key' USING ERRCODE = 'AE003';
        END IF;
        next_key := doc -> 'safe_summary' ->> 'new_key_id';
    END IF;
    INSERT INTO aegis.events (tenant_id, seq, payload, tag) VALUES (tenant, head.seq + 1, doc, p_tag);
    UPDATE aegis.audit_heads h SET seq = head.seq + 1, tag = p_tag, key_id = next_key WHERE h.tenant_id = tenant;
END $$;

REVOKE ALL ON ALL TABLES IN SCHEMA aegis FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA aegis FROM PUBLIC;
GRANT USAGE ON SCHEMA aegis TO aegis_enforce, aegis_manage, aegis_export;
GRANT EXECUTE ON FUNCTION aegis.current_tenant() TO aegis_enforce, aegis_manage, aegis_export;
GRANT SELECT ON aegis.schema_migrations TO aegis_enforce, aegis_manage;

GRANT SELECT ON aegis.agents, aegis.credentials, aegis.integrations, aegis.integration_revisions, aegis.policies TO aegis_enforce;
GRANT SELECT, INSERT ON aegis.calls TO aegis_enforce;
GRANT EXECUTE ON FUNCTION aegis.lock_config_shared(), aegis.lock_head(), aegis.append_event(text, bytea) TO aegis_enforce;

GRANT SELECT ON aegis.tenants, aegis.people, aegis.memberships, aegis.agents, aegis.credentials, aegis.integrations,
    aegis.integration_revisions, aegis.policies, aegis.calls, aegis.events, aegis.sessions TO aegis_manage;
GRANT INSERT ON aegis.sessions TO aegis_manage;
GRANT UPDATE (last_seen_at, revoked_at) ON aegis.sessions TO aegis_manage;
GRANT EXECUTE ON FUNCTION aegis.lock_head(), aegis.append_event(text, bytea) TO aegis_manage;

GRANT SELECT ON aegis.events, aegis.audit_heads, aegis.policies TO aegis_export;
