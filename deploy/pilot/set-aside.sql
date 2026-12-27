-- Keeps a damaged database under another name and makes an empty one for a
-- backup. The last statements repeat those of ../postgres/10-roles.sh, because a
-- backup does not hold the privileges of the database itself.
ALTER DATABASE aegis RENAME TO aegis_damaged;
CREATE DATABASE aegis OWNER aegis_owner TEMPLATE template0;
REVOKE ALL ON DATABASE aegis FROM PUBLIC;
GRANT CONNECT ON DATABASE aegis TO aegis_owner, aegis_enforce, aegis_manage, aegis_export;
