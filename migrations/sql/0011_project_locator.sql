BEGIN;

-- Running upgrade 0010_user_invites -> 0011_project_locator

ALTER TABLE session_map_workspaces ADD COLUMN provider VARCHAR(16) DEFAULT 'server' NOT NULL;

ALTER TABLE session_map_workspaces ADD COLUMN device_id VARCHAR(64) DEFAULT '' NOT NULL;

ALTER TABLE session_map_workspaces ADD COLUMN root_key VARCHAR(2048) DEFAULT '' NOT NULL;

ALTER TABLE session_map_workspaces ADD COLUMN root_key_hash VARCHAR(64) DEFAULT '' NOT NULL;

ALTER TABLE session_map_workspaces ADD CONSTRAINT ck_smw_provider CHECK (provider IN ('server', 'client'));

CREATE UNIQUE INDEX ux_smw_project_root ON session_map_workspaces (tenant_id, user_id, provider, device_id, root_key_hash) WHERE root_key_hash <> '';

UPDATE alembic_version SET version_num='0011_project_locator' WHERE alembic_version.version_num = '0010_user_invites';

COMMIT;

