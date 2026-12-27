#!/bin/sh
# Gives every database role the password in its secret file. Run it inside the
# database container after the files were replaced.
set -eu

change=
for role in postgres:postgres_admin_password aegis_owner:db_owner_password aegis_enforce:db_enforce_password \
    aegis_manage:db_manage_password aegis_export:db_export_password; do
    value=$(tr -d '\r\n' < "/run/secrets/${role#*:}")
    case "$value" in
        '' | *[!0-9a-f]*) echo "secret ${role#*:} is not lower-case hex" >&2; exit 1 ;;
    esac
    change="$change ALTER ROLE ${role%%:*} PASSWORD '$value';"
done

# Standard input keeps the values out of the process list, and the first two
# statements keep them out of the server log.
psql -v ON_ERROR_STOP=1 --no-psqlrc --quiet --username postgres --dbname postgres <<SQL
SET log_statement = 'none';
SET log_min_error_statement = 'panic';
BEGIN;
$change
COMMIT;
SQL
