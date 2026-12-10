BEGIN;

-- Running upgrade 0017_git_credentials -> 0018_memory_tombstones

ALTER TABLE user_memory_entries ADD COLUMN IF NOT EXISTS deleted_at timestamp with time zone;

ALTER TABLE user_memory_entries ADD COLUMN IF NOT EXISTS purge_after timestamp with time zone;

CREATE INDEX IF NOT EXISTS ix_user_memory_entries_purge_after ON user_memory_entries (tenant_id, user_id, purge_after) WHERE status = 'deleted';

UPDATE alembic_version SET version_num='0018_memory_tombstones' WHERE alembic_version.version_num = '0017_git_credentials';

COMMIT;

