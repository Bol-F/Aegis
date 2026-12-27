-- M5: the owner can remove the oldest part of the ledger after it was archived.
-- An older binary works until the first removal. It could not read a ledger
-- that starts later, so the removal itself raises this number to 9.
-- aegis:compatible-from 5

-- One row for each removal. The ledger starts after the newest one.
CREATE TABLE aegis.removals (
    tenant_id   uuid NOT NULL REFERENCES aegis.tenants (id),
    through_seq bigint NOT NULL CHECK (through_seq > 0),
    through_tag bytea NOT NULL CHECK (octet_length(through_tag) = 64),
    -- The time of the last removed event.
    through_at  timestamptz NOT NULL,
    -- The audit keys that signed removed events. None of them may come back.
    key_ids     text[] NOT NULL CHECK (cardinality(key_ids) > 0),
    removed_at  timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, through_seq)
);
ALTER TABLE aegis.removals ENABLE ROW LEVEL SECURITY;
ALTER TABLE aegis.removals FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_only ON aegis.removals USING (tenant_id = aegis.current_tenant()) WITH CHECK (tenant_id = aegis.current_tenant());
REVOKE ALL ON aegis.removals FROM PUBLIC;
GRANT SELECT ON aegis.removals TO aegis_manage, aegis_export;

-- Only the owner can remove events, so only the owner may say so. The rest of
-- the function is unchanged.
CREATE OR REPLACE FUNCTION aegis.append_event(p_payload text, p_tag bytea) RETURNS void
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
    IF (doc ->> 'kind') IN ('audit.key_rotated', 'ledger.trimmed') AND session_user <> 'aegis_owner' THEN
        RAISE EXCEPTION 'only the owner may record this' USING ERRCODE = 'AE003';
    END IF;
    IF (doc ->> 'kind') = 'audit.key_rotated' THEN
        next_key := doc -> 'safe_summary' ->> 'new_key_id';
    END IF;
    INSERT INTO aegis.events (tenant_id, seq, payload, tag) VALUES (tenant, head.seq + 1, doc, p_tag);
    UPDATE aegis.audit_heads h SET seq = head.seq + 1, tag = p_tag, key_id = next_key WHERE h.tenant_id = tenant;
END $$;
