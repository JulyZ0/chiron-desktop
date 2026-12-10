BEGIN;

-- Running upgrade 0023_checkpoint_git_config -> 0024_workspace_isolation

ALTER TABLE session_map_workspaces ADD COLUMN IF NOT EXISTS network_policy varchar(16) NOT NULL DEFAULT 'inherit';

ALTER TABLE session_map_workspaces ADD COLUMN IF NOT EXISTS credential_policy varchar(16) NOT NULL DEFAULT 'inherit';

ALTER TABLE sessions ADD COLUMN IF NOT EXISTS network_policy varchar(16);

ALTER TABLE sessions ADD COLUMN IF NOT EXISTS credential_policy varchar(16);

UPDATE alembic_version SET version_num='0024_workspace_isolation' WHERE alembic_version.version_num = '0023_checkpoint_git_config';

COMMIT;

