from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0003_metrics_rollup"
down_revision: str | Sequence[str] | None = "0002_inapp_notifications"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        """
        CREATE TABLE public.metrics_rollup_minute (
            ts_minute timestamp with time zone NOT NULL,
            route_class text NOT NULL DEFAULT ''::text,
            count bigint NOT NULL DEFAULT 0,
            errors bigint NOT NULL DEFAULT 0,
            p95_ms double precision,
            CONSTRAINT metrics_rollup_minute_pkey PRIMARY KEY (ts_minute, route_class)
        )
        """
    )
    op.execute(
        """
        CREATE INDEX ix_metrics_rollup_minute_ts
            ON public.metrics_rollup_minute USING btree (ts_minute DESC)
        """
    )


def downgrade() -> None:
    op.execute("DROP TABLE IF EXISTS public.metrics_rollup_minute")
