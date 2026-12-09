from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0004_deps_snapshots"
down_revision: str | Sequence[str] | None = "0003_metrics_rollup"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        """CREATE TABLE public.deps_snapshots (
    id text NOT NULL,
    tenant_id smallint DEFAULT 1 NOT NULL,
    user_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    trigger text NOT NULL,
    label text,
    python text,
    packages jsonb DEFAULT '[]'::jsonb NOT NULL
)"""
    )
    op.execute(
        """ALTER TABLE ONLY public.deps_snapshots
    ADD CONSTRAINT deps_snapshots_pkey PRIMARY KEY (id)"""
    )
    op.execute(
        """CREATE INDEX deps_snapshots_created_at_idx
    ON public.deps_snapshots USING btree (created_at DESC)"""
    )
    op.execute(
        """CREATE INDEX deps_snapshots_tenant_created_idx
    ON public.deps_snapshots USING btree (tenant_id, created_at DESC)"""
    )


def downgrade() -> None:
    op.execute("DROP TABLE IF EXISTS public.deps_snapshots CASCADE")
