from __future__ import annotations

from alembic import op

revision: str = "0021_checkpoint_repo_identity"
down_revision: str = "0020_im_bot_profiles"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE project_checkpoints "
        "ADD COLUMN IF NOT EXISTS backend varchar(16) DEFAULT ''::varchar NOT NULL"
    )
    op.execute(
        "ALTER TABLE project_checkpoints "
        "ADD COLUMN IF NOT EXISTS repo_key varchar(64)"
    )


def downgrade() -> None:
    op.execute("ALTER TABLE project_checkpoints DROP COLUMN IF EXISTS repo_key")
    op.execute("ALTER TABLE project_checkpoints DROP COLUMN IF EXISTS backend")
