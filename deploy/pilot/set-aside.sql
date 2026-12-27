-- Keeps a damaged database under another name and makes an empty one for a
-- backup. The last statements repeat those of ../postgres/10-roles.sh, because a
-- backup does not hold the privileges of the database itself.
-- The name holds the time, so an earlier copy never stands in the way.
SELECT to_char(clock_timestamp() AT TIME ZONE 'UTC', '"aegis_damaged_"YYYYMMDD"_"HH24MISS') AS kept \gset
ALTER DATABASE aegis RENAME TO :"kept";
\echo the present database is kept as :kept
CREATE DATABASE aegis OWNER aegis_owner TEMPLATE template0;
REVOKE ALL ON DATABASE aegis FROM PUBLIC;
GRANT CONNECT ON DATABASE aegis TO aegis_owner, aegis_enforce, aegis_manage, aegis_export;
