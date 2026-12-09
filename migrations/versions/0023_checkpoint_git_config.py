from __future__ import annotations

from alembic import op

revision: str = "0023_checkpoint_git_config"
down_revision: str = "0022_checkpoint_lanes"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE project_checkpoints "
        "ADD COLUMN IF NOT EXISTS git_config jsonb NOT NULL DEFAULT '{}'::jsonb"
    )


def downgrade() -> None:
    op.execute("ALTER TABLE project_checkpoints DROP COLUMN IF EXISTS git_config")
