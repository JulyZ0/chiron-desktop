from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0007_metrics_rollup_instance"
down_revision: str | Sequence[str] | None = "0006_price_backfill"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        """ALTER TABLE public.metrics_rollup_minute
    ADD COLUMN IF NOT EXISTS instance text NOT NULL DEFAULT ''::text"""
    )


def downgrade() -> None:
    op.execute("ALTER TABLE public.metrics_rollup_minute DROP COLUMN IF EXISTS instance")
