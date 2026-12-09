from __future__ import annotations

from collections.abc import Sequence

from alembic import op

revision: str = "0013_tenant_identity"
down_revision: str | Sequence[str] | None = "0012_session_fold_lineage"
branch_labels: str | Sequence[str] | None = None
depends_on: str | Sequence[str] | None = None


def upgrade() -> None:
    op.execute("ALTER TABLE public.task_idempotency DROP CONSTRAINT IF EXISTS task_idempotency_pkey")
    op.execute(
        "ALTER TABLE public.task_idempotency "
        "ADD CONSTRAINT task_idempotency_pkey PRIMARY KEY (tenant_id, idempotency_key)"
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS ix_task_idempotency_key "
        "ON public.task_idempotency (idempotency_key)"
    )

    op.execute(
        """
        CREATE TABLE IF NOT EXISTS public.identity_email_conflicts (
            user_id character varying(36) NOT NULL,
            tenant_id smallint NOT NULL,
            email character varying(255),
            kept_user_id character varying(36),
            detected_at timestamp with time zone NOT NULL DEFAULT now(),
            CONSTRAINT identity_email_conflicts_pkey PRIMARY KEY (user_id)
        )
        """
    )

    op.execute(
        """
        UPDATE public.users
           SET email = lower(btrim(email)), updated_at = now()
         WHERE email IS NOT NULL
           AND email <> lower(btrim(email))
        """
    )

    op.execute(
        """
        INSERT INTO public.identity_email_conflicts (user_id, tenant_id, email, kept_user_id)
        SELECT id, tenant_id, email, kept_user_id
          FROM (
                SELECT u.id,
                       u.tenant_id,
                       u.email,
                       first_value(u.id) OVER w AS kept_user_id,
                       row_number() OVER w AS rn
                  FROM public.users u
                 WHERE u.email IS NOT NULL
                   AND btrim(u.email) <> ''
                WINDOW w AS (PARTITION BY lower(btrim(u.email))
                             ORDER BY u.created_at NULLS LAST, u.id)
               ) ranked
         WHERE rn > 1
        ON CONFLICT (user_id) DO NOTHING
        """
    )
    op.execute(
        """
        UPDATE public.users
           SET email = NULL, updated_at = now()
         WHERE id IN (SELECT user_id FROM public.identity_email_conflicts)
           AND email IS NOT NULL
        """
    )

    op.execute("DROP INDEX IF EXISTS public.ux_users_email")
    op.execute(
        """
        CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email_lower
            ON public.users (lower(email))
         WHERE email IS NOT NULL AND btrim(email) <> ''
        """
    )


def downgrade() -> None:
    op.execute("DROP INDEX IF EXISTS public.ux_users_email_lower")
    op.execute("CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email ON public.users (email)")
    op.execute("DROP TABLE IF EXISTS public.identity_email_conflicts")

    op.execute("DROP INDEX IF EXISTS public.ix_task_idempotency_key")
    op.execute("ALTER TABLE public.task_idempotency DROP CONSTRAINT IF EXISTS task_idempotency_pkey")
    op.execute(
        "ALTER TABLE public.task_idempotency "
        "ADD CONSTRAINT task_idempotency_pkey PRIMARY KEY (idempotency_key)"
    )
