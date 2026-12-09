from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0016_kb_content_hash"
down_revision: str | Sequence[str] | None = "0015_kb_status_normalize"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE public.knowledge_documents "
        "ADD COLUMN IF NOT EXISTS content_sha256 character varying(64)"
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_knowledge_documents_content_sha256 "
        "ON public.knowledge_documents (tenant_id, knowledge_base_id, content_sha256)"
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS public.ix_knowledge_documents_content_sha256")
    op.execute("ALTER TABLE public.knowledge_documents DROP COLUMN IF EXISTS content_sha256")
