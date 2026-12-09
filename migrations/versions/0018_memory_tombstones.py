from __future__ import annotations

from alembic import op

revision: str = "0018_memory_tombstones"
down_revision: str = "0017_git_credentials"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE user_memory_entries "
        "ADD COLUMN IF NOT EXISTS deleted_at timestamp with time zone"
    )
    op.execute(
        "ALTER TABLE user_memory_entries "
        "ADD COLUMN IF NOT EXISTS purge_after timestamp with time zone"
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_user_memory_entries_purge_after "
        "ON user_memory_entries (tenant_id, user_id, purge_after) "
        "WHERE status = 'deleted'"
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS ix_user_memory_entries_purge_after")
    op.execute(
        "ALTER TABLE user_memory_entries DROP COLUMN IF EXISTS purge_after"
    )
    op.execute(
        "ALTER TABLE user_memory_entries DROP COLUMN IF EXISTS deleted_at"
    )
