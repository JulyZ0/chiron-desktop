from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0014_kb_index_engine"
down_revision: str | Sequence[str] | None = "0013_tenant_identity"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE public.knowledge_bases "
        "ADD COLUMN IF NOT EXISTS index_engine varchar(64)"
    )


def downgrade() -> None:
    op.execute(
        "ALTER TABLE public.knowledge_bases DROP COLUMN IF EXISTS index_engine"
    )
