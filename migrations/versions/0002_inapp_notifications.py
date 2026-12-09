from collections.abc import Sequence

from alembic import op

revision: str = "0002_inapp_notifications"
down_revision: str | Sequence[str] | None = "0001_authoritative_baseline"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute(
        """CREATE TABLE public.notifications (
    id character varying(36) NOT NULL,
    tenant_id smallint NOT NULL,
    user_id character varying(36) NOT NULL,
    kind character varying(32) NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    session_id character varying(128),
    dedupe_key character varying(128),
    read_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
)"""
    )
    op.execute(
        """CREATE UNIQUE INDEX ux_notifications_dedupe
    ON public.notifications USING btree (dedupe_key)
    WHERE (dedupe_key IS NOT NULL)"""
    )
    op.execute(
        """ALTER TABLE ONLY public.notifications
    ADD CONSTRAINT notifications_pkey PRIMARY KEY (id)"""
    )
    op.execute(
        """CREATE INDEX notifications_user_created_idx
    ON public.notifications USING btree (user_id, created_at DESC)"""
    )
    op.execute(
        """CREATE INDEX notifications_user_unread_idx
    ON public.notifications USING btree (user_id)
    WHERE (read_at IS NULL)"""
    )


def downgrade() -> None:
    op.execute("DROP TABLE IF EXISTS public.notifications CASCADE")
