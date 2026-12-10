BEGIN;

-- Running upgrade 0007_metrics_rollup_instance -> 0008_team_accounts

ALTER TABLE public.users ADD COLUMN IF NOT EXISTS username character varying(64);

ALTER TABLE public.users ADD COLUMN IF NOT EXISTS nickname character varying(128);

CREATE UNIQUE INDEX IF NOT EXISTS ux_users_tenant_username ON public.users (tenant_id, lower(username)) WHERE username IS NOT NULL AND username <> '';

ALTER TABLE public.users ADD COLUMN IF NOT EXISTS status character varying(16) NOT NULL DEFAULT 'active';

ALTER TABLE public.users ADD COLUMN IF NOT EXISTS must_change_password boolean NOT NULL DEFAULT false;

ALTER TABLE public.users ADD COLUMN IF NOT EXISTS password_changed_at timestamp with time zone;

ALTER TABLE public.users ADD COLUMN IF NOT EXISTS last_login_at timestamp with time zone;

CREATE INDEX IF NOT EXISTS ix_users_tenant_status ON public.users USING btree (tenant_id, status);

UPDATE alembic_version SET version_num='0008_team_accounts' WHERE alembic_version.version_num = '0007_metrics_rollup_instance';

COMMIT;

