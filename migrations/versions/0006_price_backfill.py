from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0006_price_backfill"
down_revision: str | Sequence[str] | None = "0005_share_ops"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_llm_models_name "
        "ON public.llm_models USING btree (name)"
    )
    op.execute(
        """
        CREATE TABLE IF NOT EXISTS public.price_source_status (
            source_key  text NOT NULL,
            parser      text NOT NULL DEFAULT ''::text,
            provider    text NOT NULL DEFAULT ''::text,
            url_host    text NOT NULL DEFAULT ''::text,
            status      text NOT NULL DEFAULT 'unknown'::text,
            rows        integer NOT NULL DEFAULT 0,
            duration_ms integer NOT NULL DEFAULT 0,
            error       text NOT NULL DEFAULT ''::text,
            checked_at  timestamp with time zone NOT NULL DEFAULT now(),
            CONSTRAINT price_source_status_pkey PRIMARY KEY (source_key)
        )
        """
    )


def downgrade() -> None:
    op.execute("DROP TABLE IF EXISTS public.price_source_status")
    op.execute("DROP INDEX IF EXISTS public.ix_llm_models_name")
