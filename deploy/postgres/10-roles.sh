#!/bin/sh
# Creates the Aegis roles once, when the data directory is empty. The initial
# superuser is not used after this script.
set -eu

read_secret() {
    value=$(tr -d '\r\n' < "/run/secrets/$1")
    case "$value" in
        '' | *[!0-9a-f]*) echo "secret $1 is not lower-case hex" >&2; exit 1 ;;
    esac
    printf '%s' "$value"
}

owner=$(read_secret db_owner_password)
enforce=$(read_secret db_enforce_password)
manage=$(read_secret db_manage_password)
export_=$(read_secret db_export_password)

# The values are hex, so they need no SQL quoting. They reach psql on standard
# input and never appear in a process list.
psql -v ON_ERROR_STOP=1 --no-psqlrc --quiet --username "$POSTGRES_USER" --dbname postgres <<SQL
SET log_statement = 'none';
SET log_min_error_statement = 'panic';
CREATE ROLE aegis_owner LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '$owner';
CREATE ROLE aegis_enforce LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '$enforce';
CREATE ROLE aegis_manage LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '$manage';
CREATE ROLE aegis_export LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '$export_';
CREATE DATABASE aegis OWNER aegis_owner;
REVOKE ALL ON DATABASE aegis FROM PUBLIC;
GRANT CONNECT ON DATABASE aegis TO aegis_owner, aegis_enforce, aegis_manage, aegis_export;
REVOKE ALL ON DATABASE postgres FROM PUBLIC;
SQL
psql -v ON_ERROR_STOP=1 --no-psqlrc --quiet --username "$POSTGRES_USER" --dbname aegis <<'SQL'
REVOKE ALL ON SCHEMA public FROM PUBLIC;
-- Aegis orders configuration changes with advisory locks. Any role could
-- otherwise hold one and stop every decision, even the export role. The
-- management role still can, through the lock routines that it needs. serve
-- refuses a database without this change, so run it by hand in an older one.
DO $$
DECLARE f regprocedure;
BEGIN
    FOR f IN SELECT p.oid FROM pg_proc p WHERE p.pronamespace = 'pg_catalog'::regnamespace AND p.proname ~ '^pg_(try_)?advisory_' LOOP
        EXECUTE format('REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', f);
        EXECUTE format('GRANT EXECUTE ON FUNCTION %s TO aegis_owner', f);
    END LOOP;
END $$;
GRANT EXECUTE ON FUNCTION pg_advisory_xact_lock(bigint) TO aegis_enforce;
SQL
