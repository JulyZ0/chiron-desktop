from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0015_kb_status_normalize"
down_revision: str | Sequence[str] | None = "0014_kb_index_engine"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        "UPDATE public.knowledge_bases SET status = 'error' "
        "WHERE status IS NOT NULL AND status NOT IN ('disabled', 'indexing', 'ready', 'error')"
    )
    op.execute(
        "UPDATE public.knowledge_documents SET status = 'pending' "
        "WHERE status IS NOT NULL AND status NOT IN ('pending', 'indexing', 'ready', 'error')"
    )


def downgrade() -> None:
    pass
