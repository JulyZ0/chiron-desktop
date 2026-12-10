BEGIN;

-- Running upgrade 0003_metrics_rollup -> 0004_deps_snapshots

CREATE TABLE public.deps_snapshots (
    id text NOT NULL,
    tenant_id smallint DEFAULT 1 NOT NULL,
    user_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    trigger text NOT NULL,
    label text,
    python text,
    packages jsonb DEFAULT '[]'::jsonb NOT NULL
);

ALTER TABLE ONLY public.deps_snapshots
    ADD CONSTRAINT deps_snapshots_pkey PRIMARY KEY (id);

CREATE INDEX deps_snapshots_created_at_idx
    ON public.deps_snapshots USING btree (created_at DESC);

CREATE INDEX deps_snapshots_tenant_created_idx
    ON public.deps_snapshots USING btree (tenant_id, created_at DESC);

UPDATE alembic_version SET version_num='0004_deps_snapshots' WHERE alembic_version.version_num = '0003_metrics_rollup';

COMMIT;

