BEGIN;

-- Running upgrade 0022_checkpoint_lanes -> 0023_checkpoint_git_config

ALTER TABLE project_checkpoints ADD COLUMN IF NOT EXISTS git_config jsonb NOT NULL DEFAULT '{}'::jsonb;

UPDATE alembic_version SET version_num='0023_checkpoint_git_config' WHERE alembic_version.version_num = '0022_checkpoint_lanes';

COMMIT;

