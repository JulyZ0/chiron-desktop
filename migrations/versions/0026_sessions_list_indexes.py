from __future__ import annotations

from alembic import op

revision: str = "0026_sessions_list_indexes"
down_revision: str = "0025_git_network_policy"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_sessions_tenant_user_updated "
        "ON sessions (tenant_id, user_id, updated_at DESC)"
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_sessions_user_pinned_updated "
        "ON sessions (user_id, pinned DESC, updated_at DESC)"
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS ix_sessions_user_pinned_updated")
    op.execute("DROP INDEX IF EXISTS ix_sessions_tenant_user_updated")
