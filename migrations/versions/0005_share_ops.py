from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0005_share_ops"
down_revision: str | Sequence[str] | None = "0004_deps_snapshots"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        """CREATE TABLE public.share_access_log (
    id bigserial NOT NULL,
    share_id text NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL,
    ip_hash text,
    ua_class text,
    referer_host text
)"""
    )
    op.execute(
        """ALTER TABLE ONLY public.share_access_log
    ADD CONSTRAINT share_access_log_pkey PRIMARY KEY (id)"""
    )
    op.execute(
        """CREATE INDEX ix_share_access_log_share_at
    ON public.share_access_log USING btree (share_id, at DESC)"""
    )
    op.execute("ALTER TABLE public.conversation_shares ADD COLUMN password_hash text")
    op.execute("ALTER TABLE public.conversation_shares ADD COLUMN max_views integer")


def downgrade() -> None:
    op.execute("ALTER TABLE public.conversation_shares DROP COLUMN IF EXISTS max_views")
    op.execute("ALTER TABLE public.conversation_shares DROP COLUMN IF EXISTS password_hash")
    op.execute("DROP INDEX IF EXISTS public.ix_share_access_log_share_at")
    op.execute("DROP TABLE IF EXISTS public.share_access_log")
