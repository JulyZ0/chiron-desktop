BEGIN;

-- Running upgrade 0024_workspace_isolation -> 0025_git_network_policy

ALTER TABLE session_map_workspaces ADD COLUMN IF NOT EXISTS git_network_policy varchar(16) NOT NULL DEFAULT 'inherit';

ALTER TABLE sessions ADD COLUMN IF NOT EXISTS git_network_policy varchar(16);

UPDATE alembic_version SET version_num='0025_git_network_policy' WHERE alembic_version.version_num = '0024_workspace_isolation';

COMMIT;

