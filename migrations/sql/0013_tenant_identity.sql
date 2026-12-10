BEGIN;

-- Running upgrade 0012_session_fold_lineage -> 0013_tenant_identity

ALTER TABLE public.task_idempotency DROP CONSTRAINT IF EXISTS task_idempotency_pkey;

ALTER TABLE public.task_idempotency ADD CONSTRAINT task_idempotency_pkey PRIMARY KEY (tenant_id, idempotency_key);

CREATE INDEX IF NOT EXISTS ix_task_idempotency_key ON public.task_idempotency (idempotency_key);

CREATE TABLE IF NOT EXISTS public.identity_email_conflicts (
            user_id character varying(36) NOT NULL,
            tenant_id smallint NOT NULL,
            email character varying(255),
            kept_user_id character varying(36),
            detected_at timestamp with time zone NOT NULL DEFAULT now(),
            CONSTRAINT identity_email_conflicts_pkey PRIMARY KEY (user_id)
        );

UPDATE public.users
           SET email = lower(btrim(email)), updated_at = now()
         WHERE email IS NOT NULL
           AND email <> lower(btrim(email));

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
        ON CONFLICT (user_id) DO NOTHING;

UPDATE public.users
           SET email = NULL, updated_at = now()
         WHERE id IN (SELECT user_id FROM public.identity_email_conflicts)
           AND email IS NOT NULL;

DROP INDEX IF EXISTS public.ux_users_email;

CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email_lower
            ON public.users (lower(email))
         WHERE email IS NOT NULL AND btrim(email) <> '';

UPDATE alembic_version SET version_num='0013_tenant_identity' WHERE alembic_version.version_num = '0012_session_fold_lineage';

COMMIT;

