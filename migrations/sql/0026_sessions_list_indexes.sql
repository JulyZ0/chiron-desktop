BEGIN;

-- Running upgrade 0025_git_network_policy -> 0026_sessions_list_indexes

CREATE INDEX IF NOT EXISTS ix_sessions_tenant_user_updated ON sessions (tenant_id, user_id, updated_at DESC);

CREATE INDEX IF NOT EXISTS ix_sessions_user_pinned_updated ON sessions (user_id, pinned DESC, updated_at DESC);

UPDATE alembic_version SET version_num='0026_sessions_list_indexes' WHERE alembic_version.version_num = '0025_git_network_policy';

COMMIT;

