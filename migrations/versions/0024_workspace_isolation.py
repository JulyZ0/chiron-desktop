from __future__ import annotations

from alembic import op

revision: str = "0024_workspace_isolation"
down_revision: str = "0023_checkpoint_git_config"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE session_map_workspaces "
        "ADD COLUMN IF NOT EXISTS network_policy varchar(16) NOT NULL DEFAULT 'inherit'"
    )
    op.execute(
        "ALTER TABLE session_map_workspaces "
        "ADD COLUMN IF NOT EXISTS credential_policy varchar(16) NOT NULL DEFAULT 'inherit'"
    )
    op.execute(
        "ALTER TABLE sessions "
        "ADD COLUMN IF NOT EXISTS network_policy varchar(16)"
    )
    op.execute(
        "ALTER TABLE sessions "
        "ADD COLUMN IF NOT EXISTS credential_policy varchar(16)"
    )


def downgrade() -> None:
    op.execute("ALTER TABLE sessions DROP COLUMN IF EXISTS credential_policy")
    op.execute("ALTER TABLE sessions DROP COLUMN IF EXISTS network_policy")
    op.execute(
        "ALTER TABLE session_map_workspaces DROP COLUMN IF EXISTS credential_policy"
    )
    op.execute(
        "ALTER TABLE session_map_workspaces DROP COLUMN IF EXISTS network_policy"
    )
