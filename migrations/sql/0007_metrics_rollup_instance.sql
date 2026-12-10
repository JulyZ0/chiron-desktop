BEGIN;

-- Running upgrade 0006_price_backfill -> 0007_metrics_rollup_instance

ALTER TABLE public.metrics_rollup_minute
    ADD COLUMN IF NOT EXISTS instance text NOT NULL DEFAULT ''::text;

UPDATE alembic_version SET version_num='0007_metrics_rollup_instance' WHERE alembic_version.version_num = '0006_price_backfill';

COMMIT;

