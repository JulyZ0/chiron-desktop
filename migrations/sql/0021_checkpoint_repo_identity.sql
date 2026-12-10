BEGIN;

-- Running upgrade 0020_im_bot_profiles -> 0021_checkpoint_repo_identity

ALTER TABLE project_checkpoints ADD COLUMN IF NOT EXISTS backend varchar(16) DEFAULT ''::varchar NOT NULL;

ALTER TABLE project_checkpoints ADD COLUMN IF NOT EXISTS repo_key varchar(64);

UPDATE alembic_version SET version_num='0021_checkpoint_repo_identity' WHERE alembic_version.version_num = '0020_im_bot_profiles';

COMMIT;

