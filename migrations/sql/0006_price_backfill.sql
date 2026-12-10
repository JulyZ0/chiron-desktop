BEGIN;

-- Running upgrade 0005_share_ops -> 0006_price_backfill

CREATE INDEX IF NOT EXISTS ix_llm_models_name ON public.llm_models USING btree (name);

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
        );

UPDATE alembic_version SET version_num='0006_price_backfill' WHERE alembic_version.version_num = '0005_share_ops';

COMMIT;

