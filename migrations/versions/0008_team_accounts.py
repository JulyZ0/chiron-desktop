from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0008_team_accounts"
down_revision: str | Sequence[str] | None = "0007_metrics_rollup_instance"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        "ALTER TABLE public.users "
        "ADD COLUMN IF NOT EXISTS username character varying(64)"
    )
    op.execute(
        "ALTER TABLE public.users "
        "ADD COLUMN IF NOT EXISTS nickname character varying(128)"
    )
    op.execute(
        "CREATE UNIQUE INDEX IF NOT EXISTS ux_users_tenant_username "
        "ON public.users (tenant_id, lower(username)) "
        "WHERE username IS NOT NULL AND username <> ''"
    )
    op.execute(
        "ALTER TABLE public.users "
        "ADD COLUMN IF NOT EXISTS status character varying(16) "
        "NOT NULL DEFAULT 'active'"
    )
    op.execute(
        "ALTER TABLE public.users "
        "ADD COLUMN IF NOT EXISTS must_change_password boolean NOT NULL DEFAULT false"
    )
    op.execute(
        "ALTER TABLE public.users "
        "ADD COLUMN IF NOT EXISTS password_changed_at timestamp with time zone"
    )
    op.execute(
        "ALTER TABLE public.users "
        "ADD COLUMN IF NOT EXISTS last_login_at timestamp with time zone"
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_users_tenant_status "
        "ON public.users USING btree (tenant_id, status)"
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS public.ix_users_tenant_status")
    op.execute("DROP INDEX IF EXISTS public.ux_users_tenant_username")
    for column in (
        "last_login_at",
        "password_changed_at",
        "must_change_password",
        "status",
        "nickname",
        "username",
    ):
        op.execute(f"ALTER TABLE public.users DROP COLUMN IF EXISTS {column}")
