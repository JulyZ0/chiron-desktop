from __future__ import annotations

from alembic import op

revision: str = "0020_im_bot_profiles"
down_revision: str = "0019_im_bots"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE im_bot_connections "
        "ADD COLUMN IF NOT EXISTS agent_id varchar(36)"
    )
    op.execute(
        """
        DO $$
        BEGIN
            IF NOT EXISTS (
                SELECT 1 FROM pg_constraint
                 WHERE conname = 'im_bot_connections_agent_id_fkey'
            ) THEN
                ALTER TABLE im_bot_connections
                    ADD CONSTRAINT im_bot_connections_agent_id_fkey
                    FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL;
            END IF;
        END
        $$
        """
    )
    op.execute(
        "CREATE UNIQUE INDEX IF NOT EXISTS ux_im_bot_connections_agent "
        "ON im_bot_connections(agent_id) WHERE agent_id IS NOT NULL"
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS ux_im_bot_connections_agent")
    op.execute(
        "ALTER TABLE im_bot_connections "
        "DROP CONSTRAINT IF EXISTS im_bot_connections_agent_id_fkey"
    )
    op.execute("ALTER TABLE im_bot_connections DROP COLUMN IF EXISTS agent_id")
