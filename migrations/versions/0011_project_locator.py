from __future__ import annotations

from collections.abc import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0011_project_locator"
down_revision: str | Sequence[str] | None = "0010_user_invites"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.add_column(
        "session_map_workspaces",
        sa.Column("provider", sa.String(length=16), nullable=False, server_default="server"),
    )
    op.add_column(
        "session_map_workspaces",
        sa.Column("device_id", sa.String(length=64), nullable=False, server_default=""),
    )
    op.add_column(
        "session_map_workspaces",
        sa.Column("root_key", sa.String(length=2048), nullable=False, server_default=""),
    )
    op.add_column(
        "session_map_workspaces",
        sa.Column("root_key_hash", sa.String(length=64), nullable=False, server_default=""),
    )
    op.create_check_constraint(
        "ck_smw_provider",
        "session_map_workspaces",
        "provider IN ('server', 'client')",
    )
    op.create_index(
        "ux_smw_project_root",
        "session_map_workspaces",
        ["tenant_id", "user_id", "provider", "device_id", "root_key_hash"],
        unique=True,
        postgresql_where=sa.text("root_key_hash <> ''"),
    )


def downgrade() -> None:
    op.drop_index("ux_smw_project_root", table_name="session_map_workspaces")
    op.drop_constraint("ck_smw_provider", "session_map_workspaces", type_="check")
    op.drop_column("session_map_workspaces", "root_key_hash")
    op.drop_column("session_map_workspaces", "root_key")
    op.drop_column("session_map_workspaces", "device_id")
    op.drop_column("session_map_workspaces", "provider")
